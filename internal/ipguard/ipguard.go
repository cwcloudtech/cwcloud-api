// Package ipguard protects the routes and traces their use. For every request it
//   - refuses the banned IPs (403 ip_banned), letting everybody in when the list
//     can't be read;
//   - refuses for a while the callers whose authentication keeps failing (401);
//   - once answered, records in the background the visit, the link between the IP and
//     its user, and an audit_log row for each write.
//
// Nothing in the background ever affects a request.
package ipguard

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/geo"
	"cwcloud-api/internal/jwt"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// The audited actions which aren't a request.
const (
	ActionFirstSeen = "ip.first_seen"
	ActionBan       = "ip.ban"
	ActionUnban     = "ip.unban"

	window       = time.Minute
	alertTTL     = time.Hour
	actorTTL     = 5 * time.Minute
	maxQueue     = 10000
	maxCallers   = 50000
	sweepingTime = 6 * time.Hour
)

var (
	enabled      = py.EnvBool("IP_GUARD_ENABLED", true)
	auditEnabled = py.EnvBool("AUDIT_ENABLED", true)
	retention    = py.EnvInt("AUDIT_RETENTION_DAYS", 365)
	excluded     = split(os.Getenv("AUDIT_EXCLUDED_PATHS"))
	banTTL       = time.Duration(py.EnvInt("IP_BAN_CACHE_TTL", 30)) * time.Second
	failuresMax  = py.EnvInt("AUTH_FAILURES_MAX", 10)
	// never depending on the database (probes, scrapers)
	infra = []string{"/metrics", "/v1/metrics", "/v1/health", "/health"}
)

func split(s string) []string {
	out := []string{}
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isInfra(path string) bool {
	for _, p := range infra {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func isAudited(method, path string) bool {
	if !auditEnabled || isInfra(path) {
		return false
	}
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return false
	}
	for _, p := range excluded {
		if strings.HasPrefix(path, p) {
			return false
		}
	}
	return true
}

// Middleware is the guard, inside the correlation id one.
func Middleware(next http.Handler) http.Handler {
	if !enabled {
		return next
	}
	startWorkers()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isInfra(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		ctx, method, path := r.Context(), r.Method, r.URL.Path
		ip := web.ClientIP(r)
		if ip == "None" {
			next.ServeHTTP(w, r)
			return
		}
		if bans.has(ctx, ip) {
			if alerts.first("ip:" + ip) {
				logger.Warnf(ctx, "[BAN] :rotating_light: banned ip %s tried %s %s", ip, method, path)
			}
			answer(w, http.StatusForbidden, web.KO(ctx, "this ip address is banned", "ip_banned"))
			return
		}
		userToken, authToken := r.Header.Get("X-User-Token"), r.Header.Get("X-Auth-Token")
		caller := callerKey(ip, method, path, userToken, authToken)
		if left := failures.retryAfter(caller); left > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(left))
			answer(w, http.StatusUnauthorized, web.KO(ctx, "authentification failed", "auth_failed"))
			return
		}

		start := time.Now()
		rec := &web.Recorder{ResponseWriter: w}
		defer func() {
			if web.AuthFailed(r) && failures.record(caller) && alerts.first("auth:"+ip) {
				with := "without any credential"
				if py.IsNotEmpty(userToken) || py.IsNotEmpty(authToken) {
					with = "with an invalid or expired credential"
				}
				logger.Warnf(ctx, "[auth] :rotating_light: ip %s keeps calling %s %s %s: refused for a while after %d failures in a minute (it can be banned from the IP addresses of the admin console)", ip, method, path, with, failuresMax)
			}
			status := rec.Status
			if status == 0 {
				status = http.StatusInternalServerError
			}
			submit(visit{
				ip: ip, method: method, path: path, route: web.RouteOf(r), status: status, cid: cid.Get(ctx),
				userToken: userToken, authToken: authToken, audited: isAudited(method, path), ms: time.Since(start).Milliseconds(),
			})
		}()
		next.ServeHTTP(rec, r)
	})
}

