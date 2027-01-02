package infra

import (
	"context"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/infra"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

const inRegion = "WHERE provider = $1 AND region = $2 AND status != 'deleted'"

// ownBucket is the bucket of the path if it belongs to the user, nil otherwise.
func ownBucket(c *web.Ctx) (b *models.Bucket, id int64, refused *web.Response) {
	if r := checkProvider(c); r != nil {
		return nil, 0, r
	}
	id, r := numericID(c, "bucketId", "Invalid bucket id", "invalid_numeric_id")
	if r != nil {
		return nil, 0, r
	}
	b, err := db.First[models.Bucket](c.Context(), inRegion+" AND id = $3 AND user_id = $4", c.Str("provider"), c.Str("region"), id, c.User.ID)
	if err != nil {
		return nil, 0, failed(c, err)
	}
	return b, id, nil
}

// reachableBucket is the bucket of the path if it belongs to the user or is shared with them.
func reachableBucket(c *web.Ctx) (*models.Bucket, *web.Response) {
	b, id, refused := ownBucket(c)
	if refused != nil || b != nil {
		return b, refused
	}
	access, err := shared(c, "bucket", id)
	if err != nil {
		return nil, failed(c, err)
	}
	if access != nil {
		if b, err = db.First[models.Bucket](c.Context(), inRegion+" AND id = $3", c.Str("provider"), c.Str("region"), id); err != nil {
			return nil, failed(c, err)
		}
	}
	if b == nil {
		return nil, refuse(c, 404, "Bucket not found", "bucket_not_found")
	}
	return b, nil
}

func get(c *web.Ctx) web.Response {
	b, refused := reachableBucket(c)
	if refused != nil {
		return *refused
	}
	return dumpedOne(c, b)
}

func deleteBucket(c *web.Ctx) web.Response {
	b, _, refused := ownBucket(c)
	if refused != nil {
		return *refused
	}
	if b == nil {
		return c.KO(404, "Bucket not found", "bucket_not_found")
	}
	return removeBucket(c, b, py.Val(c.User.Email))
}

func removeBucket(c *web.Ctx, b *models.Bucket, email string) web.Response {
	if _, err := db.Update[models.Bucket](c.Context(), py.Dict{"status": "deleted"}, "WHERE id = $1", b.ID); err != nil {
		return web.Fail(err)
	}
	if email == "" {
		return c.KO(404, "user doesn't exists anymore", "user_not_found")
	}
	infra.DeleteBucket(c.Context(), b, email)
	return done(200, "bucket successfully deleted", "bucket_deleted")
}

func patchBucket(c *web.Ctx) web.Response {
	b, _, refused := ownBucket(c)
	if refused != nil {
		return *refused
	}
	if b == nil {
		return c.KO(404, "bucket not found", "bucket_not_found")
	}
	if err := infra.RenewBucketCredentials(c.Context(), b); err != nil {
		return c.Err(err)
	}
	return done(200, "bucket successfully updated", "bucket_deleted")
}

func bucketGetAllBuckets(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	own, err := db.List[models.Bucket](c.Context(), inRegion+" AND user_id = $3", c.Str("provider"), c.Str("region"), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	others, err := db.List[models.Bucket](c.Context(), inRegion+
		" AND id IN (SELECT object_id FROM access WHERE user_id = $3 AND object_type = 'bucket')", c.Str("provider"), c.Str("region"), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	return dumped(c, append(own, others...))
}

func adminBucketGetAllBuckets(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	return list[models.Bucket](c, inRegion, c.Str("provider"), c.Str("region"))
}

func getAllBucketsByUserId(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	return list[models.Bucket](c, inRegion+" AND user_id = $3", c.Str("provider"), c.Str("region"), pathUser(c))
}

func createBucket(c *web.Ctx) web.Response {
	r, err := provisionBucket(c)
	if err == nil {
		return r
	}
	if e, ok := errs.As(err); ok {
		// this endpoint has always answered its errors that way, without i18n code
		return c.KO(e.Status, "HTTP Error "+py.Str(e.Status)+": "+e.Message, "")
	}
	return broken(c, "admin_create_bucket", err)
}

func provisionBucket(c *web.Ctx) (web.Response, error) {
	payload := c.Payload()
	name, email, kind := py.AsStr(payload["name"]), py.AsStr(payload["email"]), py.AsStr(payload["type"])
	p, region := c.Str("provider"), c.Str("region")
	if r := checkProvider(c); r != nil {
		return *r, nil
	}
	if r := checkSupport(c, drivers.BucketSupport); r != nil {
		return *r, nil
	}
	if py.IsEmpty(name) {
		return c.KO(400, "please provide bucket name", "provide_bucket_name"), nil
	}
	if py.IsEmpty(email) {
		return c.KO(400, "please provide an email", "provide_email"), nil
	}
	types, err := provider.Infos(p, "bucket_types")
	if err != nil {
		return web.Response{}, err
	}
	if py.IsEmpty(kind) {
		l := py.AsList(types)
		if len(l) == 0 {
			return c.KO(400, "bucket type does not exist", "bucket_type_not_exist"), nil
		}
		kind = py.Str(l[0])
	} else if !contains(types, kind) {
		return c.KO(400, "bucket type does not exist", "bucket_type_not_exist"), nil
	}
	regions, err := provider.Infos(p, "bucket_available_regions")
	if err != nil {
		return web.Response{}, err
	}
	if !contains(regions, region) {
		return c.KO(400, "region does not exist", "region_not_exist"), nil
	}
	user, err := web.UserByEmail(c.Context(), email)
	if err != nil {
		return web.Response{}, err
	}
	if user == nil {
		return c.KO(404, "user not found", "user_not_found"), nil
	}
	if err := infra.CheckName(name); err != nil {
		return web.Response{}, err
	}
	hash, hashedName := util.HashedName(name)
	b := &models.Bucket{
		Hash: &hash, Name: &name, Type: &kind, Region: &region, Provider: &p, Status: py.Ptr("starting"), CreatedAt: py.Ptr(py.NowISO()),
		UserID: &user.ID, BucketUserID: py.Ptr(py.Str(user.ID)),
	}
	if err := db.Insert(c.Context(), b); err != nil {
		return web.Response{}, err
	}
	created := *b
	infra.Go(c.Context(), "create_bucket", func(ctx context.Context) error {
		return infra.CreateBucket(ctx, &created, py.Val(user.Email), hashedName)
	})
	return dumpedOne(c, b), nil
}

// anyBucket is the bucket of an endpoint of the administrators.
func anyBucket(c *web.Ctx, missing, i18n string) (*models.Bucket, *web.Response) {
	id, r := numericID(c, "bucket_id", "Invalid bucket id", "")
	if r != nil {
		return nil, r
	}
	b, err := db.First[models.Bucket](c.Context(), "WHERE id = $1 AND status != 'deleted'", id)
	if err != nil {
		return nil, failed(c, err)
	}
	if b == nil {
		return nil, refuse(c, 404, missing, i18n)
	}
	return b, nil
}

func refreshBucket(c *web.Ctx) web.Response {
	b, refused := anyBucket(c, "Bucket not found", "instance_not_found")
	if refused != nil {
		return *refused
	}
	if err := infra.RefreshBucket(c.Context(), b, py.Val(c.User.Email)); err != nil {
		return c.Err(err)
	}
	return done(200, "bucket successfully refreshed", "bucket_refreshed")
}

func getBucketById(c *web.Ctx) web.Response {
	b, refused := anyBucket(c, "Bucket not found", "bucket_not_found")
	if refused != nil {
		return *refused
	}
	return withOwner(c, b, b.UserID)
}

func deleteBucketById(c *web.Ctx) web.Response {
	b, refused := anyBucket(c, "bucket not found", "bucket_not_found")
	if refused != nil {
		return *refused
	}
	user, err := infra.Owner(c.Context(), b.UserID)
	if err != nil {
		return web.Fail(err)
	}
	return removeBucket(c, b, py.Val(py.Val(user).Email))
}

func updateBucketById(c *web.Ctx) web.Response {
	b, refused := anyBucket(c, "bucket not found", "bucket_not_found")
	if refused != nil {
		return *refused
	}
	if py.IsTrue(c.Payload()["update_creds"]) {
		if err := infra.RenewBucketCredentials(c.Context(), b); err != nil {
			return c.Err(err)
		}
	}
	if r := transfer[models.Bucket](c, b.ID); r != nil {
		return *r
	}
	return done(200, "bucket successfully updated", "bucket_deleted")
}

// transfer gives the bucket or the registry to the user of the payload, if any.
func transfer[T db.Entity](c *web.Ctx, id int64) *web.Response {
	email := py.AsStr(c.Payload()["email"])
	if py.IsEmpty(email) {
		return nil
	}
	user, err := web.UserByEmail(c.Context(), email)
	if err != nil {
		return failed(c, err)
	}
	if user == nil {
		return refuse(c, 404, "user not found", "user_not_found")
	}
	if _, err := db.Update[T](c.Context(), py.Dict{"user_id": user.ID}, "WHERE id = $1", id); err != nil {
		return failed(c, err)
	}
	return nil
}
