package web

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"cwcloud-api/internal/adapters/cache"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/jwt"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

type refusal struct {
	status        int
	message, code string
}

func (f *refusal) response(ctx context.Context) *Response {
	r := Raise(f.status, KO(ctx, f.message, f.code))
	return &r
}

var (
	errAuth    = &refusal{http.StatusUnauthorized, "authentification failed", "auth_failed"}
	errAuth2   = &refusal{http.StatusUnauthorized, "authentification failed 2", "auth_failed"}
	errExpired = &refusal{http.StatusUnauthorized, "api key has expired", "api_key_expired"}
)

// UserByEmail is the user of that very email, nil when there's none.
func UserByEmail(ctx context.Context, email any) (*models.User, error) {
	return db.First[models.User](ctx, "WHERE email = $1", email)
}

// UserByID is nil when there's no such user.
func UserByID(ctx context.Context, id any) (*models.User, error) {
	return db.First[models.User](ctx, "WHERE id = $1", id)
}

// Authenticate finds the caller from an user token (which must be the one of the
// current session) or else an API key.
func Authenticate(ctx context.Context, userToken, authToken string) (*models.User, *refusal, error) {
	var user *models.User
	switch {
	case py.IsNotEmpty(userToken):
		claims, err := jwt.Decode(userToken)
		if err != nil {
			return nil, errAuth, nil
		}
		email := py.AsStr(claims["email"])
		current, err := cache.Default().Get(ctx, email)
		if err != nil {
			return nil, nil, err
		}
		if current == "" {
			return nil, errAuth, nil
		}
		if current != userToken {
			return nil, errAuth2, nil
		}
		if user, err = UserByEmail(ctx, email); err != nil {
			return nil, nil, err
		}
	case py.IsNotEmpty(authToken):
		key, err := db.First[models.ApiKeys](ctx, "WHERE secret_key = $1", authToken)
		if err != nil {
			return nil, nil, err
		}
		if key == nil {
			return nil, errAuth, nil
		}
		expired, err := IsExpired(py.Val(key.ExpirationDate))
		if err != nil {
			return nil, nil, err
		}
		if expired {
			return nil, errExpired, nil
		}
		if user, err = UserByID(ctx, key.UserID); err != nil {
			return nil, nil, err
		}
	}
	if user == nil {
		return nil, errAuth, nil
	}
	return user, nil, nil
}

// IsExpired: a datetime expires at that very moment, a plain date at the end of
// that day, and an empty value never.
func IsExpired(date string) (bool, error) {
	if py.IsEmpty(date) {
		return false, nil
	}
	now := time.Now()
	if strings.Contains(date, "T") {
		for _, l := range []string{"2006-01-02T15:04:05.999999", "2006-01-02T15:04", time.RFC3339Nano} {
			if t, err := time.ParseInLocation(l, date, time.Local); err == nil {
				return !now.Before(t), nil
			}
		}
	}
	t, err := time.ParseInLocation("2006-01-02", date, time.Local)
	if err != nil {
		return false, err
	}
	return !now.Before(t.AddDate(0, 0, 1)), nil
}

func (c *Ctx) authenticate(userToken, authToken string) *Response {
	if c.User != nil {
		return nil
	}
	user, refused, err := Authenticate(c.ctx, userToken, authToken)
	if err != nil {
		r := Fail(err)
		return &r
	}
	if refused != nil {
		return refused.response(c.ctx)
	}
	c.User = user
	return nil
}

// CurrentUser requires a valid credential, even for an account which isn't
// confirmed or which is blocked.
func CurrentUser(c *Ctx) *Response {
	return c.authenticate(c.R.Header.Get("X-User-Token"), c.R.Header.Get("X-Auth-Token"))
}

// Active requires a confirmed user which isn't blocked.
func Active(c *Ctx) *Response {
	if r := CurrentUser(c); r != nil {
		return r
	}
	return CheckActive(c.ctx, c.User)
}

// CheckActive refuses the accounts not confirmed yet and the blocked ones.
func CheckActive(ctx context.Context, u *models.User) *Response {
	if py.IsFalse(u.Confirmed) {
		logger.Warnf(ctx, "[auth_guard] user %s is trying to connect but he's not confirmed yet", py.Str(u.Email))
		return (&refusal{http.StatusForbidden, "your account has not been confirmed yet", "account_not_confirmed"}).response(ctx)
	}
	if FlagEnabled(u, "block") {
		logger.Warnf(ctx, "[auth_guard] user %s is trying to connect but he's blocked", py.Str(u.Email))
		return (&refusal{http.StatusForbidden, "your account has been blocked", "blocked_account"}).response(ctx)
	}
	return nil
}

