// Package monitor checks the http and tcp monitors of the users periodically: gauges,
// status in the database and callbacks. It also exposes what the imalive agents send.
package monitor

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html/charset"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/faas"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/py"
)

var (
	source = py.Env("MONITOR_SRC", "cwcloud-api")
	period = time.Duration(py.EnvInt("MONITOR_WAIT_TIME", 300)) * time.Second

	tcpURL = regexp.MustCompile(`^[a-zA-Z0-9.-]+:\d+\n?$`)
)

const (
	maxBody = 10 << 20
	// userAgent is the one the monitored sites have always received: some of them
	// only let the known ones in.
	userAgent = "python-requests/2.34.2"
)

// IsTCPURL tells whether it's a host:port.
func IsTCPURL(url string) bool { return tcpURL.MatchString(url) }

// Start checks the monitors every MONITOR_WAIT_TIME seconds, until the context is
// over. The first check comes after the first period.
func Start(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(period):
			}
			run(cid.Detach(ctx))
		}
	}()
}

func run(ctx context.Context) {
	ctx, span := obs.Span(ctx, "monitors", "asyncworker", "")
	defer span.End()
	l, err := db.List[models.Monitor](ctx, "")
	if err != nil {
		logger.Log(ctx, logger.ERROR, py.Dict{"status": "ko", "i18n_code": "monitor_check_failed", "type": "monitor", "time": py.NowISO(), "message": fmt.Sprintf("Error in monitor loop: %v", err)})
		return
	}
	for _, m := range l {
		if err := one(ctx, m); err != nil {
			logger.Errorf(ctx, "Error processing monitor %s: %v", m.Name, err)
		}
	}
}

func one(ctx context.Context, m *models.Monitor) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	c := newCheck(ctx, m)
	elapsed, payload := c.run()
	status := "failure"
	if payload["status"] == "ok" {
		status = "success"
	}
	set := py.Dict{"status": status, "response_time": py.Str(elapsed) + " ms"}
	if _, err := db.Update[models.Monitor](ctx, set, "WHERE id = $1", m.ID); err != nil {
		return err
	}
	c.callbacks(payload)
	return nil
}

// check is a monitor being checked.
type check struct {
	ctx    context.Context
	m      *models.Monitor
	at     string
	level  string
	view   py.Dict
	labels obs.Labels
}

func newCheck(ctx context.Context, m *models.Monitor) *check {
	c := &check{ctx: ctx, m: m, at: py.NowISO(), level: py.Val(m.Level)}
	if c.level != logger.INFO {
		c.level = logger.DEBUG
	}
	headers := []any{}
	for _, h := range m.Headers.List() {
		d := py.AsDict(h)
		headers = append(headers, py.Dict{"name": d["name"], "value": d["value"]})
	}
	callbacks := m.Callbacks.List()
	if callbacks == nil {
		callbacks = []any{}
	}
	// what goes to the logs and to the callbacks: never the credential
	c.view = py.Dict{
		"name": m.Name, "family": m.Family, "type": m.Type, "url": m.URL, "method": m.Method, "timeout": m.Timeout,
		"expected_http_code": m.ExpectedHTTPCode, "body": m.Body, "expected_contain": m.ExpectedContain, "user_id": m.UserID,
		"callbacks": callbacks, "check_tls": m.CheckTLS, "level": m.Level, "headers": headers,
	}
	// the consumers of the callbacks have always received them when they are empty
	if py.IsEmpty(m.Username) {
		c.view["username"] = m.Username
	}
	if py.IsEmpty(m.Password) {
		c.view["password"] = m.Password
	}
	if m.Type == "tcp" {
		delete(c.view, "expected_http_code")
	}
	family := py.Val(m.Family)
	if py.IsEmpty(family) {
		family = m.Name
	}
	c.labels = obs.Labels{
		"name": m.Name, "family": family, "source": source, "url": config.Domain, "env": config.AppEnv, "version": config.AppVersion,
		"user": strconv.FormatInt(m.UserID, 10),
	}
	return c
}

