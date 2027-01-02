package drivers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// cloudMocks answers the outputs which the providers give.
type cloudMocks struct{ recorder }

func (m *cloudMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	id, out, err := m.recorder.NewResource(a)
	for k, v := range map[string]py.Dict{
		"scaleway:iam/apiKey:ApiKey":                           {"accessKey": "AK", "secretKey": "SK"},
		"scaleway:index/objectBucket:ObjectBucket":             {"endpoint": "e"},
		"scaleway:index/registryNamespace:RegistryNamespace":   {"endpoint": "e"},
		"alicloud:ecs/instance:Instance":                       {"publicIp": "1.1.1.1"},
		"alicloud:oss/bucket:Bucket":                           {"extranetEndpoint": "oss-eu-central-1.aliyuncs.com"},
		"alicloud:ram/accessKey:AccessKey":                     {"secret": "SK"},
		"ovh:CloudProject/containerRegistry:ContainerRegistry": {"url": "https://h.gra9.container-registry.ovh.net"},
		"azure-native:network:PublicIPAddress":                 {"ipAddress": "1.1.1.1"},
		"azure-native:containerregistry:Registry":              {"loginServer": "r.azurecr.io"},
		"ionoscloud:compute/iPBlock:IPBlock":                   {"ips": []any{"1.1.1.1"}},
		"ionoscloud:compute/s3Key:S3Key":                       {"secretKey": "SK"},
		"ionoscloud:creg/registry:Registry":                    {"hostname": "r.cr.de-fra.ionos.com"},
		"ionoscloud:creg/registryToken:RegistryToken":          {"credentials": []any{py.Dict{"username": "AK", "password": "SK"}}},
		"exoscale:index/computeInstance:ComputeInstance":       {"publicIpAddress": "1.1.1.1"},
		"exoscale:index/iamApiKey:IamApiKey":                   {"key": "AK", "secret": "SK"},
		"proxmoxve:index/vmLegacy:VmLegacy":                    {"ipv4Addresses": []any{[]any{"127.0.0.1"}, []any{"169.254.1.1", "1.1.1.1"}}},
	}[a.TypeToken] {
		out[resource.PropertyKey(k)] = resource.NewPropertyValue(v)
	}
	if a.TypeToken == "ionoscloud:compute/lan:Lan" {
		id = "2"
	}
	return id, out, err
}

func cloudEnv(t *testing.T) {
	for k, v := range map[string]string{
		"SCW_ACCESS_KEY": "SCWXXXXXXXXXXXXXXXXX", "SCW_SECRET_KEY": testUUID, "SCW_PROJECT_ID": testUUID, "SCW_ORGANIZATION_ID": testUUID, "CLOUDFLARE_API_TOKEN": "cf-dummy",
		"ALIBABA_CLOUD_ACCESS_KEY_ID": "ak", "ALIBABA_CLOUD_ACCESS_KEY_SECRET": "sk",
		"AZURE_CLIENT_ID": "client", "AZURE_CLIENT_SECRET": "secret", "AZURE_TENANT_ID": "tenant", "AZURE_SUBSCRIPTION_ID": "sub", "AZURE_RESOURCE_GROUP_NAME": "rg",
		"IONOS_TOKEN": "token", "IONOS_S3_ACCESS_KEY": "s3ak", "IONOS_S3_SECRET_KEY": "s3sk", "IONOS_USERS_EMAIL_DOMAIN": "example.com",
		"EXOSCALE_API_KEY": "EXOkey", "EXOSCALE_API_SECRET": "secret",
		"PROXMOX_VE_ENDPOINT": "https://pve:8006/", "PROXMOX_VE_API_TOKEN": "root@pam!cwcloud=uuid",
	} {
		t.Setenv(k, v)
	}
	oldRoot, oldTransport, oldApply := config.RootDir, transport, apply
	t.Cleanup(func() { config.RootDir, transport, apply = oldRoot, oldTransport, oldApply })
	config.RootDir = "testdata"
}

