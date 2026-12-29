package web

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/openapi"
	"cwcloud-api/internal/py"
)

const maxFormMemory = 32 << 20

// Router serves the routes.
type Router struct {
	mux      *chi.Mux
	contract *contract
	served   map[string]bool
}

// NewRouter returns a router with the documentation and the metrics.
func NewRouter() *Router {
	r := &Router{mux: chi.NewRouter(), contract: loadContract(), served: map[string]bool{}}
	r.mux.NotFound(func(w http.ResponseWriter, req *http.Request) { r.missing(w, req, http.StatusNotFound) })
	r.mux.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) { r.missing(w, req, http.StatusMethodNotAllowed) })
	page := func(contentType, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = io.WriteString(w, body)
		}
	}
	for path, h := range map[string]http.HandlerFunc{
		"/":             page("text/html; charset=utf-8", openapi.Swagger()),
		"/redoc":        page("text/html; charset=utf-8", openapi.Redoc()),
		"/openapi.json": page("application/json", string(openapi.Document())),
		"/favicon.ico":  page("image/x-icon", string(openapi.Favicon)),
	} {
		r.mux.Get(path, h)
		r.mux.Head(path, h)
	}
	metrics := obs.Handler()
	r.mux.Method(http.MethodGet, "/metrics", metrics)
	r.mux.Method(http.MethodGet, "/v1/metrics", metrics)
	r.served["get /metrics"], r.served["get /v1/metrics"] = true, true
	return r
}

// Prefix is the path of a route with the API version.
func Prefix(path string) string { return "/" + config.APIVersion + path }

func (rt Route) fullPath() string {
	if rt.Unversioned {
		return rt.Path
	}
	return Prefix(rt.Path)
}

// Mount adds routes. One which isn't in openapi.json is a programming error.
func (r *Router) Mount(routes ...Route) {
	for _, rt := range routes {
		path := rt.fullPath()
		method := strings.ToLower(rt.Method)
		// "{name:path}", always the last one, is a parameter which may hold some "/"
		documented, pattern := strings.Replace(path, ":path}", "}", 1), path
		if i := strings.LastIndex(path, "{"); strings.HasSuffix(path, ":path}") {
			pattern = path[:i] + "*"
		}
		op := r.contract.Paths[documented][method]
		if op == nil {
			panic(fmt.Sprintf("the route %s %s is missing in openapi.json", rt.Method, path))
		}
		if rt.Shadowed {
			r.served[method+" "+documented] = true
			continue
		}
		if rt.Handler == nil {
			panic(fmt.Sprintf("the route %s %s has no handler", rt.Method, path))
		}
		r.served[method+" "+documented] = true
		r.mux.Method(strings.ToUpper(rt.Method), pattern, r.handle(rt, op))
	}
}

// Raw adds a handler outside of the contract (the websockets).
func (r *Router) Raw(method, path string, h http.HandlerFunc) {
	r.mux.Method(method, Prefix(path), http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		setRoute(req, Prefix(path))
		h(w, req)
	}))
}

