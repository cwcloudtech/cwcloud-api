package infra

import (
	"context"

	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// The caller only sends their token: the keys are those of the bucket or of the registry
// that they can reach.

// explored answers what the driver of a provider reads.
func explored[T any](c *web.Ctx, name *string, read func(ctx context.Context, d drivers.ProviderDriver) (T, error)) web.Response {
	d, err := provider.Driver(py.Val(name))
	if err != nil {
		return c.Err(err)
	}
	out, err := read(c.Context(), d)
	if err != nil {
		return c.Err(err)
	}
	return web.OK(out)
}

func objects(c *web.Ctx, b *models.Bucket, refused *web.Response) web.Response {
	if refused != nil {
		return *refused
	}
	return explored(c, b.Provider, func(ctx context.Context, d drivers.ProviderDriver) (drivers.Objects, error) {
		return drivers.ListObjects(ctx, d, b, c.Str("path"), c.Str("cursor"))
	})
}

func download(c *web.Ctx, b *models.Bucket, refused *web.Response) web.Response {
	if refused != nil {
		return *refused
	}
	if py.IsEmpty(c.Str("path")) {
		return c.KO(400, "please provide the path of a file", "provide_object_path")
	}
	return explored(c, b.Provider, func(ctx context.Context, d drivers.ProviderDriver) (drivers.Download, error) {
		return drivers.DownloadObject(ctx, d, b, c.Str("path"))
	})
}

func images(c *web.Ctx, r *models.Registry, refused *web.Response) web.Response {
	if refused != nil {
		return *refused
	}
	return explored(c, r.Provider, func(ctx context.Context, d drivers.ProviderDriver) (drivers.Images, error) {
		return drivers.ListImages(ctx, d, r, c.Str("cursor"))
	})
}

func imageVersions(c *web.Ctx, r *models.Registry, refused *web.Response) web.Response {
	if refused != nil {
		return *refused
	}
	return explored(c, r.Provider, func(ctx context.Context, d drivers.ProviderDriver) (drivers.ImageVersions, error) {
		return drivers.ListImageVersions(ctx, d, r, c.Str("image"), c.Str("cursor"))
	})
}

func getBucketObjects(c *web.Ctx) web.Response {
	b, refused := reachableBucket(c)
	return objects(c, b, refused)
}

func getBucketObjectsByID(c *web.Ctx) web.Response {
	b, refused := anyBucket(c, "Bucket not found", "bucket_not_found")
	return objects(c, b, refused)
}

func getBucketDownload(c *web.Ctx) web.Response {
	b, refused := reachableBucket(c)
	return download(c, b, refused)
}

func getBucketDownloadByID(c *web.Ctx) web.Response {
	b, refused := anyBucket(c, "Bucket not found", "bucket_not_found")
	return download(c, b, refused)
}

func getRegistryImages(c *web.Ctx) web.Response {
	r, refused := reachableRegistry(c)
	return images(c, r, refused)
}

func getRegistryImagesByID(c *web.Ctx) web.Response {
	r, refused := anyRegistry(c, "registry not found", "")
	return images(c, r, refused)
}

func getRegistryImageVersions(c *web.Ctx) web.Response {
	r, refused := reachableRegistry(c)
	return imageVersions(c, r, refused)
}

func getRegistryImageVersionsByID(c *web.Ctx) web.Response {
	r, refused := anyRegistry(c, "registry not found", "")
	return imageVersions(c, r, refused)
}