// answer replaces the APIs: the calls are kept as "METHOD host/path body".
func answer(t *testing.T, routes map[string]any) *[]string {
	var calls []string
	transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		call := r.Method + " " + r.URL.Host + r.URL.Path
		if a := r.Header.Get("X-Acs-Action"); a != "" {
			call += " " + a
		}
		status, body := 404, any(py.Dict{})
		if v, ok := routes[call]; ok {
			status, body = 200, v
		}
		if r.Body != nil && r.Header.Get("Content-Type") == "application/json" {
			b, _ := io.ReadAll(r.Body)
			call += " " + string(b)
		}
		calls = append(calls, call)
		b, err := json.Marshal(body)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, err
	})
	return &calls
}

// mockOutputs runs the program of a stack, and returns what it exports: the mocks of pulumi don't give it.
func mockOutputs(r stackRun, mocks pulumi.MockResourceMonitor) (py.Dict, error) {
	var lock sync.Mutex
	var read sync.WaitGroup
	out := py.Dict{}
	err := pulumi.RunErr(func(p *pulumi.Context) error {
		if err := r.program(p); err != nil {
			return err
		}
		f := reflect.ValueOf(p).Elem().FieldByName("state").Elem().FieldByName("exports")
		for k, v := range *(*map[string]pulumi.Input)(unsafe.Pointer(f.UnsafeAddr())) { // #nosec G103 -- a private field
			read.Add(1)
			pulumi.ToOutput(v).ApplyT(func(v any) any {
				defer read.Done()
				lock.Lock()
				defer lock.Unlock()
				if s := reflect.ValueOf(v); s.Kind() == reflect.String {
					v = s.String()
				}
				out[k] = v
				return v
			})
		}
		return nil
	}, pulumi.WithMocks(r.project, r.stack, mocks))
	if err == nil { // pulumi doesn't wait for the values which don't come from a resource
		read.Wait()
	}
	return out, err
}

