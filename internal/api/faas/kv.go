package faas

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/redisdb"
	"cwcloud-api/internal/web"
)

func init() {
	positive := func(v any) string {
		if n, ok := v.(int64); ok && n <= 0 {
			return "TTL must be a positive number of hours"
		}
		return ""
	}
	web.After("StorageKVCreateRequest.ttl", positive)
	web.After("StorageKVUpdateRequest.ttl", positive)
}

// A value with a time to live is in Redis, under the base64 of <user>_<key>. The other
// ones are in the database.

func kvKey(user int64, key string) string {
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%d_%s", user, key)))
}

// parseKvKey is false for a key of Redis which isn't one of the storage.
func parseKvKey(redisKey string) (user int64, key string, ok bool) {
	b, err := base64.StdEncoding.DecodeString(redisKey)
	if err != nil || !utf8.Valid(b) {
		return 0, "", false
	}
	id, key, ok := strings.Cut(string(b), "_")
	user, err = strconv.ParseInt(id, 10, 64)
	return user, key, ok && err == nil
}

// kvPattern matches the keys of a user. The characters of the prefix which also depend
// on the key are left out: the keys found have to be checked.
func kvPattern(user int64) string {
	prefix := fmt.Sprintf("%d_", user)
	return base64.StdEncoding.EncodeToString([]byte(prefix))[:len(prefix)*8/6] + "*"
}

func hours(ttl time.Duration) any {
	if ttl <= 0 {
		return nil
	}
	// like python's round(): the exact value is rounded, not the one multiplied by 100
	h, _ := strconv.ParseFloat(strconv.FormatFloat(ttl.Seconds()/3600, 'f', 2, 64), 64)
	return h
}

func missingKv(c *web.Ctx, message string) web.Response {
	return c.KO(http.StatusNotFound, message, "storage_kv_not_found")
}

func dbKv(ctx context.Context, user int64, key string) (*models.StorageKV, error) {
	return db.First[models.StorageKV](ctx, "WHERE user_id = $1 AND storage_key = $2", user, key)
}

func deleteDBKv(ctx context.Context, user int64, key string) (bool, error) {
	n, err := db.Delete[models.StorageKV](ctx, "WHERE user_id = $1 AND storage_key = $2", user, key)
	return n > 0, err
}

func storedKv(c *web.Ctx, status int, message, i18n, key string, payload any) web.Response {
	return web.JSON(status, py.Obj{{K: "status", V: "ok"}, {K: "message", V: message}, {K: "key", V: key}, {K: "payload", V: payload}, {K: "i18n_code", V: i18n}, {K: "cid", V: c.CID()}})
}

// existingKv tells whether the user has this key, in one of the two storages.
func existingKv(ctx context.Context, user int64, key string) (bool, error) {
	kv, err := dbKv(ctx, user, key)
	if err != nil || kv != nil {
		return kv != nil, err
	}
	n, err := redisdb.Client().Exists(ctx, kvKey(user, key)).Result()
	return n > 0, err
}

// storeKv writes the value in the storage chosen by its ttl, and removes it from the
// other one.
func storeKv(c *web.Ctx, user int64, key string, existed bool) web.Response {
	ctx, p := c.Context(), c.Payload()
	payload := p["payload"]
	if ttl, ok := p["ttl"].(int64); ok && ttl > 0 {
		if _, err := deleteDBKv(ctx, user, key); err != nil {
			return c.Err(err)
		}
		b, err := py.Dumps(payload)
		if err != nil {
			return c.Err(err)
		}
		// in seconds: a too long duration is refused by the server
		if err := redisdb.Client().Do(ctx, "setex", kvKey(user, key), ttl*3600, b).Err(); err != nil {
			return c.Err(err)
		}
		return storedKv(c, http.StatusCreated, "Storage key successfully created/updated with TTL", "storage_kv_created", key, payload)
	}
	if err := redisdb.Client().Del(ctx, kvKey(user, key)).Err(); err != nil {
		return c.Err(err)
	}
	now := models.Now()
	n, err := db.Update[models.StorageKV](ctx, py.Dict{"payload": models.JSON{V: payload}, "updated_at": now}, "WHERE user_id = $1 AND storage_key = $2", user, key)
	if err != nil {
		return c.Err(err)
	}
	if n > 0 {
		if existed {
			return storedKv(c, http.StatusOK, "Storage key successfully updated", "storage_kv_updated", key, payload)
		}
		return storedKv(c, http.StatusCreated, "Storage key successfully created", "storage_kv_created", key, payload)
	}
	b, err := py.Dumps(payload)
	if err != nil {
		return c.Err(err)
	}
	// written directly: a null payload is a value
	_, err = db.Exec(ctx, `INSERT INTO storage_kv (id, storage_key, user_id, payload, created_at, updated_at) VALUES ($1, $2, $3, $4::text::jsonb, $5, $5)`, uuid.NewString(), key, user, b, now)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "23") {
		return c.KO(http.StatusConflict, fmt.Sprintf("Storage key '%s' already exists", key), "storage_kv_conflict")
	}
	if err != nil {
		return c.Err(err)
	}
	return storedKv(c, http.StatusCreated, "Storage key successfully created", "storage_kv_created", key, payload)
}