func (c *check) gauge(kind string, value any) {
	l := maps.Clone(c.labels)
	l["kind"] = kind
	obs.NewGauge("monitor_"+c.m.Name+"_"+kind, "monitor "+c.m.Name+" "+kind, obs.SortedKeys(l)...).Set(c.ctx, value, l)
}

// failed logs a failure. The duration is in the payload when it's given.
func (c *check) failed(message string, fields py.Dict) py.Dict {
	p := py.Dict{"status": "ko", "type": "monitor", "time": c.at, "message": message, "monitor": c.view}
	maps.Copy(p, fields)
	logger.Log(c.ctx, logger.ERROR, p)
	c.gauge("result", 0)
	return p
}

func (c *check) healthy(elapsed float64) py.Dict {
	p := py.Dict{"status": "ok", "type": "monitor", "time": c.at, "duration": elapsed, "message": "Monitor is healthy", "monitor": c.view}
	c.gauge("result", 1)
	c.gauge("duration", elapsed)
	logger.Log(c.ctx, c.level, p)
	return p
}

// run gives the duration, stored with the status, and the payload of the callbacks.
func (c *check) run() (any, py.Dict) {
	switch {
	case c.m.Type != "http" && c.m.Type != "tcp":
		return 0, c.failed("Not supported monitor type: actual = "+c.m.Type, nil)
	case py.IsEmpty(c.m.URL):
		return 0, c.failed("Missing mandatory url", nil)
	case c.m.Type == "tcp":
		return c.tcp()
	}
	return c.http()
}

func (c *check) timeout() time.Duration {
	if t := py.Val(c.m.Timeout); t > 0 {
		return time.Duration(t) * time.Second
	}
	return 30 * time.Second
}

// tcp opens a connection. Its duration is in seconds.
func (c *check) tcp() (any, py.Dict) {
	if !IsTCPURL(c.m.URL) {
		c.gauge("duration", 0)
		return 0, c.failed("Incorrect url (expected host:port): actual = "+c.m.URL, nil)
	}
	start := time.Now()
	d := net.Dialer{Timeout: c.timeout()}
	conn, err := d.DialContext(c.ctx, "tcp", strings.TrimSpace(c.m.URL))
	elapsed := time.Since(start).Seconds()
	if err != nil {
		c.gauge("duration", elapsed)
		return elapsed, c.failed(fmt.Sprintf("Unable to open connection, e.msg = %v", err), nil)
	}
	_ = conn.Close()
	return elapsed, c.healthy(elapsed)
}

// timed measures the last request of a chain of redirections, until its headers.
type timed struct {
	http.RoundTripper
	elapsed time.Duration
}

func (t *timed) RoundTrip(r *http.Request) (*http.Response, error) {
	start := time.Now()
	res, err := t.RoundTripper.RoundTrip(r)
	t.elapsed = time.Since(start)
	return res, err
}

func (c *check) request() (*http.Request, error) {
	method := "GET"
	if m := py.Val(c.m.Method); py.IsNotEmpty(m) {
		method = m
	}
	var body io.Reader
	if method != "GET" && c.m.Body != nil {
		body = bytes.NewReader([]byte(*c.m.Body))
	}
	req, err := http.NewRequestWithContext(c.ctx, method, c.m.URL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "*/*")
	for _, h := range c.m.Headers.List() {
		d := py.AsDict(h)
		if py.IsEmpty(d["name"]) || py.IsEmpty(d["value"]) {
			continue
		}
		name, value := py.SanitizeHeaderName(py.Str(d["name"])), py.Str(d["value"])
		if name == "Host" {
			req.Host = value
			continue
		}
		req.Header.Set(name, value)
	}
	if u, p := py.Val(c.m.Username), py.Val(c.m.Password); py.IsNotEmpty(u) && py.IsNotEmpty(p) {
		req.SetBasicAuth(u, p)
	}
	return req, nil
}

func matches(status int, pattern string) bool {
	re, err := regexp.Compile("^(?:" + strings.ReplaceAll(pattern, "*", "[0-9]+") + ")$")
	return err == nil && re.MatchString(strconv.Itoa(status))
}