// plain removes the envelopes of the secrets, and the types of the registrations.
func plain(v any) any {
	switch v := v.(type) {
	case map[string]any:
		if inner, ok := v["value"]; ok && v[resource.SigKey] != nil {
			return plain(inner)
		}
		out := map[string]any{}
		for k, x := range v {
			out[k] = plain(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = plain(x)
		}
		return out
	}
	return v
}

const (
	testUUID   = "11111111-1111-1111-1111-111111111111"
	azureToken = "POST login.microsoftonline.com/tenant/oauth2/v2.0/token"
	azureRG    = "management.azure.com/subscriptions/sub/resourceGroups/rg/providers/"
)

// cloudCases are shared with the previews made by hand with the plugins of the providers.
var cloudCases = []struct {
	name, driver, method string
	args                 [5]string // email or type, name, region, type or image, zone
	want                 py.Dict
	// has is "type name path.of.the.input" -> value
	has map[string]any
}{
	{
		name: "scaleway bucket", driver: "ScalewayDriver", method: "bucket", args: [5]string{"a@b.c", "data-x1", "fr-par", "private"},
		want: py.Dict{"endpoint": "e", "access_key": "AK", "secret_key": "SK", "status": "active"},
		has: map[string]any{
			"scaleway:account/project:Project data-x1 organizationId":    testUUID,
			"scaleway:iam/policy:Policy data-x1 rules":                   []any{map[string]any{"projectIds": []any{"data-x1-id"}, "permissionSetNames": []any{"ObjectStorageBucketsRead", "ObjectStorageObjectsRead", "ObjectStorageObjectsWrite", "ObjectStorageObjectsDelete"}}},
			"scaleway:iam/apiKey:ApiKey data-x1 defaultProjectId":        "data-x1-id",
			"scaleway:index/objectBucket:ObjectBucket data-x1 projectId": "data-x1-id",
			"scaleway:index/objectBucket:ObjectBucket data-x1 acl":       "private",
		},
	},
	{
		name: "scaleway registry", driver: "ScalewayDriver", method: "registry", args: [5]string{"a@b.c", "img-x1", "fr-par", "public"},
		want: py.Dict{"endpoint": "e", "access_key": "AK", "secret_key": "SK", "status": "active"},
		has: map[string]any{
			"scaleway:iam/policy:Policy img-x1 rules":                             []any{map[string]any{"projectIds": []any{"img-x1-id"}, "permissionSetNames": []any{"ContainerRegistryFullAccess"}}},
			"scaleway:index/registryNamespace:RegistryNamespace img-x1 projectId": "img-x1-id",
			"scaleway:index/registryNamespace:RegistryNamespace img-x1 isPublic":  true,
		},
	},
	{
		name: "alibaba instance", driver: "AlibabaDriver", method: "instance", args: [5]string{"ecs.e-c1m1.large", "web-x1", "eu-central-1", "ubuntu_24_04_x64", "a"},
		want: py.Dict{"ip": "1.1.1.1"},
		has: map[string]any{
			"alicloud:ecs/instance:Instance web-x1 availabilityZone": "eu-central-1a", "alicloud:ecs/instance:Instance web-x1 vswitchId": "vsw-1",
			"alicloud:ecs/instance:Instance web-x1 securityGroups": []any{"sg-1"},
		},
	},
	{
		name: "alibaba bucket", driver: "AlibabaDriver", method: "bucket", args: [5]string{"a@b.c", "data-x1", "eu-central-1", "public-read"},
		want: py.Dict{"endpoint": "data-x1.oss-eu-central-1.aliyuncs.com", "access_key": "data-x1-id", "secret_key": "SK", "status": "active"},
		has: map[string]any{
			"alicloud:oss/bucketAcl:BucketAcl data-x1 acl": "public-read", "alicloud:ram/accessKey:AccessKey data-x1 userName": "user-data-x1",
			"alicloud:oss/bucketPublicAccessBlock:BucketPublicAccessBlock data-x1 blockPublicAccess": false,
		},
	},
	{
		name: "azure instance", driver: "AzureDriver", method: "instance", args: [5]string{"Standard_B1s", "web-x1", "francecentral", "Debian:debian-12:12-gen2:latest", "1"},
		want: py.Dict{"ip": "1.1.1.1"},
		has: map[string]any{
			"azure-native:compute:VirtualMachine web-x1 zones":                                []any{"1"},
			"azure-native:compute:VirtualMachine web-x1 storageProfile.imageReference.offer":  "debian-12",
			"azure-native:network:NetworkInterface network-interface networkSecurityGroup.id": "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Network/networkSecurityGroups/web",
		},
	},
	{
		name: "azure bucket", driver: "AzureDriver", method: "bucket", args: [5]string{"a@b.c", "Data-x1", "francecentral", "private"},
		want: py.Dict{"endpoint": "https://" + azureAccount("Data-x1") + ".blob.core.windows.net/Data-x1", "access_key": azureAccount("Data-x1"), "secret_key": "SK", "status": "active"},
		has: map[string]any{
			"azure-native:storage:StorageAccount Data-x1 allowBlobPublicAccess": false, "azure-native:storage:BlobContainer Data-x1 publicAccess": "None",
		},
	},
	{
		name: "azure registry", driver: "AzureDriver", method: "registry", args: [5]string{"a@b.c", "img-x1", "francecentral", "public"},
		want: py.Dict{"endpoint": "r.azurecr.io", "access_key": "AK", "secret_key": "SK", "status": "active"},
		has: map[string]any{
			"azure-native:containerregistry:Registry img-x1 sku.name": "Standard", "azure-native:containerregistry:Registry img-x1 anonymousPullEnabled": true,
		},
	},
	{
		name: "ionos instance", driver: "IonosDriver", method: "instance", args: [5]string{"S", "web-x1", "de-fra", "ubuntu:latest", "1"},
		want: py.Dict{"ip": "1.1.1.1"},
		has: map[string]any{
			"ionoscloud:compute/datacenter:Datacenter web-x1 location": "de/fra", "ionoscloud:compute/server:Server web-x1 datacenterId": "web-x1-id",
			"ionoscloud:compute/server:Server web-x1 ram": 4096.0, "ionoscloud:compute/server:Server web-x1 volume.size": 40.0, "ionoscloud:compute/server:Server web-x1 nic.lan": 2.0,
		},
	},
	{
		name: "ionos instance in a shared datacenter", driver: "IonosDriver", method: "instance", args: [5]string{"S", "web-x1", "de-fra", "ubuntu:latest", "2"},
		want: py.Dict{"ip": "1.1.1.1"},
		has:  map[string]any{"ionoscloud:compute/server:Server web-x1 datacenterId": "dc-2", "ionoscloud:compute/server:Server web-x1 nic.lan": 3.0},
	},
	{
		name: "ionos bucket", driver: "IonosDriver", method: "bucket", args: [5]string{"a@b.c", "data-x1", "eu-central-3", "private"},
		want: py.Dict{"endpoint": "https://data-x1.s3.eu-central-3.ionoscloud.com", "access_key": "data-x1-id", "secret_key": "SK", "status": "active"},
		has: map[string]any{
			"ionoscloud:compute/user:User data-x1 email":                        "data-x1@example.com",
			"ionoscloud:objectstorage/bucketPolicy:BucketPolicy data-x1 policy": ionosBucketPolicy("data-x1", "31000000:data-x1-id", false),
		},
	},
	{
		name: "ionos registry", driver: "IonosDriver", method: "registry", args: [5]string{"a@b.c", "img-x1", "de-fra", "private"},
		want: py.Dict{"endpoint": "r.cr.de-fra.ionos.com", "access_key": "AK", "secret_key": "SK", "status": "active"},
		has:  map[string]any{"ionoscloud:creg/registryToken:RegistryToken img-x1 registryId": "img-x1-id"},
	},
	{
		name: "exoscale instance", driver: "ExoscaleDriver", method: "instance", args: [5]string{"standard.medium", "web-x1", "ch-gva-2", testUUID, "1"},
		want: py.Dict{"ip": "1.1.1.1"},
		has: map[string]any{
			"exoscale:index/computeInstance:ComputeInstance web-x1 zone": "ch-gva-2", "exoscale:index/computeInstance:ComputeInstance web-x1 templateId": testUUID,
			"exoscale:index/computeInstance:ComputeInstance web-x1 diskSize": 50.0, "exoscale:index/computeInstance:ComputeInstance web-x1 securityGroupIds": []any{"sg-1"},
		},
	},
	{
		name: "exoscale bucket", driver: "ExoscaleDriver", method: "bucket", args: [5]string{"a@b.c", "data-x1", "ch-gva-2", "public-read"},
		want: py.Dict{"endpoint": "https://data-x1.sos-ch-gva-2.exo.io", "access_key": "AK", "secret_key": "SK", "status": "active"},
		has: map[string]any{
			"aws:s3/bucketAclV2:BucketAclV2 data-x1 acl": "public-read", "exoscale:index/iamApiKey:IamApiKey data-x1 roleId": "data-x1-id",
			"exoscale:index/iamRole:IamRole data-x1 policy.defaultServiceStrategy": "deny",
			"exoscale:index/iamRole:IamRole data-x1 policy.services.sos.rules": []any{
				map[string]any{"action": "deny", "expression": "!(parameters.bucket == 'data-x1')"},
				map[string]any{"action": "deny", "expression": "operation in ['create-bucket', 'delete-bucket']"}, map[string]any{"action": "allow", "expression": "true"},
			},
		},
	},
	{
		name: "proxmox instance", driver: "ProxmoxDriver", method: "instance", args: [5]string{"S", "web-x1", "paris", "9000", "pve1"},
		want: py.Dict{"ip": "1.1.1.1"},
		has: map[string]any{
			"proxmoxve:index/fileLegacy:FileLegacy cloud-init datastoreId": "cephfs", "proxmoxve:index/vmLegacy:VmLegacy web-x1 clone.vmId": 9000.0,
			"proxmoxve:index/vmLegacy:VmLegacy web-x1 memory.dedicated": 4096.0, "proxmoxve:index/vmLegacy:VmLegacy web-x1 initialization.userDataFileId": "cloud-init-id",
		},
	},
}

var cloudRoutes = map[string]any{
	azureToken: py.Dict{"access_token": "t"},
	"POST " + azureRG + "Microsoft.Storage/storageAccounts/" + azureAccount("Data-x1") + "/listKeys":             py.Dict{"keys": []any{py.Dict{"value": "SK"}}},
	"POST " + azureRG + "Microsoft.ContainerRegistry/registries/" + azureRegistry("img-x1") + "/listCredentials": py.Dict{"username": "AK", "passwords": []any{py.Dict{"value": "SK"}}},
	"GET api.ionos.com/cloudapi/v6/contracts":                                                                    py.Dict{"items": []any{py.Dict{"properties": py.Dict{"contractNumber": 31000000}}}},
}

func runCloudCase(i int) (py.Dict, error) {
	c := cloudCases[i]
	d, err := ByName(c.driver)
	if err != nil {
		return nil, err
	}
	ctx := WithCloudInit(context.Background(), testScript)
	switch c.method {
	case "instance":
		return d.CreateInstance(ctx, c.args[1], py.Dict{"path": "wordpress", "subdomains": ""}, c.args[2], c.args[4], c.args[0], c.args[3], "false", "")
	case "bucket":
		return d.CreateBucket(ctx, c.args[0], c.args[1], c.args[2], c.args[3])
	}
	return d.CreateRegistry(ctx, c.args[0], c.args[1], c.args[2], c.args[3])
}

func TestClouds(t *testing.T) {
	cloudEnv(t)
	for i, c := range cloudCases {
		t.Run(c.name, func(t *testing.T) {
			answer(t, cloudRoutes)
			mocks := &cloudMocks{recorder{resources: map[string]py.Dict{}}}
			apply = func(_ context.Context, r stackRun, _ ...optup.Option) (py.Dict, error) {
				return mockOutputs(r, mocks)
			}
			got, err := runCloudCase(i)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, %v, want %v", got, err, c.want)
			}
			for k, want := range c.has {
				f := strings.Split(k, " ")
				if v := at(plain(mocks.resources[f[0]+" "+f[1]]["object"]), strings.Split(f[2], ".")...); !reflect.DeepEqual(v, want) {
					t.Errorf("%s = %v, want %v", k, v, want)
				}
			}
			for k, r := range mocks.resources {
				if p := py.AsStr(r["version"]); p == "" {
					t.Errorf("%s has no version", k)
				}
			}
		})
	}
}