func createStorageKv(c *web.Ctx) web.Response {
	key := py.AsStr(c.Payload()["key"])
	existed, err := existingKv(c.Context(), c.User.ID, key)
	if err != nil {
		return c.Err(err)
	}
	return storeKv(c, c.User.ID, key, existed)
}

func updateStorageKv(c *web.Ctx) web.Response {
	key := c.Str("key")
	existed, err := existingKv(c.Context(), c.User.ID, key)
	if err != nil {
		return c.Err(err)
	}
	if !existed {
		return missingKv(c, fmt.Sprintf("Storage key '%s' not found", key))
	}
	return storeKv(c, c.User.ID, key, true)
}

func updateUserStorageKv(c *web.Ctx) web.Response {
	user, key := c.Int("user_id"), c.Str("key")
	if r := knownUser(c, user, nil); r != nil {
		return *r
	}
	existed, err := existingKv(c.Context(), user, key)
	if err != nil {
		return c.Err(err)
	}
	if !existed {
		return missingKv(c, fmt.Sprintf("Storage key '%s' not found for user ID %d", key, user))
	}
	return storeKv(c, user, key, true)
}

// knownUser is an answer when the user doesn't exist.
func knownUser(c *web.Ctx, id int64, email *any) *web.Response {
	u, err := web.UserByID(c.Context(), id)
	if err != nil {
		r := web.Fail(err)
		return &r
	}
	if u == nil {
		r := c.KO(http.StatusNotFound, fmt.Sprintf("User with ID %d not found", id), "user_not_found")
		return &r
	}
	if email != nil {
		*email = u.Email
	}
	return nil
}

// redisKv is a value of Redis: nil when it's missing or expired.
func redisKv(ctx context.Context, redisKey string) (py.Dict, error) {
	pipe := redisdb.Client().Pipeline()
	value, ttl := pipe.Get(ctx, redisKey), pipe.TTL(ctx, redisKey)
	_, err := pipe.Exec(ctx)
	if errors.Is(err, redis.Nil) || value.Val() == "" && err == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	payload, err := py.Decode([]byte(value.Val()))
	if err != nil {
		return nil, err
	}
	return py.Dict{"payload": payload, "ttl": hours(ttl.Val()), "source": "redis"}, nil
}

func getStorageKv(c *web.Ctx) web.Response {
	ctx, key := c.Context(), c.Str("key")
	d, err := redisKv(ctx, kvKey(c.User.ID, key))
	if err != nil {
		return c.Err(err)
	}
	if d == nil {
		kv, err := dbKv(ctx, c.User.ID, key)
		if err != nil {
			return c.Err(err)
		}
		if kv == nil {
			return missingKv(c, fmt.Sprintf("Storage key '%s' not found", key))
		}
		d = kvItem(kv)
	}
	d["status"], d["key"] = "ok", key
	return web.OK(d)
}

func kvItem(kv *models.StorageKV) py.Dict {
	return py.Dict{"key": kv.StorageKey, "payload": kv.Payload, "created_at": kv.CreatedAt, "updated_at": kv.UpdatedAt, "source": "database", "ttl": nil}
}

