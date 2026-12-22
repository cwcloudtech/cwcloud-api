package account

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/jwt"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/tracker"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

const (
	purposeConfirmation = "account_confirmation"
	purposeReset        = "password_reset"
)

var (
	// a new confirmation link can be asked for once it's expired
	confirmationTTL = time.Duration(py.EnvInt("CONFIRMATION_TOKEN_TTL_HOURS", 48)) * time.Hour
	resetTTL        = time.Duration(py.EnvInt("PASSWORD_RESET_TOKEN_TTL_MINUTES", 15)) * time.Minute
)

// linkToken is the token of a link sent by email, for a single purpose.
func linkToken(u *models.User, purpose string, ttl time.Duration, extra py.Dict) (string, error) {
	now := time.Now()
	claims := py.Dict{
		"exp": float64(now.Add(ttl).UnixMicro()) / 1e6, "id": u.ID, "email": py.Deref(u.Email), "purpose": purpose, "time": now.Format(clock),
	}
	for k, v := range extra {
		claims[k] = v
	}
	return jwt.Encode(claims)
}

// sendConfirmation mails the link which activates the account.
func sendConfirmation(ctx context.Context, u *models.User) error {
	token, err := linkToken(u, purposeConfirmation, confirmationTTL, nil)
	if err != nil {
		return err
	}
	mail.Confirmation(ctx, py.Val(u.Email), config.Domain+"/confirmation/"+token, "Confirm your account")
	return nil
}

func getUser(c *web.Ctx) web.Response { return web.Entity(c.User) }

func updateUser(c *web.Ctx) web.Response {
	p := c.Payload()
	if !util.IsEmail(p["email"]) {
		return c.KO(http.StatusBadRequest, "email is not valid", "not_valid_email")
	}
	other, err := web.UserByEmail(c.Context(), p["email"])
	if err != nil {
		return web.Fail(err)
	}
	if other != nil && other.ID != c.User.ID {
		return c.KO(http.StatusConflict, "email already exists", "email_exist")
	}
	if _, err := db.Update[models.User](c.Context(), profile(p), "WHERE id = $1", c.User.ID); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "user successfully updated", "user_updated")
}

// profile is the columns an user fills in.
func profile(p py.Dict) py.Dict {
	d := py.Dict{}
	for _, k := range []string{"email", "company_name", "registration_number", "address", "contact_info"} {
		d[k] = p[k]
	}
	return d
}

// register saves a new account, not confirmed yet, with its GitLab user. The answer is not nil when it's refused.
func register(c *web.Ctx, u *models.User, invalidEmail string) *web.Response {
	ctx, p := c.Context(), c.Payload()
	refuse := func(r web.Response) *web.Response { return &r }
	email, password := py.AsStr(p["email"]), py.AsStr(p["password"])
	if !util.IsEmail(email) {
		return refuse(c.KO(http.StatusBadRequest, invalidEmail, "not_valid_email"))
	}
	if code := util.CheckPassword(password); code != "" {
		return refuse(c.KO(http.StatusBadRequest, "the password is invalid", code))
	}
	existing, err := web.UserByEmail(ctx, email)
	if err != nil {
		return refuse(web.Fail(err))
	}
	if existing != nil {
		return refuse(c.KO(http.StatusConflict, "email already exists", "email_exist"))
	}
	hash, err := hashPassword(password)
	if err != nil {
		return refuse(web.Fail(err))
	}
	u.Email, u.Password = &email, &hash
	u.RegistrationNumber, u.Address = text(p, "registration_number"), text(p, "address")
	u.CompanyName, u.ContactInfo = text(p, "company_name"), text(p, "contact_info")
	u.Confirmed, u.CreatedAt = py.Ptr(false), py.Ptr(py.NowISO())
	if u.IsAdmin == nil {
		u.IsAdmin = py.Ptr(false)
	}
	if err := db.Insert(ctx, u); err != nil {
		return refuse(web.Fail(err))
	}
	if err := gitlab.CreateUser(ctx, email); err != nil {
		return refuse(c.Err(err))
	}
	return nil
}

func createUser(c *web.Ctx) web.Response {
	ctx := c.Context()
	tracker.Log(c.Context(), c.R, "create_user", py.AsStr(c.Payload()["email"]))
	u := &models.User{}
	if refused := register(c, u, "email is not valid"); refused != nil {
		return *refused
	}
	logger.Infof(ctx, "[api_user_signup] User %s has joined comwork cloud", *u.Email)
	logger.Infof(ctx, "[api_user_signup] Sending confirmation email to %s", *u.Email)
	if err := sendConfirmation(ctx, u); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusCreated, "user successfully created", "user_created", py.KV{K: "id", V: u.ID})
}

