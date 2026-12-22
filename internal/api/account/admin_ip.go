package account

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/ipguard"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

const maxLimit = 200

// filter builds a WHERE clause: every value is bound.
type filter struct {
	where []string
	args  []any
}

// add takes a clause where each %[1]s is the placeholder of the value.
func (f *filter) add(clause string, value any) {
	f.args = append(f.args, value)
	f.where = append(f.where, fmt.Sprintf(clause, fmt.Sprintf("$%d", len(f.args))))
}

func (f *filter) sql() string {
	return " WHERE " + strings.Join(append([]string{"TRUE"}, f.where...), " AND ")
}

// pageOf is the page (the first one is 0) and its size.
func pageOf(c *web.Ctx) (page, limit int64) {
	if limit = c.Int("limit"); limit == 0 {
		limit = 50
	}
	return max(c.Int("page"), 0), min(max(limit, 1), maxLimit)
}

var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func like(term string) string { return "%" + likeEscape.Replace(strings.TrimSpace(term)) + "%" }

func paged(total int64, page, limit int64, results []any) web.Response {
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "total", V: total}, {K: "page", V: page}, {K: "limit", V: limit}, {K: "results", V: results}})
}

const ipColumns = "SELECT i.ip, i.data, i.created_at, i.updated_at FROM ip_address i"

// ipViews adds the users seen behind each address.
func ipViews(ctx context.Context, rows []py.Dict) ([]any, error) {
	ips := make([]string, len(rows))
	for i, r := range rows {
		ips[i] = py.AsStr(r["ip"])
	}
	links, err := db.Rows(ctx, `SELECT iu.ip, u.id, u.email, u.is_admin, iu.data, iu.created_at, iu.updated_at
		FROM ip_address_user iu JOIN "user" u ON u.id = iu.user_id WHERE iu.ip = ANY($1) ORDER BY iu.updated_at DESC`, ips)
	if err != nil {
		return nil, err
	}
	users := map[string][]any{}
	for _, l := range links {
		count := py.AsDict(l["data"])["count"]
		if count == nil {
			count = 0
		}
		ip := py.AsStr(l["ip"])
		users[ip] = append(users[ip], py.Obj{{K: "id", V: l["id"]}, {K: "email", V: l["email"]}, {K: "is_admin", V: l["is_admin"] == true},
			{K: "count", V: count}, {K: "first_seen", V: l["created_at"]}, {K: "last_seen", V: l["updated_at"]}})
	}
	out := make([]any, len(rows))
	for i, r := range rows {
		data := py.AsDict(r["data"])
		_, banned := data["ban"]
		out[i] = py.Obj{{K: "ip", V: r["ip"]}, {K: "banned", V: banned}, {K: "ban", V: data["ban"]}, {K: "geo", V: data["geo"]},
			{K: "first_seen", V: r["created_at"]}, {K: "last_seen", V: r["updated_at"]}, {K: "users", V: append([]any{}, users[ips[i]]...)}}
	}
	return out, nil
}

func getIps(c *web.Ctx) web.Response {
	ctx := c.Context()
	page, limit := pageOf(c)
	f := &filter{}
	if banned, ok := c.Param("banned").(bool); ok {
		f.add("(i.data ? 'ban') = %[1]s", banned)
	}
	if id := c.OptInt("user_id"); id != nil {
		f.add("EXISTS (SELECT 1 FROM ip_address_user f WHERE f.ip = i.ip AND f.user_id = %[1]s::bigint)", *id)
	}
	if search := c.Str("search"); py.IsNotEmpty(search) {
		f.add(`(i.ip ILIKE %[1]s OR i.data->'geo'->>'country' ILIKE %[1]s OR i.data->'geo'->>'city' ILIKE %[1]s
			OR i.data->'geo'->>'org' ILIKE %[1]s OR i.data->'geo'->>'isp' ILIKE %[1]s OR i.data->'ban'->>'reason' ILIKE %[1]s
			OR EXISTS (SELECT 1 FROM ip_address_user s JOIN "user" su ON su.id = s.user_id WHERE s.ip = i.ip AND su.email ILIKE %[1]s))`, like(search))
	}
	total, err := db.Scalar[int64](ctx, "SELECT COUNT(*) FROM ip_address i"+f.sql(), f.args...)
	if err != nil {
		return web.Fail(err)
	}
	n := len(f.args)
	rows, err := db.Rows(ctx, ipColumns+f.sql()+fmt.Sprintf(" ORDER BY i.updated_at DESC, i.ip LIMIT $%d OFFSET $%d", n+1, n+2), append(f.args, limit, page*limit)...)
	if err != nil {
		return web.Fail(err)
	}
	views, err := ipViews(ctx, rows)
	if err != nil {
		return web.Fail(err)
	}
	return paged(total, page, limit, views)
}

