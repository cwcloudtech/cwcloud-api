package account

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// withUser runs next with the user of the path.
func withUser(c *web.Ctx, next func(u *models.User) web.Response) web.Response {
	id := c.Str("user_id")
	if py.IsNotNumeric(id) {
		return c.KO(http.StatusBadRequest, "Invalid user id", "invalid_numeric_id")
	}
	u, err := web.UserByID(c.Context(), id)
	if err != nil {
		return web.Fail(err)
	}
	if u == nil {
		return missing(c, "user not found", "user_not_found")
	}
	return next(u)
}

func getAllUsers(c *web.Ctx) web.Response {
	users, err := db.List[models.User](c.Context(), "ORDER BY id")
	if err != nil {
		return web.Fail(err)
	}
	out := make([]any, len(users))
	for i, u := range users {
		d := models.Columns(u)
		delete(d, "password")
		out[i] = d
	}
	page, perPage := c.Str("page"), c.Str("no_per_page")
	if page == "" || perPage == "" {
		return web.OK(py.Obj{{K: "result", V: out}})
	}
	p, ok1 := py.Int(page)
	n, ok2 := py.Int(perPage)
	if !ok1 || !ok2 {
		return c.KO(http.StatusBadRequest, "invalid pagination", "invalid_numeric_id")
	}
	return web.OK(py.Obj{{K: "result", V: paginate(out, "/user", p, n)}})
}

// paginate is a page of the list, the first one being 1.
func paginate(data []any, url string, page, perPage int64) py.Obj {
	count := int64(len(data))
	link := func(page int64) string { return fmt.Sprintf("%s?page=%d&no_per_page=%d", url, page, perPage) }
	start, end, previous, next := (page-1)*perPage, page*perPage, "", ""
	if page != 1 {
		previous = link(page - 1)
	}
	// the clients know this test: it isn't the one of the last page
	if start+end <= count {
		next = link(page + 1)
	}
	// a negative bound counts from the end
	bound := func(n int64) int64 {
		if n < 0 {
			n += count
		}
		return min(max(n, 0), count)
	}
	from, to := bound(start), bound(end)
	return py.Obj{
		{K: "page", V: page}, {K: "no_per_page", V: perPage}, {K: "count", V: count}, {K: "previous", V: previous}, {K: "next", V: next},
		{K: "data", V: data[from:max(from, to)]},
	}
}

func addUser(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	admin, _ := p["is_admin"].(bool)
	// without any feature it's a JSON null, not the default value of the column
	u := &models.User{IsAdmin: &admin, EnabledFeatures: models.JSON{V: json.RawMessage("null")}}
	if f := py.AsDict(p["enabled_features"]); f != nil {
		u.EnabledFeatures.V = f
	}
	if refused := register(c, u, "the email is not valid"); refused != nil {
		return *refused
	}
	logger.Infof(ctx, "[api_admin_user_register] User %s has joined comwork cloud", *u.Email)
	if err := sendConfirmation(ctx, u); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusCreated, "user successfully created", "user_created", py.KV{K: "id", V: u.ID})
}

func getUserById(c *web.Ctx) web.Response {
	id := c.Str("user_id")
	if py.IsNotNumeric(id) {
		return c.KO(http.StatusBadRequest, "Invalid user id", "invalid_numeric_id")
	}
	u, err := web.UserByID(c.Context(), id)
	if err != nil {
		return web.Fail(err)
	}
	// an unknown user is a null
	body, err := db.Alchemy(c.Context(), u)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "result", V: body}})
}

func updateUserById(c *web.Ctx) web.Response {
	ctx, id, p := c.Context(), c.Str("user_id"), c.Payload()
	if !util.IsEmail(p["email"]) {
		return c.KO(http.StatusBadRequest, "the email is not valid", "invalid_email")
	}
	existing, err := web.UserByEmail(ctx, p["email"])
	if err != nil {
		return web.Fail(err)
	}
	if existing != nil && py.Str(existing.ID) != id {
		return c.KO(http.StatusConflict, "email already exists", "email_exist")
	}
	features := py.AsDict(p["enabled_features"])
	if features == nil {
		return c.KO(http.StatusBadRequest, "the enabled features are mandatory", "invalid_feature_flag")
	}
	features["billable"], features["without_vat"], features["auto_pay"] = true, false, false
	set := profile(p)
	set["is_admin"], set["enabled_features"] = p["is_admin"], models.JSON{V: features}
	if _, err := db.Update[models.User](ctx, set, "WHERE id = $1", id); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "user successfully updated", "user_updated")
}

// deleteUserById gives the functions and the devices of the user to an administrator.
func deleteUserById(c *web.Ctx) web.Response {
	if py.IsNotNumeric(c.Str("user_id")) {
		return web.JSON(http.StatusBadRequest, py.Obj{{K: "status", V: "ko"}, {K: "error", V: "Invalid user id"}, {K: "i18n_code", V: "invalid_numeric_id"}})
	}
	return withUser(c, func(u *models.User) web.Response {
		err := db.InTx(c.Context(), func(ctx context.Context) error {
			if _, err := db.Delete[models.ApiKeys](ctx, "WHERE user_id = $1", u.ID); err != nil {
				return err
			}
			admin, err := db.First[models.User](ctx, "WHERE is_admin ORDER BY id")
			if err != nil {
				return err
			}
			if admin != nil {
				for _, sql := range []string{
					"UPDATE faas_function SET owner_id = $2 WHERE owner_id = $1",
					"UPDATE faas_trigger SET owner_id = $2 WHERE owner_id = $1",
					"UPDATE faas_invocation SET invoker_id = $2 WHERE invoker_id = $1",
				} {
					if _, err := db.Exec(ctx, sql, u.ID, admin.ID); err != nil {
						return err
					}
				}
				if _, err := db.Exec(ctx, "UPDATE device SET username = $2 WHERE username = $1", u.Email, admin.Email); err != nil {
					return err
				}
			}
			_, err = db.Delete[models.User](ctx, "WHERE id = $1", u.ID)
			return err
		})
		if err != nil {
			return web.Fail(err)
		}
		return done(http.StatusOK, "user successfully deleted", "user_deleted")
	})
}

func updateUserConfirmationById(c *web.Ctx) web.Response {
	return withUser(c, func(u *models.User) web.Response {
		if _, err := db.Update[models.User](c.Context(), py.Dict{"confirmed": !py.Val(u.Confirmed)}, "WHERE id = $1", u.ID); err != nil {
			return web.Fail(err)
		}
		return done(http.StatusOK, "user successfully confirmed", "user_confirmed")
	})
}

func updateUserRoleById(c *web.Ctx) web.Response {
	return withUser(c, func(u *models.User) web.Response {
		if _, err := db.Update[models.User](c.Context(), py.Dict{"is_admin": c.Payload()["is_admin"]}, "WHERE id = $1", u.ID); err != nil {
			return web.Fail(err)
		}
		return done(http.StatusOK, "user successfully updated", "user_updated")
	})
}

func deleteUser2faById(c *web.Ctx) web.Response {
	return withUser(c, func(u *models.User) web.Response {
		n, err := db.Delete[models.Mfa](c.Context(), "WHERE user_id = $1", u.ID)
		if err != nil {
			return web.Fail(err)
		}
		if n == 0 {
			return missing(c, "user has no 2fa methods", "user_no_2fa_methods")
		}
		return done(http.StatusOK, "2fa successfully deleted", "2fa_deleted")
	})
}