// Admin requires an active administrator.
func Admin(c *Ctx) *Response {
	if r := Active(c); r != nil {
		return r
	}
	if py.IsFalse(c.User.IsAdmin) {
		return (&refusal{http.StatusForbidden, "permission denied", "permission_denied"}).response(c.ctx)
	}
	return nil
}

// Optional identifies the caller when it can: User stays nil otherwise.
func Optional(c *Ctx) *Response {
	user, _, err := Authenticate(c.ctx, c.R.Header.Get("X-User-Token"), c.R.Header.Get("X-Auth-Token"))
	if err != nil {
		r := Fail(err)
		return &r
	}
	c.User = user
	return nil
}

// PreToken requires an user token (not an API key) of a confirmed account: the
// second step of the login.
func PreToken(c *Ctx) *Response {
	token := c.R.Header.Get("X-User-Token")
	if py.IsEmpty(token) {
		return errAuth.response(c.ctx)
	}
	user, refused, err := Authenticate(c.ctx, token, "")
	if err != nil {
		logger.Errorf(c.ctx, "[pre_token_required] unexpected error: %v", err)
	}
	if err != nil || refused != nil {
		return errAuth.response(c.ctx)
	}
	c.User = user
	if py.IsEmpty(user.Confirmed) {
		return (&refusal{http.StatusForbidden, "your account has not been confirmed yet", "account_not_confirmed"}).response(c.ctx)
	}
	return nil
}

// FlagEnabled tells whether a feature is enabled on the account.
func FlagEnabled(u *models.User, flag string) bool {
	if u == nil {
		return false
	}
	f := u.EnabledFeatures.Dict()
	return py.IsNotEmptyKey(f, flag) && py.IsTrue(f[flag])
}

// Granted tells whether the user may use the API behind the flag.
func Granted(u *models.User, flag string) bool {
	return u != nil && (py.IsTrue(u.IsAdmin) || FlagEnabled(u, flag))
}

// CheckFlag refuses (403 not_<flag>) an user without the flag.
func CheckFlag(ctx context.Context, u *models.User, flag string) *Response {
	if Granted(u, flag) {
		return nil
	}
	return (&refusal{http.StatusForbidden, "permission denied", "not_" + flag}).response(ctx)
}

func feature(flag string) Guard {
	return func(c *Ctx) *Response {
		if r := CurrentUser(c); r != nil {
			return r
		}
		return CheckFlag(c.ctx, c.User, flag)
	}
}

// The guards of the APIs which are enabled user by user.
var (
	DaasAPI    = feature("daasapi")
	EmailAPI   = feature("emailapi")
	FaasAPI    = feature("faasapi")
	IotAPI     = feature("iotapi")
	K8sAPI     = feature("k8sapi")
	MonitorAPI = feature("monitorapi")
	StorageAPI = feature("storageapi")
)

var wsSchemes = regexp.MustCompile(`(?i)^(bearer|token|jwt)$`)

// AdminWS is the guard of the websockets, whose clients can't always set a header:
// the user token also comes from the subprotocol ("bearer, <token>") or from the
// x_user_token parameter. It returns the subprotocol to send back.
func AdminWS(c *Ctx) (string, *Response) {
	h := c.R.Header
	user, echo := "", ""
	if a := h.Get("Authorization"); len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
		user = strings.TrimSpace(a[7:])
	}
	if user == "" {
		user = strings.TrimSpace(h.Get("X-User-Token"))
	}
	parts := []string{}
	for _, p := range strings.Split(h.Get("Sec-Websocket-Protocol"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) >= 2 && wsSchemes.MatchString(parts[0]) {
		echo = parts[0]
		if user == "" {
			user = parts[1]
		}
	}
	if user == "" {
		user = c.R.URL.Query().Get("x_user_token")
	}
	refuse := func(f *refusal) *Response {
		r := Detail(f.status, KO(c.ctx, strings.Replace(f.message, "authentification", "authentication", 1), f.code))
		return &r
	}
	u, refused, err := Authenticate(c.ctx, user, strings.TrimSpace(h.Get("X-Auth-Token")))
	switch {
	case err != nil:
		r := Fail(err)
		return echo, &r
	case refused != nil:
		return echo, refuse(refused)
	case py.IsFalse(u.Confirmed):
		return echo, refuse(&refusal{http.StatusForbidden, "your account has not been confirmed yet", "account_not_confirmed"})
	case py.IsFalse(u.IsAdmin):
		return echo, refuse(&refusal{http.StatusForbidden, "permission denied", "permission_denied"})
	}
	c.User = u
	return echo, nil
}

// NewCtx is the context of a request which doesn't go through the routes table
// (the websockets).
func NewCtx(w http.ResponseWriter, r *http.Request) *Ctx {
	return &Ctx{W: w, R: r, ctx: r.Context(), Params: py.Dict{}}
}