func getIpStats(c *web.Ctx) web.Response {
	rows, err := db.Rows(c.Context(), `SELECT 'ok' AS status, COUNT(*) AS total, COUNT(*) FILTER (WHERE data ? 'ban') AS banned,
		COUNT(*) FILTER (WHERE updated_at >= date_trunc('day', NOW())) AS seen_today,
		COUNT(*) FILTER (WHERE created_at >= date_trunc('day', NOW())) AS new_today FROM ip_address`)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(rows[0])
}

// withIP runs next with the canonical address of the path.
func withIP(c *web.Ctx, next func(ip string) web.Response) web.Response {
	ip := web.NormalizeIP(c.Str("ip"))
	if ip == "" {
		return c.KO(http.StatusBadRequest, "invalid ip address", "invalid_ip")
	}
	return next(ip)
}

// answerIP is the current state of an address.
func answerIP(c *web.Ctx, ip string) web.Response {
	rows, err := db.Rows(c.Context(), ipColumns+" WHERE i.ip = $1", ip)
	if err != nil {
		return web.Fail(err)
	}
	if len(rows) == 0 {
		return ipNotFound(c)
	}
	views, err := ipViews(c.Context(), rows)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(append(py.Obj{{K: "status", V: "ok"}}, views[0].(py.Obj)...))
}

func ipNotFound(c *web.Ctx) web.Response {
	return c.KO(http.StatusNotFound, "ip not found", "ip_not_found")
}

func getIp(c *web.Ctx) web.Response {
	return withIP(c, func(ip string) web.Response { return answerIP(c, ip) })
}

func banAction(c *web.Ctx) web.Response {
	return withIP(c, func(ip string) web.Response {
		if c.Payload()["action"] == "ban" {
			return ban(c, ip)
		}
		return unban(c, ip)
	})
}

// ban refuses to lock an administrator out: neither the address of an administrator nor
// the one of the caller can be banned.
func ban(c *web.Ctx, ip string) web.Response {
	ctx := c.Context()
	if ip == web.ClientIP(c.R) {
		return c.KO(http.StatusConflict, "you can not ban your own ip address", "ip_ban_self")
	}
	linked, err := db.Scalar[bool](ctx, `SELECT EXISTS(SELECT 1 FROM ip_address_user iu JOIN "user" u ON u.id = iu.user_id WHERE iu.ip = $1 AND u.is_admin)`, ip)
	if err != nil {
		return web.Fail(err)
	}
	if linked {
		return c.KO(http.StatusConflict, "this ip address is associated with an admin account", "ip_ban_admin")
	}
	var reason any
	if r := strings.TrimSpace(py.AsStr(c.Payload()["reason"])); r != "" {
		reason = r
	}
	err = db.InTx(ctx, func(ctx context.Context) error {
		_, err := db.Exec(ctx, `INSERT INTO ip_address (ip, data, created_at, updated_at) VALUES ($1, jsonb_build_object('ban', $2::text::jsonb), NOW(), NOW())
			ON CONFLICT (ip) DO UPDATE SET data = jsonb_set(ip_address.data, '{ban}', $2::text::jsonb)`,
			ip, py.MustDumps(py.Obj{{K: "reason", V: reason}, {K: "by", V: c.User.Email}, {K: "at", V: py.NowISO()}}))
		if err != nil {
			return err
		}
		return ipguard.Audit(ctx, ipguard.ActionBan, &c.User.ID, py.Obj{{K: "ip", V: ip}, {K: "reason", V: reason}, {K: "email", V: c.User.Email}, {K: "cid", V: c.CID()}})
	})
	if err != nil {
		return web.Fail(err)
	}
	ipguard.SetBanned(ip, true)
	logger.Infof(ctx, "[BAN] :no_entry: ip = %s, reason = %s, by = %s", ip, py.Str(reason), py.Str(c.User.Email))
	return answerIP(c, ip)
}