const notDeleted = "WHERE user_id = $1 AND status != 'deleted'"

func getUserStatistics(c *web.Ctx) web.Response {
	rows, err := db.Rows(c.Context(), `SELECT (SELECT count(*) FROM project WHERE userid = $1) AS projects,
		(SELECT count(*) FROM instance `+notDeleted+`) AS instances,
		(SELECT count(*) FROM bucket `+notDeleted+`) AS buckets,
		(SELECT count(*) FROM registry `+notDeleted+`) AS registries`, c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(rows[0])
}

// dump is the matching entities as objects.
func dump[T db.Entity](ctx context.Context, suffix string, args ...any) ([]any, error) {
	l, err := db.List[T](ctx, suffix, args...)
	if err != nil {
		return nil, err
	}
	return db.AlchemyList(ctx, l)
}

func getUserResources(c *web.Ctx) web.Response {
	ctx, id := c.Context(), c.User.ID
	projects, err1 := dump[models.Project](ctx, "WHERE userid = $1", id)
	instances, err2 := dump[models.Instance](ctx, notDeleted, id)
	buckets, err3 := dump[models.Bucket](ctx, notDeleted, id)
	registries, err4 := dump[models.Registry](ctx, notDeleted, id)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "projects", V: projects}, {K: "instances", V: instances}, {K: "buckets", V: buckets}, {K: "registries", V: registries}})
}

func updatePassword(c *web.Ctx) web.Response {
	p := c.Payload()
	password := py.AsStr(p["new_password"])
	if code := util.CheckPassword(password); code != "" {
		return c.KO(http.StatusBadRequest, "the password is invalid", code)
	}
	ok, err := verifyPassword(py.AsStr(p["old_password"]), c.User.Password)
	if err != nil {
		return web.Fail(err)
	}
	if !ok {
		return c.KO(http.StatusConflict, "wrong password", "wrong_password")
	}
	if err := setPassword(c.Context(), c.User.ID, password, nil); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "user successfully updated", "user_updated")
}

func setPassword(ctx context.Context, userID int64, password string, set py.Dict) error {
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	columns := py.Dict{"password": hash}
	for k, v := range set {
		columns[k] = v
	}
	_, err = db.Update[models.User](ctx, columns, "WHERE id = $1", userID)
	return err
}

// passwordVersion changes with the password, so that a reset link only works once.
func passwordVersion(u *models.User) string {
	h := sha256.Sum256([]byte(py.Str(u.Password)))
	return hex.EncodeToString(h[:])[:16]
}

// isResetToken only accepts the token of the link mailed to this user: never a
// session, a confirmation or a device one, which are signed with the same key.
func isResetToken(token string, u *models.User) bool {
	if py.IsEmpty(token) || u == nil {
		return false
	}
	d, err := jwt.Decode(token)
	return err == nil && d["purpose"] == purposeReset && d["id"] == u.ID && d["email"] == py.Deref(u.Email) && d["version"] == passwordVersion(u)
}

func forgetPassword(c *web.Ctx) web.Response {
	ctx, email := c.Context(), py.AsStr(c.Payload()["email"])
	if !util.IsEmail(email) {
		return c.KO(http.StatusBadRequest, "invalid email", "not_valid_email")
	}
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return web.JSON(http.StatusConflict, py.Obj{{K: "status", V: "ko"}, {K: "error", V: "user not found"}, {K: "i18n_code", V: "user_not_found"}})
	}
	token, err := linkToken(user, purposeReset, resetTTL, py.Dict{"version": passwordVersion(user)})
	if err != nil {
		return web.Fail(err)
	}
	mail.ForgetPassword(ctx, email, config.Domain+"/reset-password/"+token, "Forgotten password")
	logger.Infof(ctx, "[api_reset_password] User %s requested a reset password email", email)
	return done(http.StatusOK, "successfully sent reset password email", "reset_password_success")
}

func userResetPassword(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	email, password := py.AsStr(p["email"]), py.AsStr(p["password"])
	if !util.IsEmail(email) {
		return c.KO(http.StatusBadRequest, "invalid email", "not_valid_email")
	}
	if code := util.CheckPassword(password); code != "" {
		return c.KO(http.StatusBadRequest, "the password is invalid", code)
	}
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return web.Fail(err)
	}
	// the same answer for an unknown user: it doesn't tell which emails have an account
	if !isResetToken(py.AsStr(p["token"]), user) {
		return c.KO(http.StatusBadRequest, "the reset link is invalid or has expired", "reset_link_invalid")
	}
	if err := setPassword(ctx, user.ID, password, py.Dict{"confirmed": true}); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "user successfully updated", "user_updated")
}