// http requests the url. Its duration is in milliseconds.
func (c *check) http() (any, py.Dict) {
	if m := py.Val(c.m.Method); py.IsNotEmpty(m) && m != "GET" && m != "POST" && m != "PUT" {
		c.gauge("duration", 0)
		return 0, c.failed("Not supported http method: actual = "+m, nil)
	}
	unexpected := func(err error) (any, py.Dict) {
		return 0, c.failed("Unexpected error", py.Dict{"error": err.Error(), "details": py.Dict{"type": kind(err), "file": "monitor.go", "lno": nil}})
	}
	wait := c.timeout()
	base := &http.Transport{
		Proxy: http.ProxyFromEnvironment, DialContext: (&net.Dialer{Timeout: wait}).DialContext, TLSHandshakeTimeout: wait, ResponseHeaderTimeout: wait,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: c.m.CheckTLS != nil && !*c.m.CheckTLS}, DisableKeepAlives: true, ForceAttemptHTTP2: false,
	}
	t := &timed{RoundTripper: base}
	req, err := c.request()
	if err != nil {
		return unexpected(err)
	}
	client := &http.Client{Transport: t, Timeout: 3 * wait, CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) > 30 {
			return errors.New("Exceeded 30 redirects.")
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return unexpected(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return unexpected(err)
	}
	elapsed := float64(t.elapsed.Microseconds()) / 1000
	failed := func(message string) (any, py.Dict) {
		c.gauge("duration", elapsed)
		return elapsed, c.failed(message, py.Dict{"duration": elapsed})
	}
	pattern := "20*"
	if p := py.Val(c.m.ExpectedHTTPCode); py.IsNotEmpty(p) {
		pattern = p
	}
	if !matches(res.StatusCode, pattern) {
		return failed(fmt.Sprintf("Not expected status code: expected pattern = %s, actual = %d", pattern, res.StatusCode))
	}
	if want := py.Val(c.m.ExpectedContain); py.IsNotEmpty(want) {
		if text := decoded(body, res.Header.Get("Content-Type")); !strings.Contains(text, want) {
			return failed(fmt.Sprintf("Response not valid: expected = %s, actual = %s", want, text))
		}
	}
	return elapsed, c.healthy(elapsed)
}

// decoded is the text of a body, in UTF-8 unless the answer tells otherwise.
func decoded(body []byte, contentType string) string {
	if _, params, err := mime.ParseMediaType(contentType); err == nil && params["charset"] != "" {
		if r, err := charset.NewReaderLabel(params["charset"], bytes.NewReader(body)); err == nil {
			if b, err := io.ReadAll(r); err == nil {
				return string(b)
			}
		}
	}
	return string(body)
}

// kind is the name of the error the consumers of the callbacks know.
func kind(err error) string {
	var n net.Error
	var cert *tls.CertificateVerificationError
	var op *net.OpError
	switch {
	case errors.As(err, &cert):
		return "SSLError"
	case errors.As(err, &n) && n.Timeout():
		if errors.As(err, &op) && op.Op == "dial" {
			return "ConnectTimeout"
		}
		return "ReadTimeout"
	}
	return "ConnectionError"
}

// callbacks sends the payload to the callbacks. A success of a DEBUG monitor is only
// sent when the logs are at this level too.
func (c *check) callbacks(payload py.Dict) {
	if logger.Value(c.level) < logger.Value(logger.Level) && payload["status"] == "ok" {
		return
	}
	for _, v := range c.m.Callbacks.List() {
		cb := py.AsDict(v)
		if py.IsEmpty(cb["endpoint"]) {
			continue
		}
		endpoint := py.Str(cb["endpoint"])
		switch cb["type"] {
		case "http":
			if err := faas.PostCallback(c.ctx, endpoint, cb["token"], payload); err != nil {
				logger.Errorf(c.ctx, "Failed to send HTTP callback: %v", err)
				continue
			}
			logger.Debugf(c.ctx, "[monitor][process_callbacks] monitor result sent to: %s", endpoint)
		case "websocket", "mqtt":
			if err := faas.PublishMQTT(c.ctx, cb, payload); err != nil {
				logger.Errorf(c.ctx, "Failed to send %s callback: %v", cb["type"], err)
			}
		}
	}
}