// redisKvs are the values of a user, or those of everyone with nil, whose key contains
// the search.
func redisKvs(ctx context.Context, owner *int64, search string) ([]py.Dict, error) {
	pattern := "*"
	if owner != nil {
		pattern = kvPattern(*owner)
	}
	out, seen := []py.Dict{}, map[string]bool{}
	it := redisdb.Client().Scan(ctx, 0, pattern, 100).Iterator()
	for it.Next(ctx) {
		redisKey := it.Val()
		user, key, ok := parseKvKey(redisKey)
		// SCAN may give a key twice
		if !ok || seen[redisKey] || owner != nil && user != *owner || !strings.Contains(strings.ToLower(key), strings.ToLower(search)) {
			continue
		}
		seen[redisKey] = true
		d, err := redisKv(ctx, redisKey)
		if err != nil {
			logger.Errorf(ctx, "Error processing Redis key %s: %v", redisKey, err)
			continue
		}
		if d == nil {
			continue
		}
		now := models.Now()
		d["id"], d["user_id"], d["key"], d["created_at"], d["updated_at"] = "redis_"+redisKey, user, key, now, now
		out = append(out, d)
	}
	return out, it.Err()
}

// searched is the search of the request, "" for a blank one.
func searched(c *web.Ctx) string {
	s := c.Str("search")
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return s
}

const kvSearch = "lower(storage_key) LIKE lower('%' || $1 || '%')"

func kvPage(c *web.Ctx, items []py.Dict, fields ...py.KV) web.Response {
	start, size := int(c.Int("start_index")), int(c.Int("max_results"))
	total := len(items)
	items = items[min(start, total):]
	items = items[:min(size, len(items))]
	return web.OK(append(py.Obj{
		{K: "status", V: "ok"}, {K: "items", V: items}, {K: "count", V: len(items)}, {K: "total_count", V: total},
		{K: "start_index", V: start}, {K: "max_results", V: size},
	}, fields...))
}

func byKey(items []py.Dict) func(i, j int) bool {
	return func(i, j int) bool { return py.AsStr(items[i]["key"]) < py.AsStr(items[j]["key"]) }
}

func getAllStorageKvs(c *web.Ctx) web.Response {
	ctx, search := c.Context(), searched(c)
	rows, err := db.List[models.StorageKV](ctx, "WHERE "+kvSearch+" AND user_id = $2", search, c.User.ID)
	if err != nil {
		return c.Err(err)
	}
	cached, err := redisKvs(ctx, &c.User.ID, search)
	if err != nil {
		return c.Err(err)
	}
	// a key which is in both is the one of Redis
	inRedis := map[any]bool{}
	for _, d := range cached {
		inRedis[d["key"]] = true
		delete(d, "id")
		delete(d, "user_id")
	}
	items := cached
	for _, kv := range rows {
		if !inRedis[kv.StorageKey] {
			items = append(items, kvItem(kv))
		}
	}
	sort.SliceStable(items, byKey(items))
	return kvPage(c, items)
}

func adminKvItem(kv *models.StorageKV, email any) py.Dict {
	d := kvItem(kv)
	d["id"], d["user_id"], d["user_email"] = kv.ID, kv.UserID, email
	return d
}

func getUserKvs(c *web.Ctx) web.Response {
	ctx, user, search := c.Context(), c.Int("user_id"), searched(c)
	var email any
	if r := knownUser(c, user, &email); r != nil {
		return *r
	}
	rows, err := db.List[models.StorageKV](ctx, "WHERE "+kvSearch+" AND user_id = $2", search, user)
	if err != nil {
		return c.Err(err)
	}
	items := []py.Dict{}
	for _, kv := range rows {
		items = append(items, adminKvItem(kv, email))
	}
	cached, err := redisKvs(ctx, &user, search)
	if err != nil {
		return c.Err(err)
	}
	for _, d := range cached {
		d["user_email"] = email
		items = append(items, d)
	}
	sort.SliceStable(items, byKey(items))
	return kvPage(c, items, py.KV{K: "user_id", V: user}, py.KV{K: "user_email", V: email})
}

