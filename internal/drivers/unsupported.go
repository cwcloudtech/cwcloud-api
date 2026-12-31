package drivers

import (
	"context"
	"net/http"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

var (
	errNoBuckets    = errs.New(http.StatusMethodNotAllowed, "bucket_not_supported", "this provider doesn't support the buckets")
	errNoRegistries = errs.New(http.StatusMethodNotAllowed, "registry_not_supported", "this provider doesn't support the registries")
)

// noBuckets is embedded by the drivers whose provider has no buckets.
type noBuckets struct{}

func (noBuckets) bucketSupport() error { return errNoBuckets }

func (noBuckets) CreateBucket(context.Context, string, string, string, string) (py.Dict, error) {
	return nil, errNoBuckets
}

func (noBuckets) UpdateBucketCredentials(context.Context, *models.Bucket) (py.Dict, error) {
	return nil, errNoBuckets
}

// noRegistries is embedded by the drivers whose provider has no registries.
type noRegistries struct{}

func (noRegistries) registrySupport() error { return errNoRegistries }

func (noRegistries) CreateRegistry(context.Context, string, string, string, string) (py.Dict, error) {
	return nil, errNoRegistries
}

func (noRegistries) UpdateRegistryCredentials(context.Context, *models.Registry) (py.Dict, error) {
	return nil, errNoRegistries
}

// BucketSupport is the refusal (405) of a driver without buckets, nil for the other ones. It's
// checked before a bucket is stored, as its creation runs in the background.
func BucketSupport(d ProviderDriver) error {
	if n, ok := d.(interface{ bucketSupport() error }); ok {
		return n.bucketSupport()
	}
	return nil
}

// RegistrySupport is BucketSupport for the registries.
func RegistrySupport(d ProviderDriver) error {
	if n, ok := d.(interface{ registrySupport() error }); ok {
		return n.registrySupport()
	}
	return nil
}