func answer(w http.ResponseWriter, status int, body any) {
	b, _ := py.JSON(body)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// banCache is the list of the banned IPs, read again every IP_BAN_CACHE_TTL seconds.
type banCache struct {
	sync.RWMutex
	ips    map[string]bool
	loaded time.Time
	load   sync.Mutex
}

var bans = &banCache{ips: map[string]bool{}}

func (b *banCache) stale() bool {
	b.RLock()
	defer b.RUnlock()
	return time.Since(b.loaded) > banTTL
}

func (b *banCache) has(ctx context.Context, ip string) bool {
	if b.stale() {
		b.load.Lock()
		if b.stale() {
			b.refresh(ctx)
		}
		b.load.Unlock()
	}
	b.RLock()
	defer b.RUnlock()
	return b.ips[ip]
}

func (b *banCache) refresh(ctx context.Context) {
	rows, err := db.Rows(ctx, "SELECT ip FROM ip_address WHERE data ? 'ban'")
	b.Lock()
	defer b.Unlock()
	b.loaded = time.Now()
	if err != nil {
		logger.Warnf(ctx, "[ip_guard] could not load the banned ips, allowing: %v", err)
		return
	}
	b.ips = make(map[string]bool, len(rows))
	for _, r := range rows {
		b.ips[py.AsStr(r["ip"])] = true
	}
}

// SetBanned updates the list of this process at once.
func SetBanned(ip string, banned bool) {
	bans.Lock()
	defer bans.Unlock()
	if banned {
		bans.ips[ip] = true
	} else {
		delete(bans.ips, ip)
	}
}

// once tells the first time a key is seen during the ttl.
type once struct {
	sync.Mutex
	ttl  time.Duration
	seen map[string]time.Time
}

func newOnce(ttl time.Duration) *once { return &once{ttl: ttl, seen: map[string]time.Time{}} }

func (o *once) first(key string) bool {
	now := time.Now()
	o.Lock()
	defer o.Unlock()
	if last, ok := o.seen[key]; ok && now.Sub(last) < o.ttl {
		return false
	}
	if len(o.seen) >= 100000 {
		for k, t := range o.seen {
			if now.Sub(t) >= o.ttl {
				delete(o.seen, k)
			}
		}
		if len(o.seen) >= 100000 {
			o.seen = map[string]time.Time{}
		}
	}
	o.seen[key] = now
	return true
}

var (
	alerts = newOnce(alertTTL)
	visits = newOnce(time.Hour)
	links  = newOnce(time.Hour)
)

type failure struct {
	start time.Time
	count int
}

// authFailures counts the refused credentials. A caller is an IP with its credential
// on an endpoint: neither the valid users behind the same IP nor the public
// endpoints are refused.
type authFailures struct {
	sync.Mutex
	m map[string]failure
}

var failures = &authFailures{m: map[string]failure{}}

func tokenKey(kind, token string) string {
	h := sha256.Sum256([]byte(token))
	return kind + ":" + hex.EncodeToString(h[:])
}

func callerKey(ip, method, path, userToken, authToken string) string {
	credential := "none"
	switch {
	case py.IsNotEmpty(userToken):
		credential = tokenKey("u", userToken)
	case py.IsNotEmpty(authToken):
		credential = tokenKey("k", authToken)
	}
	return ip + "|" + method + " " + path + "|" + credential
}

func (a *authFailures) retryAfter(key string) int {
	a.Lock()
	defer a.Unlock()
	f, ok := a.m[key]
	left := time.Until(f.start.Add(window))
	if !ok || failuresMax <= 0 || f.count < failuresMax || left <= 0 {
		return 0
	}
	return int(math.Ceil(left.Seconds()))
}

// record is true when this failure reaches the limit.
func (a *authFailures) record(key string) bool {
	now := time.Now()
	a.Lock()
	defer a.Unlock()
	f, ok := a.m[key]
	if !ok && len(a.m) >= maxCallers {
		for k, x := range a.m {
			if now.Sub(x.start) >= window {
				delete(a.m, k)
			}
		}
		if len(a.m) >= maxCallers {
			a.m = map[string]failure{}
		}
	}
	if !ok || now.Sub(f.start) >= window {
		f = failure{start: now}
	}
	f.count++
	a.m[key] = f
	return f.count == failuresMax
}

type visit struct {
	ip, method, path, route, cid string
	userToken, authToken         string
	status                       int
	audited                      bool
	ms                           int64
}

var queue chan visit

func startWorkers() {
	if queue != nil {
		return
	}
	queue = make(chan visit, maxQueue)
	for range max(py.EnvInt("IP_GUARD_WORKERS", 2), 1) {
		go func() {
			for v := range queue {
				ctx := cid.With(context.Background(), v.cid)
				if err := track(ctx, v); err != nil {
					logger.Warnf(ctx, "[ip_guard] background task failed: %v", err)
				}
			}
		}()
	}
}

func submit(v visit) {
	select {
	case queue <- v:
	default:
		logger.Quiet(context.Background(), logger.WARN, "[ip_guard] background queue is full, dropping a task")
	}
}

func track(ctx context.Context, v visit) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("panic: %v", e)
		}
	}()
	if visits.first(v.ip) {
		isNew, err := recordIP(ctx, v.ip)
		if err != nil {
			return err
		}
		if isNew {
			g, err := Geolocate(ctx, v.ip)
			if err != nil {
				return err
			}
			var found any
			if g != nil {
				found = g
			}
			if err := Audit(ctx, ActionFirstSeen, nil, py.Obj{{K: "ip", V: v.ip}, {K: "geo", V: found}, {K: "path", V: v.path}, {K: "cid", V: v.cid}}); err != nil {
				return err
			}
		}
	}
	id, email := actor(ctx, v.userToken, v.authToken)
	if id != nil && links.first(fmt.Sprintf("%d|%s", *id, v.ip)) {
		if err := link(ctx, v.ip, *id); err != nil {
			return err
		}
	}
	if !v.audited {
		return nil
	}
	var route any
	target := v.path
	if v.route != "" && v.status != http.StatusTemporaryRedirect {
		route, target = v.route, v.route
	}
	return Audit(ctx, v.method+" "+target, id, py.Obj{
		{K: "method", V: v.method}, {K: "path", V: v.path}, {K: "route", V: route}, {K: "status", V: v.status}, {K: "ip", V: v.ip},
		{K: "cid", V: v.cid}, {K: "email", V: email}, {K: "duration_ms", V: v.ms},
	})
}

