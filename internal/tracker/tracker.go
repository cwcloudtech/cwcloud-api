// Package tracker tells who visits: the location of an address and what an user agent
// is.
package tracker

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/geo"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

const unknown = "unknown"

var (
	client = &http.Client{Timeout: time.Duration(py.EnvInt("TRACKER_LOCATION_TIMEOUT", 60)) * time.Second}
	// the services which locate an address, called as <url>/<ip>/json
	ipapiURL  = "https://ipapi.co"
	ipinfoURL = "https://ipinfo.io"
	// at most that many lookups at once for the logs
	slots = make(chan struct{}, 10)
	// pixel is a transparent PNG of 1x1
	pixel, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4//8/AwAI/AL+p5qgoAAAAABJRU5ErkJggg==")
)

// Image is the picture of TRACKER_IMAGE_PATH, a transparent pixel when there's none.
func Image() []byte {
	if b, err := os.ReadFile(py.Env("TRACKER_IMAGE_PATH", "tracker_image.png")); err == nil { // #nosec G304 G703
		return b
	}
	return pixel
}

// ClientHost is the address of the client as it's declared by the proxies: the raw
// headers, unlike web.ClientIP.
func ClientHost(r *http.Request) string {
	for _, h := range []string{"X-Real-IP", "X-Forwarded-For"} {
		if v := r.Header.Get(h); py.IsNotEmpty(v) {
			return v
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func lookup(ctx context.Context, base, ip string) (status int, body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+url.PathEscape(ip)+"/json", nil) // #nosec G704 -- a fixed host, and an escaped address
	if err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req) // #nosec G704
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, body, err
}

func object(body []byte) (py.Dict, error) {
	v, err := py.Decode(body)
	if err != nil {
		message, pos := py.JSONError(body)
		return nil, fmt.Errorf("%s: line 1 column %d (char %d)", message, pos+1, pos)
	}
	d, ok := v.(py.Dict)
	if !ok {
		return nil, errors.New("unexpected answer")
	}
	return d, nil
}

func get(d py.Dict, key string, def any) any {
	if v, ok := d[key]; ok {
		return v
	}
	return def
}

// Locate is what ipapi.co then ipinfo.io know about the address. None of them being
// reachable isn't an error: the status is ko.
func Locate(ctx context.Context, ip string) py.Dict {
	infos := py.Dict{"status": "ko", "ip": ip}
	warn := func(service string, err error) {
		logger.Warnf(ctx, "[get_infos_from_ip] unexpected error with %s: ip = %s, e.type = %T, e.msg = %v", service, ip, err, err)
	}

	status, body, err := lookup(ctx, ipapiURL, ip)
	var d py.Dict
	if err == nil {
		d, err = object(body)
	}
	switch {
	case status != 0 && !py.IsResponseOK(status):
		infos["status_code"] = status
		if err != nil {
			warn("ipapi.co", err)
			infos["reason"] = err.Error()
		} else {
			infos["reason"] = get(d, "reason", unknown)
		}
	case err != nil:
		warn("ipapi.co", err)
		infos["reason"] = err.Error()
	default:
		infos["status"], infos["status_code"], infos["ip"] = "ok", status, get(d, "ip", ip)
		for key, from := range map[string]string{
			"city": "city", "region": "region", "country": "country_name", "region_code": "region_code", "country_iso": "country_code",
			"lookup": "country_code_iso3", "timezone": "timezone", "utc_offset": "country_code", "currency": "currency", "asn": "asn",
			"org": "org", "network": "network", "version": "version",
		} {
			infos[key] = get(d, from, unknown)
		}
	}

	status, body, err = lookup(ctx, ipinfoURL, ip)
	if err == nil && !py.IsResponseOK(status) {
		return infos
	}
	if err == nil {
		d, err = object(body)
	}
	if err != nil {
		warn("ipinfo.io", err)
		return infos
	}
	infos["status"], infos["status_code"] = "ok", status
	infos["hostname"], infos["loc"] = get(d, "hostname", unknown), get(d, "loc", unknown)
	for key, from := range map[string]string{
		"city": "city", "region": "region", "region_code": "region", "country": "country", "country_iso": "country", "lookup": "country",
		"timezone": "timezone", "ip": "ip",
	} {
		if py.IsEmpty(infos[key]) || infos[key] == unknown {
			infos[key] = get(d, from, unknown)
		}
	}
	return infos
}

// Log logs where a sensitive call comes from. The lookup of a public address goes on in
// the background: the caller doesn't wait for the third parties.
func Log(ctx context.Context, r *http.Request, function, email string) {
	host := ClientHost(r)
	write := func(ctx context.Context, infos py.Dict) {
		logger.Infof(ctx, "[track][%s] email = %s, host = %s, infos = %s", function, email, host, py.Str(infos))
	}
	if !geo.IsPublic(host) {
		write(ctx, py.Dict{})
		return
	}
	select {
	case slots <- struct{}{}:
	default:
		write(ctx, py.Dict{})
		return
	}
	go func(ctx context.Context) {
		defer func() {
			<-slots
			if e := recover(); e != nil {
				logger.Warnf(ctx, "[track] unexpected error: %v", e)
			}
		}()
		write(ctx, Locate(ctx, host))
	}(cid.Detach(ctx))
}
