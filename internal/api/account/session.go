package account

import (
	"context"
	"net/http"
	"time"

	"cwcloud-api/internal/adapters/cache"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/jwt"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/tracker"
	"cwcloud-api/internal/web"
)

var (
	// the lifetime of a session, in hours
	sessionTTL = time.Duration(py.EnvInt("TOKEN_EXPIRATION_TIME", 7200)) * time.Hour
)

const clock = "01/02/2006, 15:04:05"

// openSession replaces the session of the user: its token is the value of its email in
// the cache. verified is false until the second factor is checked.
func openSession(ctx context.Context, u *models.User, verified bool) (string, error) {
	v := "false"
	if verified {
		v = "true"
	}
	token, err := jwt.Encode(py.Dict{
		"id": u.ID, "email": py.Deref(u.Email), "confirmed": py.Deref(u.Confirmed), "is_admin": py.Deref(u.IsAdmin),
		"emailapi": web.FlagEnabled(u, "emailapi"), "cwaiapi": web.FlagEnabled(u, "cwaiapi"), "verified": v, "time": time.Now().Format(clock),
	})
	if err != nil {
		return "", err
	}
	return token, cache.Default().Put(ctx, py.Val(u.Email), token, sessionTTL)
}

// login answers the token of a new session and the second factors to check.
func login(c *web.Ctx, u *models.User) web.Response {
	methods, err := mfaMethods(c.Context(), u.ID)
	if err != nil {
		return web.Fail(err)
	}
	token, err := openSession(c.Context(), u, len(methods) == 0)
	if err != nil {
		return web.Fail(err)
	}
	logger.Infof(c.Context(), "User %s successfully authenticated", py.Str(u.Email))
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "token", V: token}, {K: "confirmed", V: u.Confirmed}, {K: "methods", V: methods}})
}

// loginUser is the login with a password.
func loginUser(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	email, password := py.AsStr(p["email"]), py.AsStr(p["password"])
	tracker.Log(c.Context(), c.R, "login_user", email)
	if email == "" || password == "" {
		return c.KO(http.StatusUnauthorized, "Missing informations for login", "missing_info_for_login")
	}
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		logger.Warnf(ctx, "User %s try to authenticate but it not exists", email)
		return c.KO(http.StatusUnauthorized, "Authentification failed", "auth_failed")
	}
	if py.IsFalse(user.Confirmed) {
		logger.Warnf(ctx, "[login_user] user %s is trying to connect but he's not confirmed yet", email)
		return c.KO(http.StatusForbidden, "your account has not been confirmed yet", "account_not_confirmed")
	}
	if web.FlagEnabled(user, "block") {
		logger.Warnf(ctx, "[login_user] user %s is trying to connect but he's blocked", email)
		return c.KO(http.StatusForbidden, "your account has been blocked", "blocked_account")
	}
	ok, err := verifyPassword(password, user.Password)
	if err != nil {
		return web.Fail(err)
	}
	if !ok {
		logger.Warnf(ctx, "User %s fails to authenticate", email)
		return c.KO(http.StatusUnauthorized, "Authentification failed", "auth_failed")
	}
	return login(c, user)
}

// mfaMethods is the second factors of an user. The secret of the authenticator
// application is hidden: who only has the password would get the codes from it.
func mfaMethods(ctx context.Context, userID any) ([]any, error) {
	l, err := db.List[models.Mfa](ctx, "WHERE user_id = $1", userID)
	if err != nil {
		return nil, err
	}
	for _, m := range l {
		m.OTPCode = nil
	}
	return db.AlchemyList(ctx, l)
}
