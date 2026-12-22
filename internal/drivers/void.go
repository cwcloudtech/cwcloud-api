package drivers

import (
	"context"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

func init() {
	Register("VoidDriver", func() ProviderDriver { return void{} })
	Register("CloudflareDriver", func() ProviderDriver { return cloudflare{} })
}

// void creates nothing: it's for the development.
type void struct{}

func log(ctx context.Context, method, format string, a ...any) {
	logger.Infof(ctx, "[VoidDriver]["+method+"] "+format, a...)
}

func (void) CreateDNSRecords(ctx context.Context, name string, environment py.Dict, ip any, zone string) (any, error) {
	log(ctx, "create_dns_records", "record_name = %s, environment = %s, root_dns_zone = %s", name, py.Str(environment), zone)
	return nil, nil
}

func (void) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	log(ctx, "create_instance", "hashed_instance_name = %s, environment = %s, instance_region = %s, instance_zone = %s, instance_type = %s, ami_image = %s, generate_dns = %s, root_dns_zone = %s", name, py.Str(environment), region, zone, instanceType, image, py.Str(generateDNS), rootDNSZone)
	return py.Dict{}, nil
}

func (void) CreateCustomDNSRecord(ctx context.Context, name, zone, recordType string, ttl, data any) (any, error) {
	log(ctx, "create_custom_dns_record", "record_name = %s, dns_zone = %s, record_type = %s, ttl = %s, data = %s", name, zone, recordType, py.Str(ttl), py.Str(data))
	return py.Dict{}, nil
}

func (void) DeleteDNSRecords(ctx context.Context, id any, name, zone string) (any, error) {
	log(ctx, "delete_dns_records", "record_id = %s, record_name = %s, dns_zone = %s", py.Str(id), name, zone)
	return py.Dict{}, nil
}

func (void) ListDNSRecords(ctx context.Context) ([]any, error) {
	logger.Infof(ctx, "[VoidDriver][list_dns_records]")
	return []any{}, nil
}

func (void) RefreshInstance(ctx context.Context, name string, environment py.Dict, region, zone string) (py.Dict, error) {
	log(ctx, "refresh_instance", "hashed_instance_name = %s, environment = %s, instance_region = %s, instance_zone = %s", name, py.Str(environment), region, zone)
	return py.Dict{}, nil
}

func (void) GetServerState(server py.Dict) string {
	log(context.Background(), "get_server_state", "server = %s", py.Str(server))
	return "starting"
}

func (void) GetVirtualMachine(ctx context.Context, region, zone, name string) (py.Dict, error) {
	log(ctx, "get_virtual_machine", "region = %s, zone = %s, instance_name = %s", region, zone, name)
	return nil, nil
}

func (void) UpdateVirtualMachineStatus(ctx context.Context, region, zone string, id any, action string) error {
	log(ctx, "update_virtual_machine_status", "region = %s, zone = %s, server_id = %s, action = %s", region, zone, py.Str(id), action)
	return nil
}

func unknownEndpoint(kind string) py.Dict {
	return py.Dict{"endpoint": "https://unkown." + kind + ".comwork.io", "access_key": nil, "secret_key": nil, "status": "active"}
}

func (void) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	log(ctx, "create_bucket", "user_email = %s, hashed_bucket_name = %s, region = %s, bucket_type = %s", email, name, region, bucketType)
	return unknownEndpoint("bucket"), nil
}

func (void) RefreshBucket(ctx context.Context, email, name string) (py.Dict, error) {
	log(ctx, "refresh_bucket", "user_email = %s, hashed_bucket_name = %s", email, name)
	return py.Dict{}, nil
}

func (void) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	log(ctx, "update_bucket_credentials", "bucket = %d", b.ID)
	return noCredentials(), nil
}

func (void) DeleteBucket(ctx context.Context, b *models.Bucket, email string) error {
	log(ctx, "delete_bucket", "bucket = %d, user_email = %s", b.ID, email)
	return nil
}

func (void) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	log(ctx, "create_registry", "user_email = %s, hashed_name = %s, region = %s, type = %s", email, name, region, registryType)
	return unknownEndpoint("registry"), nil
}

func (void) RefreshRegistry(ctx context.Context, email, name string) (py.Dict, error) {
	log(ctx, "refresh_registry", "user_email = %s, hashed_registry_name = %s", email, name)
	return py.Dict{}, nil
}

func (void) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	log(ctx, "update_registry_credentials", "registry = %d", r.ID)
	return noCredentials(), nil
}

func (void) DeleteRegistry(ctx context.Context, r *models.Registry, email string) error {
	log(ctx, "delete_registry", "registry = %d, user_email = %s", r.ID, email)
	return nil
}

func (void) CloudInitScript() string { return "cloud-init.yml" }

// cloudflare only has the DNS records of the machines of the other providers.
type cloudflare struct{}

func (cloudflare) CreateDNSRecords(ctx context.Context, name string, environment py.Dict, ip any, zone string) (any, error) {
	return nil, eachRecord(ctx, name, environment, ip, zone, cloudflareRecord)
}

func (cloudflare) CloudInitScript() string { return "cloud-init.yml" }

func (cloudflare) CreateInstance(context.Context, string, py.Dict, string, string, string, string, any, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (cloudflare) RefreshInstance(context.Context, string, py.Dict, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (cloudflare) GetServerState(py.Dict) string { return "starting" }

func (cloudflare) GetVirtualMachine(context.Context, string, string, string) (py.Dict, error) {
	return nil, nil
}

func (cloudflare) UpdateVirtualMachineStatus(context.Context, string, string, any, string) error {
	return nil
}

func (cloudflare) CreateBucket(context.Context, string, string, string, string) (py.Dict, error) {
	return unknownEndpoint("bucket"), nil
}

func (cloudflare) RefreshBucket(context.Context, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (cloudflare) UpdateBucketCredentials(context.Context, *models.Bucket) (py.Dict, error) {
	return noCredentials(), nil
}

func (cloudflare) DeleteBucket(context.Context, *models.Bucket, string) error { return nil }

func (cloudflare) CreateRegistry(context.Context, string, string, string, string) (py.Dict, error) {
	return unknownEndpoint("registry"), nil
}

func (cloudflare) RefreshRegistry(context.Context, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (cloudflare) UpdateRegistryCredentials(context.Context, *models.Registry) (py.Dict, error) {
	return noCredentials(), nil
}

func (cloudflare) DeleteRegistry(context.Context, *models.Registry, string) error { return nil }

// The routes answer "not implemented" to a nil result.

func (cloudflare) CreateCustomDNSRecord(context.Context, string, string, string, any, any) (any, error) {
	return nil, nil
}

func (cloudflare) DeleteDNSRecords(context.Context, any, string, string) (any, error) {
	return nil, nil
}

func (cloudflare) ListDNSRecords(context.Context) ([]any, error) { return nil, nil }
