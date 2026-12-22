package account

import (
	"net/http"

	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// done is a success, with its message and its i18n code.
func done(status int, message, i18n string, extra ...py.KV) web.Response {
	o := py.Obj{{K: "status", V: "ok"}, {K: "message", V: message}}
	if i18n != "" {
		o = append(o, py.KV{K: "i18n_code", V: i18n})
	}
	return web.JSON(status, append(o, extra...))
}

// missing is the 404 of the administration routes, whose text is in "message".
func missing(c *web.Ctx, message, i18n string) web.Response {
	return web.JSON(http.StatusNotFound, py.Obj{{K: "status", V: "ko"}, {K: "message", V: message}, {K: "i18n_code", V: i18n}, {K: "cid", V: c.CID()}})
}

func userNotFound(c *web.Ctx, status int) web.Response {
	return c.KO(status, "user not found", "user_not_found")
}

// text is an optional field of a payload, nil when it's missing.
func text(d py.Dict, key string) *string {
	if s, ok := d[key].(string); ok {
		return &s
	}
	return nil
}
