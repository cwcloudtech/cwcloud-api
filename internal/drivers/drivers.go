// Package drivers creates the resources on the cloud providers with Pulumi, and reads
// their state. A driver is chosen by the driver key of a provider or of a DNS zone in
// cloud_environments.yml.
//
// To add one: implement ProviderDriver in a new file and register it in its init().
package drivers

import (
	"context"
	"fmt"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// ProviderDriver is a cloud provider. The results are the dictionaries of the former
// implementation: {ip, type}, {endpoint, user_id, access_key, secret_key, type}...
type ProviderDriver interface {
	CreateDNSRecords(ctx context.Context, recordName string, environment py.Dict, ip any, rootDNSZone string) (any, error)
	ListDNSRecords(ctx context.Context) ([]any, error)
	CreateCustomDNSRecord(ctx context.Context, recordName, dnsZone, recordType string, ttl any, data any) (any, error)
	DeleteDNSRecords(ctx context.Context, id any, recordName, rootDNSZone string) (any, error)
	CreateInstance(ctx context.Context, hashedName string, environment py.Dict, region, zone, instanceType, amiImage string, generateDNS any, rootDNSZone string) (py.Dict, error)
	RefreshInstance(ctx context.Context, hashedName string, environment py.Dict, region, zone string) (py.Dict, error)
	GetServerState(server py.Dict) string
	// GetVirtualMachine is nil when there's no such machine.
	GetVirtualMachine(ctx context.Context, region, zone, name string) (py.Dict, error)
	UpdateVirtualMachineStatus(ctx context.Context, region, zone string, serverID any, action string) error
	CreateBucket(ctx context.Context, userEmail, hashedName, region, bucketType string) (py.Dict, error)
	RefreshBucket(ctx context.Context, userEmail, hashedName string) (py.Dict, error)
	UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error)
	DeleteBucket(ctx context.Context, b *models.Bucket, userEmail string) error
	CreateRegistry(ctx context.Context, userEmail, hashedName, region, registryType string) (py.Dict, error)
	RefreshRegistry(ctx context.Context, userEmail, hashedName string) (py.Dict, error)
	UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error)
	DeleteRegistry(ctx context.Context, r *models.Registry, userEmail string) error
	CloudInitScript() string
}

var registry = map[string]func() ProviderDriver{}

// Register declares a driver under the name used in the configuration (ScalewayDriver).
func Register(name string, factory func() ProviderDriver) { registry[name] = factory }

// ByName is the driver of that name.
func ByName(name string) (ProviderDriver, error) {
	f, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown driver %q", name)
	}
	return f(), nil
}
