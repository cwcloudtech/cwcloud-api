package drivers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

const scalewayAPI = "https://api.scaleway.com"

func init() { Register("ScalewayDriver", func() ProviderDriver { return scaleway{} }) }

type scaleway struct{}

// transport is replaced by the tests.
var transport http.RoundTripper = http.DefaultTransport

func httpClient() *http.Client {
	return &http.Client{Transport: transport, Timeout: time.Duration(config.HTTPTimeout) * time.Second}
}

// call is a request to the REST API. The status is left to the caller.
func (scaleway) call(ctx context.Context, method, path string, body any) (status int, answer []byte, err error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, scalewayAPI+path, r)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("X-Auth-Token", os.Getenv("SCW_SECRET_KEY"))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := httpClient().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	answer, err = io.ReadAll(res.Body)
	return res.StatusCode, answer, err
}

// list is the objects under the key of an answer.
func (s scaleway) list(ctx context.Context, path, key string) ([]py.Dict, error) {
	_, b, err := s.call(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	v, err := py.Decode(b)
	if err != nil {
		return nil, err
	}
	return Items(py.AsDict(v), key)
}

func scalewaySettings() []setting {
	return []setting{fromEnv("scaleway:accessKey", "SCW_ACCESS_KEY"), fromEnv("scaleway:secretKey", "SCW_SECRET_KEY"), fromEnv("scaleway:projectId", "SCW_PROJECT_ID")}
}

func (s scaleway) CreateDNSRecords(ctx context.Context, name string, environment py.Dict, ip any, zone string) (any, error) {
	path, err := Get(environment, "path")
	if err != nil {
		return nil, err
	}
	zones, err := s.list(ctx, "/domain/v2beta1/domains/"+url.PathEscape(zone)+"/dns-zones", "dns_zones")
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(zones, func(z py.Dict) bool { return z["subdomain"] == path }) {
		if _, _, err := s.call(ctx, http.MethodPost, "/domain/v2beta1/dns-zones", py.Dict{
			"domain": zone, "subdomain": path, "project_id": os.Getenv("SCW_PROJECT_ID"),
		}); err != nil {
			return nil, err
		}
	}
	return nil, eachRecord(ctx, name, environment, ip, zone, scalewayRecord)
}

// changeRecords updates a zone inside a stack without any resource. As before, a
// refusal of the API isn't an error.
func (s scaleway) changeRecords(ctx context.Context, stack, zone string, change py.Dict, outputs pulumi.Map) error {
	_, err := stackRun{stack: stack, project: "dns-records", program: func(p *pulumi.Context) error {
		status, _, err := s.call(ctx, http.MethodPatch, "/domain/v2beta1/dns-zones/"+url.PathEscape(zone)+"/records", py.Dict{"changes": []any{change}})
		if err != nil {
			return err
		}
		if !py.IsResponseOK(status) {
			logger.Warnf(ctx, "[ScalewayDriver] the update of the DNS zone %s was refused, status = %d", zone, status)
		}
		for k, v := range outputs {
			p.Export(k, v)
		}
		return nil
	}}.up(ctx)
	return err
}

func (s scaleway) CreateCustomDNSRecord(ctx context.Context, name, zone, recordType string, ttl, data any) (any, error) {
	out := customRecord(name, zone, recordType, ttl, data)
	outputs := pulumi.Map{}
	for k, v := range out {
		outputs[k] = pulumi.Any(v)
	}
	err := s.changeRecords(ctx, "scw-create-"+name+"-"+zone, zone, py.Dict{"add": py.Dict{"records": []any{
		py.Dict{"name": name, "ttl": ttl, "type": recordType, "data": data, "priority": 0},
	}}}, outputs)
	return out, err
}

func (s scaleway) ListDNSRecords(ctx context.Context) ([]any, error) {
	domains, err := s.list(ctx, "/domain/v2beta1/domains", "domains")
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, d := range domains {
		zone := py.Str(d["domain"])
		records, err := s.list(ctx, "/domain/v2beta1/dns-zones/"+url.PathEscape(zone)+"/records", "records")
		if err != nil {
			return nil, err
		}
		for _, r := range records {
			out = append(out, py.Dict{"id": r["id"], "zone": zone, "record": r["name"], "ttl": r["ttl"], "type": r["type"], "data": r["data"]})
		}
	}
	return out, nil
}

func (s scaleway) DeleteDNSRecords(ctx context.Context, id any, name, zone string) (any, error) {
	err := s.changeRecords(ctx, py.Str(id)+"-"+name, zone, py.Dict{"delete": py.Dict{"id": id}}, nil)
	return deletedRecord(id, name, zone), err
}

func (scaleway) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		regionZone := pulumi.String(region + "-" + zone)
		var ip struct {
			pulumi.CustomResourceState
			Address pulumi.StringOutput `pulumi:"address"`
		}
		if err := scalewayPlugin.register(p, "scaleway:index/instanceIp:InstanceIp", "publicIp", pulumi.Map{"zone": regionZone}, &ip); err != nil {
			return err
		}
		if err := scalewayPlugin.register(p, "scaleway:index/instanceServer:InstanceServer", name, pulumi.Map{
			"type": pulumi.String(instanceType), "image": pulumi.String(image), "name": pulumi.String(name), "ipId": ip.ID(), "zone": regionZone,
			"userData": pulumi.Map{"cloud-init": script},
		}, nil); err != nil {
			return err
		}
		if py.IsTrue(generateDNS) {
			if err := machineRecords(ctx, p, name, environment, ip.Address, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", ip.Address)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = append(scalewaySettings(), cloudflareSetting()...)
	return ipOf(run.up(ctx))
}

// ipOf is the answer of the creation of a machine.
func ipOf(out py.Dict, err error) (py.Dict, error) {
	if err != nil {
		return nil, err
	}
	ip, err := output(out, "public_ip")
	return py.Dict{"ip": ip}, err
}

// The attributes read by the former refreshes (public_ip of a server, type of a bucket
// or of a registry) don't exist in the version of the provider in use: they have always
// failed before changing anything. They keep failing, but without running their stack:
// importing a machine again, or applying a program without its resources, would be
// destructive.
var errRefresh = errors.New("the refresh isn't supported by the scaleway provider")

func (scaleway) RefreshInstance(context.Context, string, py.Dict, string, string) (py.Dict, error) {
	return nil, errRefresh
}

func (scaleway) RefreshBucket(ctx context.Context, _, _ string) (py.Dict, error) {
	logger.Warnf(ctx, "[Scaleway][refresh_bucket] unexpected error: %v", errRefresh)
	return py.Dict{"error": errRefresh.Error()}, nil
}

func (scaleway) RefreshRegistry(ctx context.Context, _, _ string) (py.Dict, error) {
	logger.Warnf(ctx, "[Scaleway][refresh_registry] unexpected error: %v", errRefresh)
	return py.Dict{"error": errRefresh.Error()}, nil
}

func (scaleway) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{"stopped": "stopped", "rebooting": "rebooting", "starting": "starting", "stopping": "stopping", "running": "running"}, server)
}

