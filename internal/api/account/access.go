package account

import (
	"context"
	"net/http"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// the tables of the objects which can be shared, with the column of their owner
var shareable = map[string][2]string{
	"project": {"project", "userid"}, "instance": {"instance", "user_id"}, "bucket": {"bucket", "user_id"}, "registry": {"registry", "user_id"},
}

func getAccess(c *web.Ctx) web.Response {
	access, err := dump[models.Access](c.Context(), "WHERE owner_id = $1", c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "access", V: access}})
}

func accessTo(ctx context.Context, userID int64, kind, id string) (*models.Access, error) {
	return db.First[models.Access](ctx, "WHERE user_id = $1 AND object_id = $2 AND object_type = $3", userID, id, kind)
}

// canShare: an object is shared by its owner, by who already has an access to it, or
// by an administrator.
func canShare(ctx context.Context, u *models.User, kind, id string) (bool, error) {
	if py.IsTrue(u.IsAdmin) && kind != "project" {
		return true, nil
	}
	t := shareable[kind]
	owned, err := db.Scalar[bool](ctx, "SELECT EXISTS(SELECT 1 FROM "+t[0]+" WHERE id = $1 AND ("+t[1]+" = $2 OR $3))", id, u.ID, py.IsTrue(u.IsAdmin))
	if err != nil || owned {
		return owned, err
	}
	access, err := accessTo(ctx, u.ID, kind, id)
	return access != nil, err
}

func createAccess(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	kind, id := py.AsStr(p["object_type"]), py.AsStr(p["object_id"])
	if _, ok := shareable[kind]; !ok {
		return c.KO(http.StatusBadRequest, "invalid object type", "")
	}
	user, err := web.UserByEmail(ctx, p["email"])
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return userNotFound(c, http.StatusConflict)
	}
	existing, err := accessTo(ctx, user.ID, kind, id)
	if err != nil {
		return web.Fail(err)
	}
	if existing != nil {
		return c.KO(http.StatusBadRequest, "access already exists", "user_not_found")
	}
	allowed, err := canShare(ctx, c.User, kind, id)
	if err != nil {
		return web.Fail(err)
	}
	if !allowed {
		return c.KO(http.StatusNotFound, kind+" not found", kind+"_not_found")
	}
	object, ok := py.Int(id)
	if !ok {
		return c.KO(http.StatusNotFound, kind+" not found", kind+"_not_found")
	}
	if kind == "project" {
		if err := gitlab.AttachDefaultProject(ctx, object, py.Val(user.Email)); err != nil {
			return c.Err(err)
		}
	}
	access := &models.Access{
		UserID: &user.ID, OwnerID: &c.User.ID, ObjectID: &object, ObjectType: &kind, AccessStr: py.Ptr("rw"), CreatedAt: py.Ptr(py.NowISO()),
	}
	if err := db.Insert(ctx, access); err != nil {
		return web.Fail(err)
	}
	body, err := db.Alchemy(ctx, access)
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(http.StatusCreated, py.Obj{{K: "status", V: "ok"}, {K: "access", V: body}})
}

// deleteAccess is for who gave the access, who has it, and the administrators.
func deleteAccess(c *web.Ctx) web.Response {
	ctx := c.Context()
	access, err := db.First[models.Access](ctx, "WHERE id = $1", c.Str("access_id"))
	if err != nil {
		return web.Fail(err)
	}
	if access == nil || (py.IsFalse(c.User.IsAdmin) && py.Val(access.OwnerID) != c.User.ID && py.Val(access.UserID) != c.User.ID) {
		return c.KO(http.StatusNotFound, "access not found", "")
	}
	if py.Val(access.ObjectType) == "project" && access.UserID != nil {
		user, err := web.UserByID(ctx, *access.UserID)
		if err != nil {
			return web.Fail(err)
		}
		if user != nil {
			if err := gitlab.DetachProject(ctx, py.Deref(access.ObjectID), py.Val(user.Email)); err != nil {
				return c.Err(err)
			}
		}
	}
	if _, err := db.Delete[models.Access](ctx, "WHERE id = $1", access.ID); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "successfully delete access", "")
}