type cachedActor struct {
	id    *int64
	email any
	at    time.Time
}

var (
	actorsMu sync.Mutex
	actors   = map[string]cachedActor{}
)

// actor is the caller of a request, nil for an anonymous or unknown one.
func actor(ctx context.Context, userToken, authToken string) (*int64, any) {
	key := ""
	switch {
	case py.IsNotEmpty(userToken):
		key = tokenKey("u", userToken)
	case py.IsNotEmpty(authToken):
		key = tokenKey("k", authToken)
	default:
		return nil, nil
	}
	actorsMu.Lock()
	c, ok := actors[key]
	actorsMu.Unlock()
	if ok && time.Since(c.at) < actorTTL {
		return c.id, c.email
	}
	var user *models.User
	if py.IsNotEmpty(userToken) {
		if claims, err := jwt.Decode(userToken); err == nil && py.IsNotEmpty(claims["email"]) {
			user, _ = web.UserByEmail(ctx, py.AsStr(claims["email"]))
		}
	} else if k, err := db.First[models.ApiKeys](ctx, "WHERE secret_key = $1", authToken); err == nil && k != nil {
		user, _ = web.UserByID(ctx, k.UserID)
	}
	c = cachedActor{at: time.Now()}
	if user != nil {
		id := int64(user.ID)
		c.id, c.email = &id, py.Deref(user.Email)
	}
	actorsMu.Lock()
	if len(actors) > 10000 {
		actors = map[string]cachedActor{}
	}
	actors[key] = c
	actorsMu.Unlock()
	return c.id, c.email
}

func recordIP(ctx context.Context, ip string) (bool, error) {
	v, err := db.Scalar[bool](ctx, `INSERT INTO ip_address (ip, data, created_at, updated_at) VALUES ($1, '{}'::jsonb, NOW(), NOW())
		ON CONFLICT (ip) DO UPDATE SET updated_at = NOW() RETURNING (xmax = 0)`, ip)
	return v, err
}

func link(ctx context.Context, ip string, userID int64) error {
	if _, err := db.Exec(ctx, "INSERT INTO ip_address (ip, data, created_at, updated_at) VALUES ($1, '{}'::jsonb, NOW(), NOW()) ON CONFLICT (ip) DO NOTHING", ip); err != nil {
		return err
	}
	_, err := db.Exec(ctx, `INSERT INTO ip_address_user (ip, user_id, data, created_at, updated_at) VALUES ($1, $2, '{"count": 1}'::jsonb, NOW(), NOW())
		ON CONFLICT (ip, user_id) DO UPDATE SET
		data = CASE WHEN ip_address_user.updated_at < date_trunc('day', NOW())
		THEN jsonb_set(ip_address_user.data, '{count}', to_jsonb(COALESCE((ip_address_user.data->>'count')::int, 0) + 1))
		ELSE ip_address_user.data END, updated_at = NOW()`, ip, userID)
	return err
}

// Audit writes a row of the audit trail.
func Audit(ctx context.Context, action string, userID *int64, data py.Obj) error {
	if r := []rune(action); len(r) > 255 {
		action = string(r[:255])
	}
	_, err := db.Exec(ctx, "INSERT INTO audit_log (user_id, action, data, created_at) VALUES ($1, $2, $3::text::jsonb, NOW())", userID, action, py.MustDumps(data))
	return err
}

// Geolocate stores the geo info of the IP, which is kept when the providers don't
// answer.
func Geolocate(ctx context.Context, ip string) (py.Dict, error) {
	g := geo.Locate(ctx, ip)
	if g == nil {
		return nil, nil
	}
	_, err := db.Exec(ctx, "UPDATE ip_address SET data = jsonb_set(data, '{geo}', $2::text::jsonb) WHERE ip = $1", ip, py.MustDumps(g))
	return g, err
}

// StartSweeper drops the audit rows older than AUDIT_RETENTION_DAYS (0 keeps them).
func StartSweeper(ctx context.Context) {
	if retention <= 0 {
		return
	}
	go func() {
		for ctx.Err() == nil {
			c := cid.Background()
			n, err := db.Exec(c, "DELETE FROM audit_log WHERE created_at < $1", time.Now().AddDate(0, 0, -retention).Format("2006-01-02 15:04:05.999999"))
			switch {
			case err != nil:
				logger.Warnf(c, "[ip_guard] audit purge failed: %v", err)
			case n > 0:
				logger.Infof(c, "[ip_guard] purged %d audit rows older than %d days", n, retention)
			}
			select {
			case <-ctx.Done():
			case <-time.After(sweepingTime):
			}
		}
	}()
}
