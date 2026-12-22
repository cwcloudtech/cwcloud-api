package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

var client = &http.Client{Timeout: time.Duration(config.HTTPTimeout) * time.Second}

type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) json() (any, error) { return py.Decode(a.body) }

func (a answer) dict() (py.Dict, error) {
	v, err := a.json()
	if err != nil {
		return nil, err
	}
	d := py.AsDict(v)
	if d == nil {
		return nil, errors.New("unexpected answer of the GitLab API")
	}
	return d, nil
}

// call sends a request to the GitLab API. The status is up to the caller.
func call(ctx context.Context, method, url, token string, body any) (answer, error) {
	return send(ctx, client, method, url, token, body)
}

func send(ctx context.Context, c *http.Client, method, url, token string, body any) (answer, error) {
	var r io.Reader
	if body != nil {
		b, err := py.Dumps(body)
		if err != nil {
			return answer{}, err
		}
		r = strings.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, r)
	if err != nil {
		return answer{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("PRIVATE-TOKEN", token)
	}
	res, err := c.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return answer{res.StatusCode, res.Header, bytes.TrimSpace(b)}, err
}

// noRedirect sees the redirections as they are.
var noRedirect = &http.Client{Timeout: client.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func project(host string, id any, path string) string {
	return host + "/api/v4/projects/" + py.Str(id) + path
}

// publicInstances are those of cloud_environments.yml, gitlab.com by default.
func publicInstances(ctx context.Context) ([]any, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	l := []any{"https://gitlab.com"}
	if v := c["gitlab_public_instances"]; py.IsNotEmpty(v) {
		if l = py.AsList(v); l == nil {
			l = []any{v}
		}
	}
	logger.Infof(ctx, "[gitlab][get_public_instances] gitlab loaded public instances are : %s", py.Str(l))
	return l, nil
}

func isPublic(ctx context.Context, host string) (bool, error) {
	l, err := publicInstances(ctx)
	return slices.Contains(l, any(host)), err
}

// checkURL refuses a private instance which doesn't answer.
func checkURL(ctx context.Context, host string) error {
	public, err := isPublic(ctx, host)
	if public || err != nil {
		return err
	}
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		if a, err := send(ctx, noRedirect, http.MethodHead, host, "", nil); err == nil && a.status < 400 {
			return nil
		}
	}
	return errs.New(400, "gitlab_url_not_available", "gitlab url not available")
}

// envStr is a variable in a text: None when it isn't set, as it has always been.
func envStr(name string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return "None"
}

// apiError is an answer of the API which isn't a success.
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("%d: %s", e.status, e.msg) }

const maxRetries = 10

// api calls the path below /api/v4 and decodes the answer. A 429 is tried again later.
func api(ctx context.Context, method, host, token, path string, body any) (any, error) {
	for try := 0; ; try++ {
		c := client
		if method != http.MethodGet { // the redirection would become a GET
			c = noRedirect
		}
		a, err := send(ctx, c, method, strings.TrimRight(host, "/")+"/api/v4"+path, token, body)
		if err != nil {
			return nil, err
		}
		if a.status >= 200 && a.status < 300 {
			if len(a.body) == 0 {
				return nil, nil
			}
			return a.json()
		}
		if a.status == http.StatusTooManyRequests && try < maxRetries {
			wait := 100 * time.Millisecond << try
			if s, err := strconv.Atoi(a.header.Get("Retry-After")); err == nil {
				wait = time.Duration(s) * time.Second
			} else if t, err := strconv.ParseInt(a.header.Get("RateLimit-Reset"), 10, 64); err == nil {
				wait = time.Until(time.Unix(t, 0))
			}
			select {
			case <-time.After(wait):
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		e := &apiError{a.status, string(a.body)}
		var d map[string]json.RawMessage
		if json.Unmarshal(a.body, &d) == nil {
			for _, k := range []string{"message", "error"} {
				if v, ok := d[k]; ok {
					x, _ := py.Decode(v)
					e.msg = py.Str(x)
				}
			}
		}
		return nil, e
	}
}

// refused tells an error of the API from the others. A 401 is never one, because
// python-gitlab gives it an exception of its own.
func refused(err error) (*apiError, bool) {
	var e *apiError
	ok := errors.As(err, &e)
	return e, ok && e.status != http.StatusUnauthorized
}

func escape(v any) string { return strings.ReplaceAll(url.QueryEscape(py.Str(v)), "+", "%20") }

// getProject is the path of a project, once it's checked that it exists.
func getProject(ctx context.Context, host, token string, id any) (string, error) {
	v, err := api(ctx, http.MethodGet, host, token, "/projects/"+escape(id), nil)
	if err != nil {
		return "", err
	}
	return "/projects/" + escape(py.AsDict(v)["id"]), nil
}