// NotServed lists the operations of openapi.json without any route.
func (r *Router) NotServed() []string {
	out := []string{}
	for p, item := range r.contract.Paths {
		for m := range item {
			if !r.served[m+" "+p] {
				out = append(out, strings.ToUpper(m)+" "+p)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (r *Router) missing(w http.ResponseWriter, req *http.Request, status int) {
	allowed := func(path string) []string {
		methods := []string{}
		for _, m := range []string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"} {
			if r.mux.Match(chi.NewRouteContext(), m, path) {
				methods = append(methods, m)
			}
		}
		return methods
	}
	if status == http.StatusNotFound {
		other := req.URL.Path + "/"
		if strings.HasSuffix(req.URL.Path, "/") {
			other = strings.TrimSuffix(req.URL.Path, "/")
		}
		if other != "" && len(allowed(other)) > 0 {
			u := *req.URL
			u.Path, u.RawPath, u.Scheme, u.Host = other, "", "http", req.Host
			if req.TLS != nil || req.Header.Get("X-Forwarded-Proto") == "https" {
				u.Scheme = "https"
			}
			w.Header().Set("Location", u.String())
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		writeJSON(w, req, Detail(status, "Not Found"))
		return
	}
	writeJSON(w, req, Detail(status, "Method Not Allowed").With("Allow", strings.Join(allowed(req.URL.Path), ", ")))
}

func (r *Router) handle(rt Route, op *operation) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		setRoute(req, rt.fullPath())
		c := &Ctx{W: w, R: req, ctx: req.Context(), op: op}
		c.write(rt, c.serve(rt, op))
	}
}

func (c *Ctx) serve(rt Route, op *operation) (resp Response) {
	defer func() {
		if e := recover(); e != nil {
			if e == http.ErrAbortHandler {
				panic(e)
			}
			resp = Fail(fmt.Errorf("panic: %v", e))
			logger.Quiet(c.ctx, logger.ERROR, "[api] "+string(debug.Stack()))
		}
	}()

	body, bad := c.readBody(op)
	if bad != nil {
		return *bad
	}
	for _, g := range rt.Guards {
		if refused := g(c); refused != nil {
			return *refused
		}
	}
	v := &validator{}
	c.Params = py.Dict{}
	query := c.R.URL.Query()
	for _, in := range []string{"path", "query", "header"} {
		for _, p := range op.Parameters {
			if p.In == in {
				c.param(v, p, query)
			}
		}
	}
	if op.body != nil && !op.RawBody {
		switch {
		case body == nil && op.bodyRequired:
			if op.form {
				c.Body = v.check(op.body, py.Dict{}, []any{"body"})
				// each missing field of a form is reported without any input
				for i := range v.errs {
					if v.errs[i].Loc[0] == "body" {
						v.errs[i].Input = nil
					}
				}
			} else {
				v.add([]any{"body"}, "missing", "Field required", nil)
			}
		case body == nil:
			if op.form {
				c.Body = v.check(op.body, py.Dict{}, []any{"body"})
			}
		default:
			c.Body = v.check(op.body, body, []any{"body"})
			if op.form {
				for i := range v.errs {
					if v.errs[i].Type == "missing" {
						v.errs[i].Input = nil
					}
				}
			}
		}
	}
	if len(v.errs) > 0 {
		return Detail(http.StatusUnprocessableEntity, v.errs)
	}

	method := rt.CountMethod
	if method == "" {
		method = rt.Method
	}
	if rt.Span != "" {
		ctx, span := obs.Span(c.ctx, rt.Span, method, rt.Action)
		defer span.End()
		c.ctx = ctx
		c.R = c.R.WithContext(ctx)
	}
	if rt.Counter != nil {
		rt.Counter.Inc(c.ctx, method, rt.Action)
	}
	return rt.Handler(c)
}

func (c *Ctx) param(v *validator, p parameter, query map[string][]string) {
	var raw any
	sent := false
	switch p.In {
	case "path":
		raw, sent = chi.URLParam(c.R, p.Name), true
		if raw == "" {
			raw = chi.URLParam(c.R, "*")
		}
	case "query":
		if vals := query[p.Name]; len(vals) > 0 {
			raw, sent = vals[len(vals)-1], true
		}
	case "header":
		if h := c.R.Header.Values(p.Name); len(h) > 0 {
			raw, sent = h[len(h)-1], true
		}
	}
	loc := []any{p.In, p.Name}
	if !sent {
		if p.Required {
			v.add(loc, "missing", "Field required", nil)
			return
		}
		c.Params[p.Name] = v.def(p.Schema, loc)
		return
	}
	c.Params[p.Name] = v.check(p.Schema, raw, loc)
}

// readBody returns the payload, nil when there's none.
func (c *Ctx) readBody(op *operation) (any, *Response) {
	if op.body == nil {
		return nil, nil
	}
	if op.form {
		return c.readForm(op)
	}
	if op.RawBody {
		return nil, nil
	}
	raw, err := io.ReadAll(c.R.Body)
	if err != nil {
		r := Detail(http.StatusBadRequest, "There was an error parsing the body")
		return nil, &r
	}
	c.Raw = raw
	c.R.Body = io.NopCloser(bytes.NewReader(raw))
	if len(raw) == 0 {
		return nil, nil
	}
	ct, _, _ := mime.ParseMediaType(c.R.Header.Get("Content-Type"))
	if main, sub, _ := strings.Cut(ct, "/"); main != "application" || (sub != "json" && !strings.HasSuffix(sub, "+json")) {
		return string(raw), nil
	}
	body, err := py.Decode(raw)
	if err != nil {
		r := Detail(http.StatusUnprocessableEntity, []fieldError{jsonError(raw)})
		return nil, &r
	}
	return body, nil
}

func jsonError(raw []byte) fieldError {
	cause, pos := py.JSONError(raw)
	return fieldError{Type: "json_invalid", Loc: []any{"body", pos}, Msg: "JSON decode error", Input: py.Dict{}, Ctx: py.Obj{{K: "error", V: cause}}}
}

func (c *Ctx) readForm(op *operation) (any, *Response) {
	ct, _, _ := mime.ParseMediaType(c.R.Header.Get("Content-Type"))
	d := py.Dict{}
	switch ct {
	case "multipart/form-data":
		if err := c.R.ParseMultipartForm(maxFormMemory); err != nil {
			r := Detail(http.StatusBadRequest, "There was an error parsing the body")
			return nil, &r
		}
	case "application/x-www-form-urlencoded":
		if err := c.R.ParseForm(); err != nil {
			r := Detail(http.StatusBadRequest, "There was an error parsing the body")
			return nil, &r
		}
	default:
		return nil, nil
	}
	for k, v := range c.R.PostForm {
		// an empty field is a missing one
		if len(v) > 0 && v[len(v)-1] != "" {
			d[k] = v[len(v)-1]
		}
	}
	if c.R.MultipartForm != nil {
		for k, v := range c.R.MultipartForm.Value {
			if len(v) > 0 && v[len(v)-1] != "" {
				d[k] = v[len(v)-1]
			}
		}
		for k, f := range c.R.MultipartForm.File {
			if len(f) > 0 {
				if c.files == nil {
					c.files = map[string]*fileHeader{}
				}
				c.files[k] = f[len(f)-1]
				// checked as present: the handler reads it with File
				d[k] = f[len(f)-1].Filename
				if op.body.isList(k) {
					names := make([]any, len(f))
					for i, h := range f {
						names[i] = h.Filename
					}
					d[k] = names
				}
			}
		}
	}
	return d, nil
}

func (c *Ctx) write(rt Route, r Response) {
	if r.raised {
		c.logRaised(rt, r)
	}
	if r.Status == http.StatusUnauthorized && r.raised {
		if o, ok := r.Body.(py.Obj); ok && (o.Get("i18n_code") == "auth_failed" || o.Get("i18n_code") == "api_key_expired") {
			MarkAuthFailed(c.R)
		}
	}
	switch {
	case r.Stream != nil:
		c.headers(r)
		c.W.WriteHeader(r.Status)
		if err := r.Stream(c.W); err != nil {
			logger.Quiet(c.ctx, logger.WARN, "[api] the answer has been interrupted: "+err.Error())
		}
	case r.Data != nil:
		c.headers(r)
		c.W.Header().Set("Content-Length", strconv.Itoa(len(r.Data)))
		c.W.WriteHeader(r.Status)
		_, _ = c.W.Write(r.Data)
	default:
		writeJSON(c.W, c.R, r)
	}
}

func (c *Ctx) headers(r Response) {
	for k, v := range r.Header {
		c.W.Header()[k] = v
	}
	if r.ContentType != "" {
		c.W.Header().Set("Content-Type", r.ContentType)
	} else if len(r.Data) == 0 && r.Stream == nil {
		// no sniffing of an empty body
		c.W.Header()["Content-Type"] = nil
	}
}

func (c *Ctx) logRaised(rt Route, r Response) {
	where := fmt.Sprintf("%s %s from %s", c.R.Method, rt.fullPath(), ClientIP(c.R))
	switch {
	case r.detail != "":
		logger.Errorf(c.ctx, "[api] %s on %s", r.detail, where)
	case r.Status >= 500:
		logger.Errorf(c.ctx, "[api] %d on %s: %s", r.Status, where, py.Str(r.Body))
	default:
		code := any(nil)
		if o, ok := r.Body.(py.Obj); ok {
			code = o.Get("i18n_code")
		} else if d, ok := r.Body.(py.Dict); ok {
			code = d["i18n_code"]
		}
		// a refused request isn't an incident: in the logs, without a notification
		logger.Quiet(c.ctx, logger.WARN, fmt.Sprintf("[api] %d %s on %s: %s", r.Status, py.Str(code), where, py.Str(r.Body)))
	}
}

func writeJSON(w http.ResponseWriter, req *http.Request, r Response) {
	b, err := py.JSON(r.Body)
	if err != nil {
		logger.Errorf(req.Context(), "[api] the answer of %s %s can't be encoded: %v", req.Method, req.URL.Path, err)
		r.Status, b = http.StatusInternalServerError, []byte(`{"detail":"Internal server error"}`)
	}
	for k, v := range r.Header {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Status == http.StatusNoContent || r.Status == http.StatusNotModified {
		// these ones can't have a body
		w.WriteHeader(r.Status)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(r.Status)
	_, _ = w.Write(b)
}

// ServeHTTP implements http.Handler: the correlation id, the metrics and the access
// log around the routes.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mux.ServeHTTP(w, req)
}

type state struct {
	route      string
	authFailed bool
}

type stateKey struct{}

func stateOf(req *http.Request) *state {
	if s, ok := req.Context().Value(stateKey{}).(*state); ok {
		return s
	}
	return &state{}
}

func setRoute(req *http.Request, route string) { stateOf(req).route = route }

// RouteOf is the template of the route which served the request, "" for none.
func RouteOf(req *http.Request) string { return stateOf(req).route }

// MarkAuthFailed remembers that the credential of the request was refused.
func MarkAuthFailed(req *http.Request) { stateOf(req).authFailed = true }

// AuthFailed tells whether the credential of the request was refused.
func AuthFailed(req *http.Request) bool { return stateOf(req).authFailed }

// Recorder keeps the status and the size of an answer.
type Recorder struct {
	http.ResponseWriter
	Status int
	Size   int64
}

// WriteHeader implements http.ResponseWriter.
func (r *Recorder) WriteHeader(code int) {
	if r.Status == 0 {
		r.Status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *Recorder) Write(b []byte) (int, error) {
	if r.Status == 0 {
		r.Status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.Size += int64(n)
	return n, err
}

// Unwrap gives access to the flushing and the hijacking of the connection.
func (r *Recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Observe is the outermost middleware: metrics, correlation id and access log.
func Observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		start := time.Now()
		id := req.Header.Get(cid.Header)
		if _, err := uuid.Parse(id); err != nil {
			id = uuid.NewString()
		}
		// the path is matched once decoded: an encoded "/" or "@" is its character
		req.URL.RawPath = ""
		ctx := cid.With(req.Context(), id)
		req = req.WithContext(contextWithState(ctx))
		w.Header().Set(cid.Header, id)
		rec := &Recorder{ResponseWriter: w}
		next.ServeHTTP(rec, req)
		status := rec.Status
		if status == 0 {
			status = http.StatusOK
		}
		route := RouteOf(req)
		if route == "" {
			route = "none"
			// the pages without a template have fixed addresses, a redirection has the one of the client:
			// it would be a series each, and a panic when it is not UTF-8
			if status < 300 {
				route = req.URL.Path
			}
		}
		obs.ObserveHTTP(route, req.Method, status, req.ContentLength, rec.Size, time.Since(start))
		logger.Access(req.RemoteAddr, req.Method, req.URL.RequestURI(), req.Proto, status, http.StatusText(status))
	})
}

// ClientIP is the address of the caller: X-Real-IP, else the first hop of
// X-Forwarded-For, else the peer. "None" when there's no valid one.
func ClientIP(req *http.Request) string {
	forwarded, _, _ := strings.Cut(req.Header.Get("X-Forwarded-For"), ",")
	for _, candidate := range []string{req.Header.Get("X-Real-IP"), forwarded, req.RemoteAddr} {
		if ip := NormalizeIP(candidate); ip != "" {
			return ip
		}
	}
	return "None"
}

// NormalizeIP is the canonical form of an IP (an IPv4-mapped IPv6 becomes IPv4),
// "" if it isn't one.
func NormalizeIP(value string) string {
	s := strings.TrimSpace(value)
	if strings.HasPrefix(s, "[") {
		if i := strings.IndexByte(s, ']'); i > 0 {
			s = s[1:i]
		}
	}
	ip := net.ParseIP(s)
	if ip == nil && strings.Count(s, ":") == 1 {
		ip = net.ParseIP(s[:strings.IndexByte(s, ':')])
	}
	if ip == nil {
		return ""
	}
	return ip.String()
}