func TestRenewedKeys(t *testing.T) {
	cloudEnv(t)
	str := func(s string) *string { return &s }
	bucket := &models.Bucket{Name: str("data"), Hash: str("x1"), AccessKey: str("old"), Region: str("ch-gva-2")}
	registry := &models.Registry{Name: str("img"), Hash: str("x1"), AccessKey: str("old")}
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		routes map[string]any
		renew  func() (py.Dict, error)
		last   string
	}{
		{"scaleway", map[string]any{
			"GET api.scaleway.com/iam/v1alpha1/applications": py.Dict{"applications": []any{py.Dict{"name": "data-x10", "id": "other"}, py.Dict{"name": "data-x1", "id": "app"}}},
			"GET api.scaleway.com/account/v3/projects":       py.Dict{"projects": []any{py.Dict{"name": "data-x1", "id": "project"}}},
			"POST api.scaleway.com/iam/v1alpha1/api-keys":    py.Dict{"access_key": "AK", "secret_key": "SK"},
		}, func() (py.Dict, error) { return scaleway{}.UpdateBucketCredentials(ctx, bucket) }, "DELETE api.scaleway.com/iam/v1alpha1/api-keys/old"},
		{"alibaba", map[string]any{
			"POST ram.aliyuncs.com/ CreateAccessKey": py.Dict{"AccessKey": py.Dict{"AccessKeyId": "AK", "AccessKeySecret": "SK"}},
		}, func() (py.Dict, error) { return alibaba{}.UpdateBucketCredentials(ctx, bucket) }, "POST ram.aliyuncs.com/ CreateAccessKey"},
		{"azure", map[string]any{
			azureToken: py.Dict{"access_token": "t"},
			"POST " + azureRG + "Microsoft.ContainerRegistry/registries/" + azureRegistry("img-x1") + "/regenerateCredential": py.Dict{"username": "AK", "passwords": []any{py.Dict{"value": "SK"}}},
		}, func() (py.Dict, error) { return azure{}.UpdateRegistryCredentials(ctx, registry) }, "POST " + azureRG + "Microsoft.ContainerRegistry/registries/" + azureRegistry("img-x1") + `/regenerateCredential {"name":"password"}`},
		{"ionos bucket", map[string]any{
			"GET api.ionos.com/cloudapi/v6/um/users":           py.Dict{"items": []any{py.Dict{"id": "u", "properties": py.Dict{"email": "data-x1@example.com"}}}},
			"POST api.ionos.com/cloudapi/v6/um/users/u/s3keys": py.Dict{"id": "AK", "properties": py.Dict{"secretKey": "SK"}},
		}, func() (py.Dict, error) { return ionos{}.UpdateBucketCredentials(ctx, bucket) }, "DELETE api.ionos.com/cloudapi/v6/um/users/u/s3keys/old"},
		{"exoscale bucket", map[string]any{
			"GET api-ch-gva-2.exoscale.com/v2/iam-role":       py.Dict{"iam-roles": []any{py.Dict{"id": "other", "name": "data-x10"}, py.Dict{"id": "role", "name": "data-x1"}}},
			"POST api-ch-gva-2.exoscale.com/v2/api-key":       py.Dict{"key": "AK", "secret": "SK"},
			"DELETE api-ch-gva-2.exoscale.com/v2/api-key/old": py.Dict{},
		}, func() (py.Dict, error) { return exoscale{}.UpdateBucketCredentials(ctx, bucket) }, "DELETE api-ch-gva-2.exoscale.com/v2/api-key/old"},
		{"ionos registry", map[string]any{
			"GET api.ionos.com/containerregistries/registries":           py.Dict{"items": []any{py.Dict{"id": "r", "properties": py.Dict{"name": "img-x1"}}}},
			"GET api.ionos.com/containerregistries/registries/r/tokens":  py.Dict{"items": []any{py.Dict{"id": "t", "properties": py.Dict{"credentials": py.Dict{"username": "old"}}}}},
			"POST api.ionos.com/containerregistries/registries/r/tokens": py.Dict{"properties": py.Dict{"credentials": py.Dict{"username": "AK", "password": "SK"}}},
		}, func() (py.Dict, error) { return ionos{}.UpdateRegistryCredentials(ctx, registry) }, "DELETE api.ionos.com/containerregistries/registries/r/tokens/t"},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := answer(t, c.routes)
			got, err := c.renew()
			if want := (py.Dict{"access_key": "AK", "secret_key": "SK"}); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, %v", got, err)
			}
			if l := *calls; l[len(l)-1] != c.last {
				t.Errorf("calls %q, want the last one to be %q", l, c.last)
			}
		})
	}

	// the keys of the project of the API are never given to a former bucket
	calls := answer(t, map[string]any{
		"GET api.scaleway.com/iam/v1alpha1/applications": py.Dict{}, "GET api.scaleway.com/account/v3/projects": py.Dict{},
		"POST api.scaleway.com/iam/v1alpha1/api-keys": py.Dict{"access_key": "AK", "secret_key": "SK"},
	})
	if _, err := (scaleway{}).UpdateBucketCredentials(ctx, bucket); err == nil || strings.Contains(strings.Join(*calls, " "), "api-keys") {
		t.Errorf("a key was made without a project: %v, %q", err, *calls)
	}
}

