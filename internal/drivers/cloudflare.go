package drivers

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

func init() { Register("CloudflareDriver", func() ProviderDriver { return cloudflare{} }) }

// cloudflare only has DNS zones.
type cloudflare struct{ managedDNS[cloudflareDNS] }

// CreateDNSRecords keeps the records that the stacks in production have.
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

const cloudflareAPI = "https://api.cloudflare.com/client/v4/zones"

// cloudflareDNS is the DNS of Cloudflare.
type cloudflareDNS struct{}

func (cloudflareDNS) traits() dnsTraits {
	return dnsTraits{provider: "cloudflare", plugin: cloudflarePlugin}
}

func (cloudflareDNS) settings() ([]setting, error) {
	token, err := projectFromEnv("CLOUDFLARE_API_TOKEN")
	return []setting{value("cloudflare:apiToken", token)}, err
}

func cloudflareREST(ctx context.Context, method, path string, query url.Values) (py.Dict, error) {
	token, err := projectFromEnv("CLOUDFLARE_API_TOKEN")
	if err != nil {
		return nil, err
	}
	address := cloudflareAPI + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	return rest(ctx, "cloudflare", method, address, map[string]string{"Authorization": "Bearer " + token}, nil)
}

// zone is the zone_id of the configuration, or the id of the zone which has this name.
func (cloudflareDNS) zone(ctx context.Context, name string) (dnsZone, error) {
	id, err := ZoneID(name)
	if err != nil {
		return dnsZone{}, err
	}
	if py.IsEmpty(id) {
		res, err := cloudflareREST(ctx, http.MethodGet, "", url.Values{"name": {name}})
		if err != nil {
			return dnsZone{}, err
		}
		if id = firstItem(res["result"])["id"]; py.IsEmpty(id) {
			return dnsZone{}, errNoZone(name)
		}
	}
	return dnsZone{name, name, py.Str(id)}, nil
}

func (cloudflareDNS) records(ctx context.Context, z dnsZone) ([]dnsRecord, error) {
	var out []dnsRecord
	for page := 1; ; page++ {
		res, err := cloudflareREST(ctx, http.MethodGet, "/"+url.PathEscape(z.id)+"/dns_records", url.Values{"page": {strconv.Itoa(page)}, "per_page": {"100"}})
		if err != nil {
			return nil, err
		}
		items := py.AsList(res["result"])
		for _, i := range items {
			d := py.AsDict(i)
			kind := py.AsStr(d["type"])
			out = append(out, dnsRecord{id: py.AsStr(d["id"]), name: py.AsStr(d["name"]), kind: kind, ttl: d["ttl"], data: joinPriority(kind, d["priority"], d["content"], "MX")})
		}
		if total, _ := strconv.Atoi(py.Str(at(res, "result_info", "total_pages"))); len(items) == 0 || page >= total {
			return out, nil
		}
	}
}

func (cloudflareDNS) resource(z dnsZone, r dnsRecord) (string, pulumi.Map, error) {
	return "cloudflare:index/record:Record", fields(map[string]pulumi.Input{
		"zoneId": pulumi.String(z.id), "name": pulumi.String(r.name), "type": pulumi.String(r.kind), "ttl": input(r.ttl), "content": input(r.data),
	}), nil
}

func (cloudflareDNS) remove(ctx context.Context, z dnsZone, r dnsRecord) error {
	_, err := cloudflareREST(ctx, http.MethodDelete, "/"+url.PathEscape(z.id)+"/dns_records/"+url.PathEscape(r.id), nil)
	return err
}
