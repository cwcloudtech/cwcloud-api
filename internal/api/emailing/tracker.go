package emailing

import (
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/tracker"
	"cwcloud-api/internal/web"
)

// track logs a visit, and answers a transparent picture or what's known of the visitor.
func track(c *web.Ctx) web.Response {
	host, now, website := tracker.ClientHost(c.R), py.NowISO(), c.Str("website")
	header := func(name string, missing any) any {
		if v := c.R.Header.Values(name); len(v) > 0 {
			return v[0]
		}
		return missing
	}
	userAgent, referrer := header("User-Agent", nil), header("Referer", "None")
	agent := tracker.Agent(py.AsStr(userAgent))
	payload := py.Obj{
		{K: "status", V: "ok"},
		{K: "type", V: "tracker"},
		{K: "time", V: now},
		{K: "host", V: host},
		{K: "user_agent", V: userAgent},
		{K: "referrer", V: referrer},
		{K: "website", V: website},
		{K: "device", V: agent["device"]},
		{K: "browser", V: agent["browser"]},
		{K: "os", V: agent["os"]},
		{K: "details", V: agent["details"]},
		{K: "infos", V: tracker.Locate(c.Context(), host)},
	}
	logger.Quiet(c.Context(), logger.INFO, payload)
	if c.Str("format") != "img" {
		return web.OK(payload)
	}
	return web.Bytes(200, "image/png", tracker.Image()).
		With("x-cwcloud-client-host", host).
		With("x-cwcloud-user-agent", py.AsStr(userAgent)).
		With("x-cwcloud-website", website).
		With("x-cwcloud-referrer", py.AsStr(referrer)).
		With("x-cwcloud-time", now)
}