// A bucket which has a user of its own, but no keys, gets its first ones: nothing is deleted.
// Without such a user, the error tells what to do.
func TestFirstKeys(t *testing.T) {
	dnsEnv(t)
	ctx := context.Background()
	str := func(s string) *string { return &s }
	bucket := &models.Bucket{Name: str("data"), Hash: str("x1"), Region: str("ch-gva-2")}
	const hmacKeys = "storage.googleapis.com/storage/v1/projects/proj/hmacKeys"
	token := py.Dict{"access_token": "t", "token_type": "Bearer", "expires_in": 3600}
	for _, c := range []struct {
		name            string
		driver          ProviderDriver
		routes, without map[string]any
	}{
		{"scaleway", scaleway{}, map[string]any{
			"GET api.scaleway.com/iam/v1alpha1/applications": py.Dict{"applications": []any{py.Dict{"name": "data-x1", "id": "app"}}},
			"GET api.scaleway.com/account/v3/projects":       py.Dict{"projects": []any{py.Dict{"name": "data-x1", "id": "project"}}},
			"POST api.scaleway.com/iam/v1alpha1/api-keys":    py.Dict{"access_key": "AK", "secret_key": "SK"},
		}, map[string]any{"GET api.scaleway.com/iam/v1alpha1/applications": py.Dict{}, "GET api.scaleway.com/account/v3/projects": py.Dict{}}},
		{"alibaba", alibaba{}, map[string]any{
			"POST ram.aliyuncs.com/ CreateAccessKey": py.Dict{"AccessKey": py.Dict{"AccessKeyId": "AK", "AccessKeySecret": "SK"}},
		}, nil},
		{"gcp", gcp{}, map[string]any{
			"POST oauth2.googleapis.com/token": token, "GET " + hmacKeys: py.Dict{"items": []any{py.Dict{"serviceAccountEmail": "other@proj.iam.gserviceaccount.com", "accessId": "other"}}},
			"POST " + hmacKeys: py.Dict{"metadata": py.Dict{"accessId": "AK"}, "secret": "SK"},
		}, map[string]any{"POST oauth2.googleapis.com/token": token, "GET " + hmacKeys: py.Dict{}}},
		{"ionos", ionos{}, map[string]any{
			"GET api.ionos.com/cloudapi/v6/um/users":           py.Dict{"items": []any{py.Dict{"id": "u", "properties": py.Dict{"email": "data-x1@example.com"}}}},
			"POST api.ionos.com/cloudapi/v6/um/users/u/s3keys": py.Dict{"id": "AK", "properties": py.Dict{"secretKey": "SK"}},
		}, map[string]any{"GET api.ionos.com/cloudapi/v6/um/users": py.Dict{}}},
		{"exoscale", exoscale{}, map[string]any{
			"GET api-ch-gva-2.exoscale.com/v2/iam-role": py.Dict{"iam-roles": []any{py.Dict{"id": "role", "name": "data-x1"}}},
			"POST api-ch-gva-2.exoscale.com/v2/api-key": py.Dict{"key": "AK", "secret": "SK"},
		}, map[string]any{"GET api-ch-gva-2.exoscale.com/v2/iam-role": py.Dict{}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := answer(t, c.routes)
			got, err := c.driver.UpdateBucketCredentials(ctx, bucket)
			if err != nil || got["access_key"] != "AK" || got["secret_key"] != "SK" {
				t.Errorf("got %v, %v", got, err)
			}
			if strings.Contains(strings.Join(*calls, " "), "DELETE") || strings.Contains(strings.Join(*calls, " "), "DeleteAccessKey") {
				t.Errorf("a key was deleted: %q", *calls)
			}
			answer(t, c.without)
			_, err = c.driver.UpdateBucketCredentials(ctx, bucket)
			if e, ok := errs.As(err); !ok || e.I18n != "no_dedicated_credentials" {
				t.Errorf("without its user: %v", err)
			}
		})
	}

	actions, _ := awsServer(t, "")
	if got, err := (amazon{}).UpdateBucketCredentials(ctx, bucket); err != nil || got["access_key"] != "AK" || strings.Join(*actions, " ") != "CreateAccessKey" {
		t.Errorf("aws: %v, %v, %q", got, err, *actions)
	}
}