func technicalError(c *web.Ctx, where string, err error) web.Response {
	logger.Errorf(c.Context(), "[user][%s] unexpected error: %v", where, err)
	return c.KO(http.StatusInternalServerError, "technical error", "technical_error")
}

func verifyToken(c *web.Ctx) web.Response {
	ctx, token := c.Context(), c.Str("token")
	if py.IsEmpty(token) {
		return c.KO(http.StatusBadRequest, "a confirmation token is mandatory", "confirm_token_mandatory")
	}
	claims, err := jwt.Decode(token)
	if errors.Is(err, jwt.ErrExpired) {
		logger.Warnf(ctx, "[user][verify_user_token] expired signature: %v", err)
		return c.KO(http.StatusBadRequest, "user verification failed", "user_verification_failed")
	}
	if err != nil {
		logger.Warnf(ctx, "[user][verify_user_token] invalid jwt token: %v", err)
		return c.KO(http.StatusBadRequest, "invalid jwt token", "invalid_jwt_token")
	}
	email, ok := claims["email"].(string)
	if !ok {
		return technicalError(c, "verify_user_token", errors.New("no email in the token"))
	}
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return technicalError(c, "verify_user_token", err)
	}
	if user == nil {
		return userNotFound(c, http.StatusNotFound)
	}
	return done(http.StatusOK, "user verified", "user_verified", py.KV{K: "email", V: email})
}

func confirmAccount(c *web.Ctx) web.Response {
	ctx, token := c.Context(), c.Str("token")
	if py.IsEmpty(token) {
		return c.KO(http.StatusBadRequest, "a confirmation token is mandatory", "confirm_token_mandatory")
	}
	claims, err := jwt.Decode(token)
	if errors.Is(err, jwt.ErrExpired) {
		return c.KO(http.StatusBadRequest, "the confirmation link has expired", "confirmation_link_expired")
	}
	email := py.AsStr(claims["email"])
	if err == nil {
		// the links of the devices have no purpose
		if purpose, ok := claims["purpose"]; (ok && purpose != purposeConfirmation) || py.IsEmpty(email) {
			err = errors.New("not a confirmation token")
		}
	}
	if err != nil {
		logger.Warnf(ctx, "[user][confirm_user_account] invalid jwt token :%v", err)
		return c.KO(http.StatusBadRequest, "invalid jwt token", "invalid_jwt_token")
	}
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return technicalError(c, "confirm_user_account", err)
	}
	if user == nil {
		return userNotFound(c, http.StatusNotFound)
	}
	if py.Val(user.Confirmed) {
		return c.KO(http.StatusConflict, "user already confirmed", "user_already_confirmed")
	}
	err = db.InTx(ctx, func(ctx context.Context) error {
		if _, err := db.Update[models.User](ctx, py.Dict{"confirmed": true}, "WHERE id = $1", user.ID); err != nil {
			return err
		}
		device, err := db.First[models.Device](ctx, "WHERE username = $1 AND NOT active", email)
		if err != nil || device == nil {
			return err
		}
		_, err = db.Update[models.Device](ctx, py.Dict{"active": true}, "WHERE id = $1", device.ID)
		return err
	})
	if err != nil {
		return technicalError(c, "confirm_user_account", err)
	}
	return done(http.StatusOK, "user successfully confirmed", "user_confirmed", py.KV{K: "email", V: email})
}

// confirmEmail sends the confirmation link again.
func confirmEmail(c *web.Ctx) web.Response {
	ctx, email := c.Context(), py.AsStr(c.Payload()["email"])
	if !util.IsEmail(email) {
		return c.KO(http.StatusBadRequest, "email is not valid", "not_valid_email")
	}
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return userNotFound(c, http.StatusNotFound)
	}
	if py.Val(user.Confirmed) {
		return c.KO(http.StatusConflict, "user already confirmed", "user_already_confirmed")
	}
	logger.Infof(ctx, "[api_confirm_account] User %s requested a confirm account email", email)
	if err := sendConfirmation(ctx, user); err != nil {
		return web.Fail(err)
	}
	return done(http.StatusOK, "successfully send email confirmation", "success_confirmation_email")
}
