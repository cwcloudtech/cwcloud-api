package faas

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/monitor"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

var maxMonitors = int64(py.EnvInt("MONITORS_MAX_NUMBER", 50))

func postImalive(c *web.Ctx) web.Response {
	monitor.Ingest(c.Context(), c.Payload(), c.User.ID)
	return web.JSON(http.StatusCreated, py.Obj{{K: "status", V: "ok"}, {K: "message", V: "imalive payload processed"}, {K: "value", V: nil}})
}

func listMonitors(c *web.Ctx, owner *int64) web.Response {
	family := c.OptStr("family")
	if py.IsEmpty(family) {
		family = nil
	}
	return list[models.Monitor](c, "WHERE ($1::int IS NULL OR user_id = $1) AND ($2::text IS NULL OR family = $2)", owner, family)
}

func monitorGetAllMonitors(c *web.Ctx) web.Response { return listMonitors(c, &c.User.ID) }

func adminMonitorGetAllMonitors(c *web.Ctx) web.Response { return listMonitors(c, nil) }

// oneMonitor is the one of the path: of the caller, or any of them.
func oneMonitor(c *web.Ctx, any bool) (*models.Monitor, *web.Response) {
	m, err := byID[models.Monitor](c.Context(), c.Str("monitor_id"))
	if err != nil {
		r := web.Fail(err)
		return nil, &r
	}
	if m == nil || !any && m.UserID != c.User.ID {
		r := c.KO(http.StatusNotFound, "Monitor not found", "monitor_not_found")
		return nil, &r
	}
	return m, nil
}

func getMonitor(c *web.Ctx, any bool) web.Response {
	m, r := oneMonitor(c, any)
	if r != nil {
		return *r
	}
	return web.Entity(m)
}

func monitorGetMonitorById(c *web.Ctx) web.Response { return getMonitor(c, false) }

func adminMonitorGetMonitorById(c *web.Ctx) web.Response { return getMonitor(c, true) }

func checkMonitor(c *web.Ctx) *web.Response {
	p := c.Payload()
	if p["type"] == "tcp" && !monitor.IsTCPURL(py.AsStr(p["url"])) {
		r := c.KO(http.StatusBadRequest, "Invalid TCP URL format", "invalid_tcp_url_format")
		return &r
	}
	if p["type"] == "http" && !py.IsHTTPStatusCode(py.AsStr(p["expected_http_code"])) {
		r := c.KO(http.StatusBadRequest, "Invalid HTTP status code", "invalid_http_status_code")
		return &r
	}
	return nil
}

// monitorValues are the columns given by the payload.
func monitorValues(p py.Dict) py.Dict {
	set := py.Dict{}
	for _, k := range []string{"family", "url", "method", "body", "expected_http_code", "expected_contain", "timeout", "username", "password", "check_tls", "level"} {
		set[k] = p[k]
	}
	set["headers"], set["callbacks"] = models.JSON{V: orEmpty(p["headers"])}, models.JSON{V: orEmpty(p["callbacks"])}
	set["updated_at"] = today().String()
	return set
}

func orEmpty(v any) []any {
	if l := py.AsList(v); l != nil {
		return l
	}
	return []any{}
}

func addMonitor(c *web.Ctx, owner int64) web.Response {
	ctx, p := c.Context(), c.Payload()
	if r := checkMonitor(c); r != nil {
		return *r
	}
	hash, name := util.HashedName(py.AsStr(p["name"]))
	m := &models.Monitor{UserID: owner, Type: py.AsStr(p["type"]), Name: name, Hash: &hash, URL: py.AsStr(p["url"]), CreatedAt: today().String(), UpdatedAt: today().String()}
	err := db.InTx(ctx, func(ctx context.Context) error {
		if err := db.Insert(ctx, m); err != nil {
			return err
		}
		set := monitorValues(p)
		for k, v := range set {
			if v == nil {
				// the default value of the column
				delete(set, k)
			}
		}
		if p["callbacks"] == nil {
			set["callbacks"] = models.JSON{V: json.RawMessage("null")}
		}
		_, err := db.Update[models.Monitor](ctx, set, "WHERE id = $1", m.ID)
		return err
	})
	if err != nil {
		return c.Err(err)
	}
	return success(http.StatusCreated, "Monitor successfully created", "monitor_created", py.KV{K: "id", V: m.ID})
}

func monitorCreateMonitor(c *web.Ctx) web.Response {
	n, err := db.Count[models.Monitor](c.Context(), "WHERE user_id = $1", c.User.ID)
	if err != nil {
		return c.Err(err)
	}
	if py.IsFalse(c.User.IsAdmin) && n >= maxMonitors {
		return c.KO(http.StatusForbidden, "User has reached the maximum number of monitors", "max_monitors_reached")
	}
	return addMonitor(c, c.User.ID)
}

func adminMonitorCreateMonitor(c *web.Ctx) web.Response {
	owner, _ := c.Payload()["user_id"].(int64)
	return addMonitor(c, owner)
}

func saveMonitor(c *web.Ctx, any bool) web.Response {
	p := c.Payload()
	m, r := oneMonitor(c, any)
	if r != nil {
		return *r
	}
	if r := checkMonitor(c); r != nil {
		return *r
	}
	set := monitorValues(p)
	hash := py.Val(m.Hash)
	if i := strings.LastIndexByte(m.Name, '-'); py.IsEmpty(hash) && i >= 0 {
		// the oldest monitors have no hash but in their name
		hash = m.Name[i+1:]
		if len(hash) <= 10 {
			set["hash"] = hash
		}
	}
	set["name"] = py.AsStr(p["name"])
	if py.IsNotEmpty(hash) {
		set["name"] = py.AsStr(p["name"]) + "-" + hash
	}
	if any {
		set["user_id"] = p["user_id"]
	}
	if _, err := db.Update[models.Monitor](c.Context(), set, "WHERE id = $1", m.ID); err != nil {
		return c.Err(err)
	}
	return success(http.StatusOK, "Monitor successfully updated", "monitor_updated", py.KV{K: "id", V: c.Str("monitor_id")})
}

func monitorUpdateMonitorById(c *web.Ctx) web.Response { return saveMonitor(c, false) }

func adminMonitorUpdateMonitorById(c *web.Ctx) web.Response { return saveMonitor(c, true) }

func dropMonitor(c *web.Ctx, any bool) web.Response {
	m, r := oneMonitor(c, any)
	if r != nil {
		return *r
	}
	if _, err := db.Delete[models.Monitor](c.Context(), "WHERE id = $1", m.ID); err != nil {
		return c.Err(err)
	}
	return success(http.StatusOK, "Monitor successfully deleted", "monitor_deleted", py.KV{K: "id", V: c.Str("monitor_id")})
}

func monitorDeleteMonitor(c *web.Ctx) web.Response { return dropMonitor(c, false) }

func adminMonitorDeleteMonitor(c *web.Ctx) web.Response { return dropMonitor(c, true) }