func TestVirtualMachines(t *testing.T) {
	cloudEnv(t)
	ctx := context.Background()
	for _, c := range []struct {
		driver, region, zone string
		routes               map[string]any
		id, state, last      string
	}{
		{"AlibabaDriver", "eu-central-1", "a", map[string]any{
			"POST ecs.eu-central-1.aliyuncs.com/ DescribeInstances": py.Dict{"Instances": py.Dict{"Instance": []any{py.Dict{"InstanceId": "i-1", "Status": "Running"}}}},
			"POST ecs.eu-central-1.aliyuncs.com/ StopInstance":      py.Dict{},
		}, "i-1", "running", "POST ecs.eu-central-1.aliyuncs.com/ StopInstance"},
		{"AzureDriver", "francecentral", "1", map[string]any{
			azureToken: py.Dict{"access_token": "t"},
			"GET " + azureRG + "Microsoft.Compute/virtualMachines/web-x1":             py.Dict{"properties": py.Dict{"instanceView": py.Dict{"statuses": []any{py.Dict{"code": "ProvisioningState/succeeded"}, py.Dict{"code": "PowerState/deallocated"}}}}},
			"POST " + azureRG + "Microsoft.Compute/virtualMachines/web-x1/deallocate": py.Dict{},
		}, "/subscriptions/sub/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/web-x1", "stopped", "POST " + azureRG + "Microsoft.Compute/virtualMachines/web-x1/deallocate"},
		{"IonosDriver", "de-fra", "1", map[string]any{
			"GET api.ionos.com/cloudapi/v6/datacenters":                    py.Dict{"items": []any{py.Dict{"id": "dc", "properties": py.Dict{"name": "web-x1"}}}},
			"GET api.ionos.com/cloudapi/v6/datacenters/dc/servers":         py.Dict{"items": []any{py.Dict{"id": "s", "properties": py.Dict{"name": "web-x1", "vmState": "SHUTOFF"}}}},
			"POST api.ionos.com/cloudapi/v6/datacenters/dc/servers/s/stop": py.Dict{},
		}, "datacenters/dc/servers/s", "stopped", "POST api.ionos.com/cloudapi/v6/datacenters/dc/servers/s/stop"},
		{"ExoscaleDriver", "ch-gva-2", "1", map[string]any{
			"GET api-ch-gva-2.exoscale.com/v2/instance":        py.Dict{"instances": []any{py.Dict{"id": "i", "name": "web-x1", "state": "running"}}},
			"PUT api-ch-gva-2.exoscale.com/v2/instance/i:stop": py.Dict{},
		}, "i", "running", "PUT api-ch-gva-2.exoscale.com/v2/instance/i:stop"},
		{"ProxmoxDriver", "paris", "pve1", map[string]any{
			"GET pve:8006/api2/json/cluster/resources":                    py.Dict{"data": []any{py.Dict{"type": "qemu", "name": "web-x1", "node": "pve2", "vmid": 104, "status": "running"}}},
			"POST pve:8006/api2/json/nodes/pve2/qemu/104/status/shutdown": py.Dict{},
		}, "pve2/qemu/104", "running", "POST pve:8006/api2/json/nodes/pve2/qemu/104/status/shutdown"},
	} {
		t.Run(c.driver, func(t *testing.T) {
			calls := answer(t, c.routes)
			d, err := ByName(c.driver)
			if err != nil {
				t.Fatal(err)
			}
			vm, err := d.GetVirtualMachine(ctx, c.region, c.zone, "web-x1")
			if err != nil || vm["id"] != c.id || d.GetServerState(vm) != c.state {
				t.Fatalf("got %v (%s), %v", vm, d.GetServerState(vm), err)
			}
			if err := d.UpdateVirtualMachineStatus(ctx, c.region, c.zone, vm["id"], "poweroff"); err != nil {
				t.Error(err)
			}
			if l := *calls; l[len(l)-1] != c.last {
				t.Errorf("calls %q, want the last one to be %q", l, c.last)
			}
		})
	}
	calls := answer(t, nil)
	if _, err := (alibaba{}).GetVirtualMachine(ctx, "evil.com/", "a", "web-x1"); err == nil || len(*calls) > 0 {
		t.Errorf("the key was sent elsewhere: %q", *calls)
	}
	if _, err := (exoscale{}).GetVirtualMachine(ctx, "evil.com/", "1", "web-x1"); err == nil || len(*calls) > 0 {
		t.Errorf("the key was sent elsewhere: %q", *calls)
	}
}

