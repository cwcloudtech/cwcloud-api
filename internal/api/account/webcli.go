package account

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// The web cli of the console runs cwc in the browser. It never gets the token of the
// session: a key is made when the terminal opens, and the console deletes it when the
// terminal closes. It's listed with the other keys of the user, and expires by itself.

// webCliKeyPrefix is the beginning of the name of these keys.
const webCliKeyPrefix = "web-cli-"

var webCliKeyTTL = time.Duration(py.EnvInt("WEB_CLI_KEY_TTL_HOURS", 2)) * time.Hour

func newWebCliKey(userID int64, now time.Time) *models.ApiKeys {
	return &models.ApiKeys{
		Name: py.Ptr(webCliKeyPrefix + util.RandomBytes(6)), ExpirationDate: py.Ptr(now.UTC().Add(webCliKeyTTL).Format(time.RFC3339)),
		AccessKey: py.Ptr(newAccessKey()), SecretKey: py.Ptr(uuid.NewString()), UserID: userID, CreatedAt: py.Ptr(py.NowISO()),
	}
}

// deleteExpiredWebCliKeys removes the keys of the terminals which were not closed properly.
func deleteExpiredWebCliKeys(ctx context.Context, userID int64) error {
	keys, err := db.List[models.ApiKeys](ctx, "WHERE user_id = $1 AND name LIKE $2", userID, webCliKeyPrefix+"%")
	if err != nil {
		return err
	}
	for _, k := range keys {
		date := py.Val(k.ExpirationDate)
		// only the moment written by newWebCliKey: the keys made by the users expire on a plain date, or never
		if _, err := time.Parse(time.RFC3339, date); err != nil {
			continue
		}
		if expired, err := web.IsExpired(date); err != nil || !expired {
			continue
		}
		if _, err := db.Delete[models.ApiKeys](ctx, "WHERE id = $1", k.ID); err != nil {
			return err
		}
	}
	return nil
}

func keysCreateWebCliKey(c *web.Ctx) web.Response {
	ctx := c.Context()
	if err := deleteExpiredWebCliKeys(ctx, c.User.ID); err != nil {
		return web.Fail(err)
	}
	key := newWebCliKey(c.User.ID, time.Now())
	if err := db.Insert(ctx, key); err != nil {
		return web.Fail(err)
	}
	return web.JSON(http.StatusCreated, py.Obj{{K: "status", V: "ok"}, {K: "id", V: key.ID}, {K: "name", V: key.Name},
		{K: "secret_key", V: key.SecretKey}, {K: "expiration_date", V: key.ExpirationDate},
		{K: "expires_in", V: int64(webCliKeyTTL / time.Second)}}).With("Cache-Control", "no-store")
}