func unban(c *web.Ctx, ip string) web.Response {
	ctx, found := c.Context(), false
	err := db.InTx(ctx, func(ctx context.Context) error {
		n, err := db.Exec(ctx, "UPDATE ip_address SET data = data - 'ban' WHERE ip = $1", ip)
		if found = n > 0; err != nil || !found {
			return err
		}
		return ipguard.Audit(ctx, ipguard.ActionUnban, &c.User.ID, py.Obj{{K: "ip", V: ip}, {K: "email", V: c.User.Email}, {K: "cid", V: c.CID()}})
	})
	if err != nil {
		return web.Fail(err)
	}
	if !found {
		return ipNotFound(c)
	}
	ipguard.SetBanned(ip, false)
	logger.Infof(ctx, "[UNBAN] :white_check_mark: ip = %s, by = %s", ip, py.Str(c.User.Email))
	return answerIP(c, ip)
}

// refreshGeo locates the address again.
func refreshGeo(c *web.Ctx) web.Response {
	return withIP(c, func(ip string) web.Response {
		known, err := db.Count[models.IpAddress](c.Context(), "WHERE ip = $1", ip)
		if err != nil {
			return web.Fail(err)
		}
		if known == 0 {
			return ipNotFound(c)
		}
		if _, err := ipguard.Geolocate(c.Context(), ip); err != nil {
			return web.Fail(err)
		}
		return answerIP(c, ip)
	})
}

// auditDate reads the bound of a period: with end, a day alone is a whole one. nil
// without date, ok is false for an invalid one.
func auditDate(value string, end bool) (date any, ok bool) {
	if py.IsEmpty(value) {
		return nil, true
	}
	day := len(value) <= 10
	if t, err := time.Parse("20060102", value); err == nil {
		value = t.Format("2006-01-02")
	}
	if len(value) == len("2006-01-02T15") {
		value += ":00"
	}
	if len(value) < 10 || value[4] != '-' {
		return nil, false
	}
	d, reason := web.ParseDateTime(value)
	if reason != "" {
		return nil, false
	}
	if end && day {
		d.Time = d.AddDate(0, 0, 1)
	}
	if d.Naive {
		return models.Time{Time: d.Time}, true
	}
	// compared in the zone of the database session, that of the column
	return models.Time{Time: d.Local()}, true
}

func getAudit(c *web.Ctx) web.Response {
	ctx := c.Context()
	page, limit := pageOf(c)
	from, ok1 := auditDate(c.Str("date_from"), false)
	to, ok2 := auditDate(c.Str("date_to"), true)
	if !ok1 || !ok2 {
		return c.KO(http.StatusBadRequest, "invalid date", "invalid_date")
	}
	f := &filter{}
	if id := c.OptInt("user_id"); id != nil {
		f.add("a.user_id = %[1]s::bigint", *id)
	}
	if action := c.Str("action"); py.IsNotEmpty(action) {
		f.add("a.action ILIKE %[1]s", like(action))
	}
	if ip := c.Str("ip"); py.IsNotEmpty(ip) {
		if n := web.NormalizeIP(ip); n != "" {
			ip = n
		}
		f.add("a.data->>'ip' = %[1]s", strings.TrimSpace(ip))
	}
	if search := c.Str("search"); py.IsNotEmpty(search) {
		f.args = append(f.args, strings.TrimSpace(search))
		f.add(fmt.Sprintf(`(a.action ILIKE %%[1]s OR a.data->>'email' ILIKE %%[1]s OR u.email ILIKE %%[1]s OR a.data->>'path' ILIKE %%[1]s
			OR a.data->>'ip' ILIKE %%[1]s OR a.data->>'cid' = $%d)`, len(f.args)), like(search))
	}
	if from != nil {
		f.add("a.created_at >= %[1]s", from)
	}
	if to != nil {
		f.add("a.created_at < %[1]s", to)
	}
	base := ` FROM audit_log a LEFT JOIN "user" u ON u.id = a.user_id` + f.sql()
	total, err := db.Scalar[int64](ctx, "SELECT COUNT(*)"+base, f.args...)
	if err != nil {
		return web.Fail(err)
	}
	n := len(f.args)
	rows, err := db.Rows(ctx, "SELECT a.id, a.user_id, u.email, a.action, a.data, a.created_at"+base+
		fmt.Sprintf(" ORDER BY a.created_at DESC LIMIT $%d OFFSET $%d", n+1, n+2), append(f.args, limit, page*limit)...)
	if err != nil {
		return web.Fail(err)
	}
	results := make([]any, len(rows))
	for i, r := range rows {
		data := py.AsDict(r["data"])
		if data == nil {
			data = py.Dict{}
		}
		if py.AsStr(r["email"]) == "" {
			r["email"] = data["email"]
		}
		r["data"] = data
		results[i] = r
	}
	return paged(total, page, limit, results)
}