// The example of the documentation of the signature ACS3-HMAC-SHA256.
func TestAlibabaSign(t *testing.T) {
	h := alibabaSign("YourAccessKeyId", "YourAccessKeySecret", "ecs.cn-shanghai.aliyuncs.com", "2014-05-26", "RunInstances",
		"ImageId=win2019_1809_x64_dtc_zh-cn_40G_alibase_20230811.vhd&RegionId=cn-shanghai", "3156853299f313e23d1673dc12e1703d", time.Date(2023, 10, 26, 10, 22, 32, 0, time.UTC))
	if want := "06563a9e1b43f5dfe96b81484da74bceab24a1d853912eee15083a6f0f3283c0"; !strings.HasSuffix(h["Authorization"], "Signature="+want) {
		t.Errorf("got %s", h["Authorization"])
	}
}

func TestConfiguredPlugins(t *testing.T) {
	cloudEnv(t)
	plugins, err := configuredPlugins()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int{}
	for _, p := range plugins {
		names[p.name]++
	}
	for _, p := range []string{"scaleway", "aws", "gcp", "openstack", "ovh", "cloudflare", "alicloud", "azure-native", "ionoscloud", "exoscale", "proxmoxve"} {
		if names[p] != 1 {
			t.Errorf("%s is there %d times", p, names[p])
		}
	}
	if got, want := strings.Join(scalewayPlugin.installArgs(), " "), "plugin install resource scaleway 1.65.0 --exact --server github://api.github.com/pulumiverse"; got != want {
		t.Errorf("got %s", got)
	}
}
