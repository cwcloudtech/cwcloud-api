package account

import (
	"context"
	"crypto/rand"
	"net/http"

	"github.com/google/uuid"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

func keyNotFound(c *web.Ctx) web.Response {
	return c.KO(http.StatusNotFound, "api key not found", "api_key_not_found")
}

// newAccessKey is CWC and 17 upper case letters.
func newAccessKey() string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	out := []byte("CWC")
	b := make([]byte, 1)
	for len(out) < 20 {
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		// 234 is a multiple of 26: every letter has the same chance
		if b[0] < 234 {
			out = append(out, letters[b[0]%26])
		}
	}
	return string(out)
}

// createKey generates the key pair of an user: the only answer with the whole key.
func createKey(c *web.Ctx, userID int64) web.Response {
	ctx, p := c.Context(), c.Payload()
	name := py.AsStr(p["name"])
	if py.IsEmpty(name) {
		return c.KO(http.StatusBadRequest, "please provide a name for the api key", "invalid_api_key")
	}
	key := &models.ApiKeys{
		Name: &name, AccessKey: py.Ptr(newAccessKey()), SecretKey: py.Ptr(uuid.NewString()),
		UserID: userID, CreatedAt: py.Ptr(py.NowISO()),
	}
	if err := db.Insert(ctx, key); err != nil {
		return web.Fail(err)
	}
	body, err := db.Alchemy(ctx, key)
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(http.StatusCreated, body)
}

func keysCreateApiKey(c *web.Ctx) web.Response { return createKey(c, c.User.ID) }

func keysGetApiKeys(c *web.Ctx) web.Response {
	ctx := c.Context()
	keys, err := db.List[models.ApiKeys](ctx, "WHERE user_id = $1", c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	logger.Infof(ctx, "[get_api_keys] Retrieved %d API keys for user #%d", len(keys), c.User.ID)
	out := make([]any, len(keys))
	for i, k := range keys {
		out[i] = py.Obj{{K: "id", V: k.ID}, {K: "name", V: k.Name}, {K: "created_at", V: k.CreatedAt}}
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "api_keys", V: out}})
}

func ownKey(ctx context.Context, userID int64, id string) (*models.ApiKeys, error) {
	return db.First[models.ApiKeys](ctx, "WHERE user_id = $1 AND id = $2", userID, id)
}

func keyValue(c *web.Ctx, key *models.ApiKeys, err error) web.Response {
	if err != nil {
		return web.Fail(err)
	}
	if key == nil {
		return keyNotFound(c)
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "value", V: key.SecretKey}})
}

func keysGetApiKeyValue(c *web.Ctx) web.Response {
	key, err := ownKey(c.Context(), c.User.ID, c.Str("key_id"))
	return keyValue(c, key, err)
}

func keyDeleted() web.Response {
	return done(http.StatusOK, "api key successfully deleted", "api_key_deleted")
}

func keysDeleteApiKey(c *web.Ctx) web.Response {
	n, err := db.Delete[models.ApiKeys](c.Context(), "WHERE user_id = $1 AND id = $2", c.User.ID, c.Str("key_id"))
	if err != nil {
		return web.Fail(err)
	}
	if n == 0 {
		return keyNotFound(c)
	}
	return keyDeleted()
}

func verifyApiKey(c *web.Ctx) web.Response {
	p := c.Payload()
	access, secret := py.AsStr(p["access_key"]), py.AsStr(p["secret_key"])
	if py.IsEmpty(access) {
		return c.KO(http.StatusBadRequest, "please provide an access key", "api_key_not_found")
	}
	if py.IsEmpty(secret) {
		return c.KO(http.StatusBadRequest, "please provide a secret key", "api_key_not_found")
	}
	key, err := db.First[models.ApiKeys](c.Context(), "WHERE access_key = $1 AND secret_key = $2", access, secret)
	if err != nil {
		return web.Fail(err)
	}
	if key == nil {
		return c.KO(http.StatusUnauthorized, "invalid api key credentials", "")
	}
	expired, err := web.IsExpired(py.Val(key.ExpirationDate))
	if err != nil {
		return web.Fail(err)
	}
	if expired {
		return c.KO(http.StatusUnauthorized, "api key has expired", "api_key_expired")
	}
	return done(http.StatusOK, "api key credentials are valid", "")
}

func adminApiKeysCreateApiKey(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	var user *models.User
	if email := py.AsStr(p["email"]); py.IsNotEmpty(email) {
		var err error
		if user, err = web.UserByEmail(ctx, email); err != nil {
			return web.Fail(err)
		}
	}
	if user == nil {
		return userNotFound(c, http.StatusNotFound)
	}
	r := createKey(c, user.ID)
	if r.Status == http.StatusCreated {
		logger.Infof(ctx, "[api_keys][admin] %s created the api key '%s' for %s", py.Str(c.User.Email), py.Str(p["name"]), py.Str(user.Email))
	}
	return r
}

func adminApiKeysGetApiKeys(c *web.Ctx) web.Response {
	sql, args := `SELECT k.id, k.name, k.user_id, u.email, k.created_at FROM api_keys k LEFT JOIN "user" u ON u.id = k.user_id`, []any{}
	if id := c.Int("user_id"); id != 0 {
		sql, args = sql+" WHERE k.user_id = $1::bigint", append(args, id)
	} else {
		sql += " ORDER BY k.id DESC"
	}
	keys, err := db.Rows(c.Context(), sql, args...)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "api_keys", V: keys}})
}

func keyByID(ctx context.Context, id int64) (*models.ApiKeys, error) {
	return db.First[models.ApiKeys](ctx, "WHERE id = $1::bigint", id)
}

func adminApiKeysGetApiKeyValue(c *web.Ctx) web.Response {
	key, err := keyByID(c.Context(), c.Int("key_id"))
	return keyValue(c, key, err)
}

func adminApiKeysDeleteApiKey(c *web.Ctx) web.Response {
	ctx := c.Context()
	key, err := keyByID(ctx, c.Int("key_id"))
	if err != nil {
		return web.Fail(err)
	}
	if key == nil {
		return keyNotFound(c)
	}
	if _, err := db.Delete[models.ApiKeys](ctx, "WHERE id = $1", key.ID); err != nil {
		return web.Fail(err)
	}
	logger.Infof(ctx, "[api_keys][admin] %s deleted the api key #%d '%s' of user #%d", py.Str(c.User.Email), key.ID, py.Str(key.Name), key.UserID)
	return keyDeleted()
}
