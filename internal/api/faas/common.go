package faas

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// refused is the error of these routes: the text is under "message" and the http
// status is repeated in the body.
func refused(c *web.Ctx, status int, message, i18n string) *web.Response {
	r := refusedNoCID(status, message, i18n)
	r.Body = append(r.Body.(py.Obj), py.KV{K: "cid", V: c.CID()})
	return r
}

// refusedNoCID is the same without the correlation id, which a part of the routes
// doesn't give.
func refusedNoCID(status int, message, i18n string) *web.Response {
	r := web.JSON(status, py.Obj{{K: "status", V: "ko"}, {K: "code", V: status}, {K: "message", V: message}, {K: "i18n_code", V: i18n}})
	return &r
}

func done(status int, fields ...py.KV) web.Response {
	return web.JSON(status, append(py.Obj{{K: "status", V: "ok"}, {K: "code", V: status}}, fields...))
}

func page[T any](c *web.Ctx, results T) web.Response {
	return done(http.StatusOK, py.KV{K: "start_index", V: c.Int("start_index")}, py.KV{K: "max_results", V: c.Int("max_results")}, py.KV{K: "results", V: results})
}

const latestFirst = " ORDER BY updated_at DESC, created_at DESC OFFSET $1 LIMIT $2"

// byID is the row of that id, nil when there's none or when it isn't a uuid.
func byID[T db.Entity](ctx context.Context, id any) (*T, error) {
	u, err := uuid.Parse(py.AsStr(id))
	if err != nil {
		return nil, nil
	}
	return db.First[T](ctx, "WHERE id = $1", u.String())
}

func columns[T any](rows []*T) []any {
	l := make([]any, 0, len(rows))
	for _, r := range rows {
		l = append(l, models.Columns(r))
	}
	return l
}

// emails are those of the users, by id.
func emails(ctx context.Context, ids []int64) (map[int64]any, error) {
	rows, err := db.Rows(ctx, `SELECT id, email FROM "user" WHERE id = ANY($1)`, ids)
	m := map[int64]any{}
	for _, r := range rows {
		id, _ := py.Int(r["id"])
		m[id] = r["email"]
	}
	return m, err
}

// ownerFrom is the user the resource is given to by an update: only an administrator
// can change it, by name or by id.
func ownerFrom(c *web.Ctx, p py.Dict, nameKey, idKey string, old *int64) (*int64, *web.Response) {
	if py.IsFalse(c.User.IsAdmin) {
		return old, nil
	}
	if name := p[nameKey]; py.IsNotEmpty(name) {
		if !util.IsEmail(name) {
			r := ownerKO(c, http.StatusBadRequest, "Owner email is not valid: "+py.Str(name), "not_valid_email")
			return nil, &r
		}
		u, err := web.UserByEmail(c.Context(), name)
		if err != nil {
			r := web.Fail(err)
			return nil, &r
		}
		if u == nil {
			r := ownerKO(c, http.StatusNotFound, "User "+py.Str(name)+" not found", "user_not_found")
			return nil, &r
		}
		return &u.ID, nil
	}
	if id, ok := p[idKey].(int64); ok && py.IsNotEmpty(id) {
		return &id, nil
	}
	return old, nil
}

func ownerKO(c *web.Ctx, status int, message, i18n string) web.Response {
	r := c.KO(status, message, i18n)
	r.Body = append(r.Body.(py.Obj), py.KV{K: "code", V: status})
	return r
}

// ownerOf is the user who will own a new resource.
func ownerOf(c *web.Ctx, p py.Dict) int64 {
	if id, ok := p["owner_id"].(int64); ok && py.IsTrue(c.User.IsAdmin) && py.IsNotEmpty(id) {
		return id
	}
	return c.User.ID
}

func isOwner(u *models.User, owner int64) bool {
	return u != nil && (py.IsTrue(u.IsAdmin) || u.ID == owner)
}

var errInvocation = errors.New("the invocation has no result")