func (s scaleway) GetVirtualMachine(ctx context.Context, region, zone, name string) (py.Dict, error) {
	servers, err := s.list(ctx, "/instance/v1/zones/"+url.PathEscape(region+"-"+zone)+"/servers?name="+url.QueryEscape(name), "servers")
	if err != nil || len(servers) == 0 {
		return nil, err
	}
	return servers[0], nil
}

func (s scaleway) UpdateVirtualMachineStatus(ctx context.Context, region, zone string, id any, action string) error {
	path := "/instance/v1/zones/" + url.PathEscape(region+"-"+zone) + "/servers/" + url.PathEscape(py.Str(id)) + "/action"
	status, body, err := s.call(ctx, http.MethodPost, path, py.Dict{"action": action})
	if err != nil {
		return err
	}
	logger.Infof(ctx, "[ScalewayDriver][update_virtual_machine_status] Updating instance %s status with action %s, and url %s, response status: %d", py.Str(id), action, scalewayAPI+path, status)
	if status == http.StatusNotFound {
		return errs.New(status, "instance_not_found", "resource %s not found.", py.Str(id))
	}
	if !py.IsResponseOK(status) {
		message := fmt.Sprintf("error while updating instance status, code: %d, response: %s", status, body)
		logger.Errorf(ctx, "[ScalewayDriver][update_virtual_machine_status] %s", message)
		return errs.New(status, "update_instance_status_failed", message)
	}
	return nil
}

// endpointOnly is the answer of a creation without credentials.
func endpointOnly(out py.Dict, err error) (py.Dict, error) {
	if err != nil {
		return nil, err
	}
	endpoint, err := output(out, "endpoint")
	return py.Dict{"endpoint": endpoint, "access_key": nil, "secret_key": nil, "status": "active"}, err
}

func noCredentials() py.Dict { return py.Dict{"access_key": nil, "secret_key": nil} }

type withEndpoint struct {
	pulumi.CustomResourceState
	Endpoint pulumi.StringOutput `pulumi:"endpoint"`
}

func (scaleway) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	return endpointOnly(userStack(name, email, func(p *pulumi.Context) error {
		var b withEndpoint
		if err := scalewayPlugin.register(p, "scaleway:index/objectBucket:ObjectBucket", name, pulumi.Map{
			"acl": pulumi.String(bucketType), "name": pulumi.String(name), "region": pulumi.String(region),
		}, &b); err != nil {
			return err
		}
		p.Export("endpoint", b.Endpoint)
		return nil
	}, scalewaySettings()...).up(ctx))
}

func (scaleway) UpdateBucketCredentials(context.Context, *models.Bucket) (py.Dict, error) {
	return noCredentials(), nil
}

func (scaleway) DeleteBucket(ctx context.Context, b *models.Bucket, email string) error {
	return DestroyStack(ctx, util.Rehash(py.Val(b.Name), b.Hash), email)
}

func (scaleway) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	return endpointOnly(userStack(name, email, func(p *pulumi.Context) error {
		var r withEndpoint
		if err := scalewayPlugin.register(p, "scaleway:index/registryNamespace:RegistryNamespace", name, pulumi.Map{
			"name": pulumi.String(name), "region": pulumi.String(region), "isPublic": pulumi.Bool(registryType != "private"),
		}, &r); err != nil {
			return err
		}
		p.Export("endpoint", r.Endpoint)
		return nil
	}, scalewaySettings()...).up(ctx))
}

func (scaleway) UpdateRegistryCredentials(context.Context, *models.Registry) (py.Dict, error) {
	return noCredentials(), nil
}

func (scaleway) DeleteRegistry(ctx context.Context, r *models.Registry, email string) error {
	return DestroyStack(ctx, util.Rehash(py.Val(r.Name), r.Hash), email)
}

func (scaleway) CloudInitScript() string { return "cloud-init.yml" }