func getAllKvs(c *web.Ctx) web.Response {
	ctx, search := c.Context(), searched(c)
	limit := ""
	if search == "" {
		limit = " LIMIT 1000"
	}
	rows, err := db.List[models.StorageKV](ctx, "WHERE "+kvSearch+limit, search)
	if err != nil {
		return c.Err(err)
	}
	cached, err := redisKvs(ctx, nil, search)
	if err != nil {
		return c.Err(err)
	}
	ids := []int64{}
	for _, kv := range rows {
		ids = append(ids, kv.UserID)
	}
	for _, d := range cached {
		ids = append(ids, d["user_id"].(int64))
	}
	names, err := emails(ctx, ids)
	if err != nil {
		return c.Err(err)
	}
	items := []py.Dict{}
	for _, kv := range rows {
		items = append(items, adminKvItem(kv, emailOr(names, kv.UserID, "Unknown")))
	}
	for _, d := range cached {
		// the owner of a cached value may be gone
		d["user_email"] = emailOr(names, d["user_id"].(int64), nil)
		items = append(items, d)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if a, b := items[i]["user_id"].(int64), items[j]["user_id"].(int64); a != b {
			return a < b
		}
		return byKey(items)(i, j)
	})
	return kvPage(c, items)
}

func emailOr(names map[int64]any, id int64, def any) any {
	if e, ok := names[id]; ok {
		return e
	}
	return def
}

func getKvById(c *web.Ctx) web.Response {
	ctx, id := c.Context(), c.Str("kv_id")
	missing := missingKv(c, fmt.Sprintf("Storage KV with ID %s not found", id))
	if redisKey, ok := strings.CutPrefix(id, "redis_"); ok {
		user, key, ok := parseKvKey(redisKey)
		if !ok {
			return missing
		}
		d, err := redisKv(ctx, redisKey)
		if err != nil {
			return c.Err(err)
		}
		if d == nil {
			return missing
		}
		names, err := emails(ctx, []int64{user})
		if err != nil {
			return c.Err(err)
		}
		now := models.Now()
		d["status"], d["id"], d["key"], d["user_id"], d["user_email"], d["created_at"], d["updated_at"] = "ok", id, key, user, emailOr(names, user, "Unknown"), now, now
		return web.OK(d)
	}
	kv, err := byID[models.StorageKV](ctx, id)
	if err != nil {
		return c.Err(err)
	}
	if kv == nil {
		return missing
	}
	names, err := emails(ctx, []int64{kv.UserID})
	if err != nil {
		return c.Err(err)
	}
	d := adminKvItem(kv, emailOr(names, kv.UserID, "Unknown"))
	d["status"] = "ok"
	return web.OK(d)
}

func dropKv(ctx context.Context, user int64, key string) (bool, error) {
	n, err := redisdb.Client().Del(ctx, kvKey(user, key)).Result()
	if err != nil {
		return false, err
	}
	deleted, err := deleteDBKv(ctx, user, key)
	return deleted || n > 0, err
}

func kvDeleteStorageKv(c *web.Ctx) web.Response {
	key := c.Str("key")
	deleted, err := dropKv(c.Context(), c.User.ID, key)
	if err != nil {
		return c.Err(err)
	}
	if !deleted {
		return missingKv(c, fmt.Sprintf("Storage key '%s' not found", key))
	}
	return success(http.StatusOK, fmt.Sprintf("Key '%s' successfully deleted", key), "storage_kv_deleted", py.KV{K: "key", V: key})
}

func adminKvDeleteStorageKv(c *web.Ctx) web.Response {
	user, key := c.Int("user_id"), c.Str("key")
	deleted, err := dropKv(c.Context(), user, key)
	if err != nil {
		return c.Err(err)
	}
	if !deleted {
		return missingKv(c, fmt.Sprintf("Storage key '%s' for user %d not found", key, user))
	}
	return success(http.StatusOK, fmt.Sprintf("Key '%s' for user %d successfully deleted", key, user), "admin_storage_kv_deleted", py.KV{K: "key", V: key}, py.KV{K: "user_id", V: user})
}
