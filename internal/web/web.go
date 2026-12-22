// Package web is the HTTP layer: the context of a request, the answers, the guards
// and the routes, whose parameters and payloads are checked against the OpenAPI
// document (internal/openapi).
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/py"
)

// UserAuth is the credential sent by the caller, whatever its validity.
type UserAuth struct {
	IsAuthenticated bool    `json:"is_authenticated"`
	HeaderKey       *string `json:"header_key"`
	HeaderValue     *string `json:"header_value"`
}

// Ctx is a request being handled.
type Ctx struct {
	W http.ResponseWriter
	R *http.Request
	// User is the caller, set by the guards. nil for an anonymous one.
	User *models.User
	// Params are the checked path and query parameters: every declared one is
	// there, with its default value or nil.
	Params py.Dict
	// Body is the checked payload: every declared field is there, with its default
	// value or nil, and the unknown ones are gone.
	Body any
	// Raw is the body as it was received.
	Raw []byte

	ctx   context.Context
	files map[string]*multipart.FileHeader
	op    *operation
}

// Context is the context of the request (correlation id, span, cancellation).
func (c *Ctx) Context() context.Context { return c.ctx }

// CID is the correlation id.
func (c *Ctx) CID() string { return cid.Get(c.ctx) }

// Param is a path or query parameter: nil, bool, int64, float64, string or []any.
func (c *Ctx) Param(name string) any { return c.Params[name] }

// Str is a string parameter, "" when it's missing.
func (c *Ctx) Str(name string) string { return py.AsStr(c.Params[name]) }

// Int is an integer parameter, 0 when it's missing.
func (c *Ctx) Int(name string) int64 { n, _ := c.Params[name].(int64); return n }

// Bool is a boolean parameter, false when it's missing.
func (c *Ctx) Bool(name string) bool { b, _ := c.Params[name].(bool); return b }

// OptStr is an optional string parameter.
func (c *Ctx) OptStr(name string) *string {
	if s, ok := c.Params[name].(string); ok {
		return &s
	}
	return nil
}

// OptInt is an optional integer parameter.
func (c *Ctx) OptInt(name string) *int64 {
	if n, ok := c.Params[name].(int64); ok {
		return &n
	}
	return nil
}

// Payload is the body as an object, an empty one when there's no body.
func (c *Ctx) Payload() py.Dict {
	if d, ok := c.Body.(py.Dict); ok {
		return d
	}
	return py.Dict{}
}

// Bind decodes the checked body into a struct (json tags).
func (c *Ctx) Bind(dst any) error {
	b, err := py.JSON(c.Body)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// Upload is a file sent in a form.
type Upload struct {
	Filename    string
	ContentType string
	Content     []byte
}

// File reads an uploaded file, nil when it wasn't sent.
func (c *Ctx) File(name string) (*Upload, error) {
	h := c.files[name]
	if h == nil {
		return nil, nil
	}
	return readUpload(h)
}

// Files reads every file sent under that name.
func (c *Ctx) Files(name string) ([]*Upload, error) {
	out := []*Upload{}
	if c.R.MultipartForm == nil {
		return out, nil
	}
	for _, h := range c.R.MultipartForm.File[name] {
		u, err := readUpload(h)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

func readUpload(h *multipart.FileHeader) (*Upload, error) {
	f, err := h.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	return &Upload{Filename: h.Filename, ContentType: h.Header.Get("Content-Type"), Content: b}, err
}

// Auth is the credential of the caller.
func (c *Ctx) Auth() UserAuth {
	for _, h := range []string{"X-User-Token", "X-Auth-Token"} {
		if v := c.R.Header.Get(h); py.IsNotEmpty(v) {
			return UserAuth{IsAuthenticated: true, HeaderKey: &h, HeaderValue: &v}
		}
	}
	return UserAuth{}
}

// Response is the answer of a handler.
type Response struct {
	Status int
	// Body is encoded in JSON, unless Data or Stream is set.
	Body   any
	Header http.Header
	// Data is a raw body, with its ContentType.
	Data        []byte
	ContentType string
	// Stream writes the body itself.
	Stream func(w io.Writer) error

	// raised is an answer which is logged: a refused request or an error.
	raised bool
	detail string
}

// With adds a header.
func (r Response) With(name, value string) Response {
	h := r.Header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set(name, value)
	r.Header = h
	return r
}

// JSON answers any serializable value.
func JSON(status int, body any) Response { return Response{Status: status, Body: body} }

// OK is a 200.
func OK(body any) Response { return JSON(http.StatusOK, body) }

// Entity answers a database entity with all its columns.
func Entity(e any) Response { return OK(models.Columns(e)) }

// Bytes answers a raw content.
func Bytes(status int, contentType string, data []byte) Response {
	return Response{Status: status, Data: data, ContentType: contentType}
}

// KO is the usual error: {status: ko, error, i18n_code, cid}. Without i18n code, the
// key is left out.
func (c *Ctx) KO(status int, message, i18nCode string) Response {
	return JSON(status, KO(c.ctx, message, i18nCode))
}

// KO is the body of the usual error.
func KO(ctx context.Context, message, i18nCode string) py.Obj {
	o := py.Obj{{K: "status", V: "ko"}, {K: "error", V: message}}
	if i18nCode != "" {
		o = append(o, py.KV{K: "i18n_code", V: i18nCode})
	}
	return append(o, py.KV{K: "cid", V: cid.Get(ctx)})
}

// Raise is an answer with that very body, logged with its route: at the ERROR level
// (hence notified) for a 5xx, quietly at the WARN one otherwise. It stands for the
// former CwHTTPException.
func Raise(status int, body any) Response { return Response{Status: status, Body: body, raised: true} }

// Detail is {"detail": ...}, the former HTTPException.
func Detail(status int, detail any) Response {
	r := JSON(status, py.Dict{"detail": detail})
	if status >= 500 {
		r.raised = true
	}
	return r
}

// Fail is an unexpected error: the caller gets a generic 500 and the correlation id,
// the cause goes to the logs and the notifications.
func Fail(err error) Response {
	r := Detail(http.StatusInternalServerError, "Internal server error")
	r.detail = fmt.Sprintf("unexpected error: %v", err)
	return r
}

// Handler answers a request.
type Handler func(c *Ctx) Response

// Guard lets the request go on (nil) or answers it.
type Guard func(c *Ctx) *Response

// Route is an endpoint: its parameters and payload are described in the OpenAPI
// document under the same method and path.
type Route struct {
	Method string
	// Path starts after the API version: /user/{user_id}.
	Path string
	// Unversioned routes don't have the prefix of the API version.
	Unversioned bool
	// Shadowed is a documented route which can't be reached: another one, declared
	// before it, answers the same requests.
	Shadowed bool
	Guards   []Guard
	// Span and Counter observe the calls, with the CountMethod (Method by default)
	// and the Action.
	Span        string
	Counter     *obs.Counter
	CountMethod string
	Action      string
	Handler     Handler
}

// Err answers an error: the usual KO body for a business one (errs.Error), a logged
// and generic 500 for any other.
func (c *Ctx) Err(err error) Response {
	if e, ok := errs.As(err); ok {
		return c.KO(e.Status, e.Message, e.I18n)
	}
	return Fail(err)
}
