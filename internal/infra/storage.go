package infra

import (
	"context"
	"fmt"

	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

// CreateBucket creates the registered bucket on its provider.
func CreateBucket(ctx context.Context, b *models.Bucket, email, hashedName string) error {
	d, err := provider.Driver(py.Val(b.Provider))
	if err != nil {
		return err
	}
	r, err := d.CreateBucket(ctx, email, hashedName, py.Val(b.Region), py.Val(b.Type))
	if err != nil {
		return err
	}
	logger.Debugf(ctx, "[create_bucket] the bucket %s has been created", hashedName)
	return set[models.Bucket](ctx, b.ID, py.Dict{
		"endpoint": text(r["endpoint"]), "bucket_user_id": text(r["user_id"]), "access_key": text(r["access_key"]),
		"secret_key": text(r["secret_key"]), "status": "active",
	})
}

// RefreshBucket reads the bucket again on its provider: its type or its keys, when the driver
// gives them.
func RefreshBucket(ctx context.Context, b *models.Bucket, email string) error {
	d, err := provider.Driver(py.Val(b.Provider))
	if err != nil {
		return err
	}
	r, err := d.RefreshBucket(ctx, email, util.Rehash(py.Val(b.Name), b.Hash))
	if err != nil {
		return err
	}
	values := py.Dict{}
	for _, k := range []string{"type", "endpoint", "access_key", "secret_key"} {
		if v, ok := r[k]; ok {
			values[k] = text(v)
		}
	}
	if len(values) == 0 {
		return nil
	}
	return set[models.Bucket](ctx, b.ID, values)
}

// RenewBucketCredentials replaces the keys of the bucket.
func RenewBucketCredentials(ctx context.Context, b *models.Bucket) error {
	// the former keys don't work anymore: the new ones are stored even if the client is gone
	ctx = context.WithoutCancel(ctx)
	d, err := provider.Driver(py.Val(b.Provider))
	if err != nil {
		return err
	}
	r, err := d.UpdateBucketCredentials(ctx, b)
	if err != nil {
		return err
	}
	access, ok1 := r["access_key"]
	secret, ok2 := r["secret_key"]
	if !ok1 || !ok2 {
		// never replace the working keys by nothing
		return fmt.Errorf("the driver didn't return the keys of the bucket #%d", b.ID)
	}
	return set[models.Bucket](ctx, b.ID, py.Dict{"access_key": text(access), "secret_key": text(secret)})
}

// DeleteBucket removes the bucket from its provider, in the background.
func DeleteBucket(ctx context.Context, b *models.Bucket, email string) {
	Go(ctx, "delete_bucket", func(ctx context.Context) error {
		retry(ctx, "delete_bucket", fmt.Sprintf("provider = %s, bucket = %s, user_email = %s", py.Str(b.Provider), py.Str(b.Name), email), func() error {
			d, err := provider.Driver(py.Val(b.Provider))
			if err != nil {
				return err
			}
			return d.DeleteBucket(ctx, b, email)
		})
		return nil
	})
}

// CreateRegistry creates the registered registry on its provider.
func CreateRegistry(ctx context.Context, r *models.Registry, email, hashedName string) error {
	d, err := provider.Driver(py.Val(r.Provider))
	if err != nil {
		return err
	}
	res, err := d.CreateRegistry(ctx, email, hashedName, py.Val(r.Region), py.Val(r.Type))
	if err != nil {
		return err
	}
	logger.Debugf(ctx, "[create_registry] the registry %s has been created", hashedName)
	values := py.Dict{"endpoint": text(res["endpoint"]), "access_key": text(res["access_key"]), "status": text(res["status"])}
	// some providers only have one credential
	if k, ok := res["secret_key"]; ok {
		values["secret_key"] = text(k)
	}
	return set[models.Registry](ctx, r.ID, values)
}

// RefreshRegistry reads the type of the registry on its provider.
func RefreshRegistry(ctx context.Context, r *models.Registry, email string) error {
	d, err := provider.Driver(py.Val(r.Provider))
	if err != nil {
		return err
	}
	res, err := d.RefreshRegistry(ctx, email, py.Str(r.Name)+"-"+py.Str(r.Hash))
	if err != nil {
		return err
	}
	if t, ok := res["type"]; ok {
		return set[models.Registry](ctx, r.ID, py.Dict{"type": text(t)})
	}
	return nil
}

// RenewRegistryCredentials replaces the keys of the registry.
func RenewRegistryCredentials(ctx context.Context, r *models.Registry) error {
	// the former keys are deleted: the new ones are stored even if the client is gone
	ctx = context.WithoutCancel(ctx)
	d, err := provider.Driver(py.Val(r.Provider))
	if err != nil {
		return err
	}
	res, err := d.UpdateRegistryCredentials(ctx, r)
	if err != nil {
		return err
	}
	access, ok := res["access_key"]
	if !ok {
		return fmt.Errorf("the driver didn't return the key of the registry #%d", r.ID)
	}
	values := py.Dict{"access_key": text(access)}
	if k, ok := res["secret_key"]; ok {
		values["secret_key"] = text(k)
	}
	return set[models.Registry](ctx, r.ID, values)
}

// RegistryLogin is what docker login needs to use the registry.
func RegistryLogin(ctx context.Context, r *models.Registry) (drivers.DockerLogin, error) {
	d, err := provider.Driver(py.Val(r.Provider))
	if err != nil {
		return drivers.DockerLogin{}, err
	}
	return drivers.LoginOf(ctx, d, r)
}

// DeleteRegistry removes the registry from its provider, in the background.
func DeleteRegistry(ctx context.Context, r *models.Registry, email string) {
	Go(ctx, "delete_registry", func(ctx context.Context) error {
		retry(ctx, "delete_registry", fmt.Sprintf("provider = %s, registry = %s, user_email = %s", py.Str(r.Provider), py.Str(r.Name), email), func() error {
			d, err := provider.Driver(py.Val(r.Provider))
			if err != nil {
				return err
			}
			return d.DeleteRegistry(ctx, r, email)
		})
		return nil
	})
}
