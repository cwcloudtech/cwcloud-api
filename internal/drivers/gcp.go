package drivers

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() { Register("GcpDriver", func() ProviderDriver { return gcp{} }) }

type gcp struct{ managedDNS[cloudDNS] }

func gcpSettings(more ...setting) ([]setting, error) {
	credentials, err := gcpCredentials()
	return append([]setting{fromEnv("gcp:project", "GCP_PROJECT_ID"), value("gcp:credentials", credentials)}, more...), err
}

// gcpLabels are the outputs that the provider declares as secrets on the resources with labels.
var gcpLabels = pulumi.AdditionalSecretOutputs([]string{"pulumiLabels", "effectiveLabels"})

func (gcp) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	project := gcpProject()
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		tags, err := firewallTags()
		if err != nil {
			return err
		}
		var address struct {
			pulumi.CustomResourceState
			Address pulumi.StringOutput `pulumi:"address"`
		}
		if err := gcpPlugin.register(p, "gcp:compute/address:Address", "external-ip", pulumi.Map{"addressType": pulumi.String("EXTERNAL"), "region": pulumi.String(region)}, &address, gcpLabels); err != nil {
			return err
		}
		var network pulumi.Input
		if v, ok := os.LookupEnv("GCP_NETWORK"); ok {
			network = pulumi.String(v)
		}
		var firewall struct {
			pulumi.CustomResourceState
			Network pulumi.StringOutput `pulumi:"network"`
		}
		if err := gcpPlugin.register(p, "gcp:compute/firewall:Firewall", "cwc-firewall", fields(map[string]pulumi.Input{
			"project": pulumi.String(project), "network": network, "sourceTags": pulumi.Any(tags),
			"allows": pulumi.Array{pulumi.Map{"protocol": pulumi.String("tcp"), "ports": pulumi.ToStringArray([]string{"22", "80", "443"})}},
		}), &firewall); err != nil {
			return err
		}
		if !strings.HasPrefix(image, "projects/") {
			image = "projects/" + project + "/global/images/" + image
		}
		logger.Debugf(ctx, "[GcpDriver][create_instance] hashed_instance_name = %s, link_ami_image = %s", name, image)
		var instance struct {
			pulumi.CustomResourceState
			Interfaces pulumi.ArrayOutput `pulumi:"networkInterfaces"`
		}
		if err := gcpPlugin.register(p, "gcp:compute/instance:Instance", name, pulumi.Map{
			"name": pulumi.String(name), "tags": pulumi.Any(tags), "project": pulumi.String(project), "machineType": pulumi.String(instanceType), "zone": pulumi.String(region + "-" + zone),
			"bootDisk":              pulumi.Map{"initializeParams": pulumi.Map{"type": pulumi.String("pd-standard"), "size": pulumi.Int(50), "image": pulumi.String(image)}},
			"networkInterfaces":     pulumi.Array{pulumi.Map{"network": firewall.Network, "accessConfigs": pulumi.Array{pulumi.Map{"natIp": address.Address}}}},
			"serviceAccount":        pulumi.Map{"scopes": pulumi.ToStringArray([]string{gcpScope})},
			"metadataStartupScript": script,
		}, &instance, gcpLabels); err != nil {
			return err
		}
		ip := instance.Interfaces.ApplyT(natIP).(pulumi.StringOutput)
		p.Export("public_ip", ip)
		if py.IsTrue(generateDNS) {
			return machineRecords(ctx, p, name, environment, ip, rootDNSZone)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if run.config, err = gcpSettings(append([]setting{value("gcp:region", region)}, cloudflareSetting()...)...); err != nil {
		return nil, err
	}
	return ipOf(run.up(ctx))
}

// natIP is the public address of the first interface of a machine.
func natIP(interfaces []any) (string, error) {
	for _, i := range interfaces {
		for _, c := range py.AsList(py.AsDict(i)["accessConfigs"]) {
			return py.AsStr(py.AsDict(c)["natIp"]), nil
		}
		break
	}
	return "", errNoOutput
}

func (gcp) CloudInitScript() string { return "cloud-init.sh" }

func (gcp) RefreshInstance(context.Context, string, py.Dict, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (gcp) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	config, err := gcpSettings(value("gcp:zone", region))
	if err != nil {
		return nil, err
	}
	out, err := userStack(name, email, func(p *pulumi.Context) error {
		var b struct {
			pulumi.CustomResourceState
			SelfLink pulumi.StringOutput `pulumi:"selfLink"`
		}
		if err := gcpPlugin.register(p, "gcp:storage/bucket:Bucket", name, pulumi.Map{"name": pulumi.String(name), "location": pulumi.String(region)}, &b, gcpLabels); err != nil {
			return err
		}
		p.Export("endpoint", b.SelfLink)
		return nil
	}, config...).up(ctx)
	if err != nil {
		logger.Errorf(ctx, "[GcpDriver][create_bucket] unexpected exception : e = %v", err)
		return nil, err
	}
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	key, secret, account, err := g.bucketAccess(ctx, name, bucketType)
	if err != nil {
		return nil, err
	}
	endpoint, err := output(out, "endpoint")
	return py.Dict{"endpoint": endpoint, "user_id": account, "access_key": key, "secret_key": secret, "status": "active"}, err
}

func (gcp) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	config, err := gcpSettings(value("gcp:zone", region))
	if err != nil {
		return nil, err
	}
	out, err := userStack(name, email, func(p *pulumi.Context) error {
		if err := gcpPlugin.register(p, "gcp:artifactregistry/repository:Repository", name, pulumi.Map{
			"description": pulumi.String("Docker repository"), "format": pulumi.String("DOCKER"), "location": pulumi.String(region), "repositoryId": pulumi.String(name),
		}, nil, gcpLabels); err != nil {
			return err
		}
		p.Export("endpoint", pulumi.String(region+"-docker.pkg.dev/"+gcpProject()+"/"+name))
		return nil
	}, config...).up(ctx)
	if err != nil {
		return nil, err
	}
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	res, err := g.registryAccess(ctx, name, region, registryType)
	if err != nil {
		return nil, err
	}
	res["status"] = "active"
	res["endpoint"], err = output(out, "endpoint")
	return res, err
}

func (gcp) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{
		"running": "running", "stopping": "stopped", "stopped": "stopped", "terminated": "deleted", "provisioning": "starting",
		"staging": "starting", "repairing": "running", "suspending": "stopped", "suspended": "stopped",
	}, server)
}

func (gcp) GetVirtualMachine(ctx context.Context, region, zone, name string) (py.Dict, error) {
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	zone = region + "-" + zone
	// the last machine whose name starts with this one
	if err := g.each(ctx, g.instances(zone, ""), url.Values{"filter": {"name = " + name + "*"}}, "items", func(i py.Dict) bool {
		name = py.AsStr(i["name"])
		return true
	}); err != nil {
		return nil, err
	}
	i, err := g.call(ctx, http.MethodGet, g.instances(zone, "/"+url.PathEscape(name)), nil, nil)
	if err != nil || py.IsEmpty(i["name"]) {
		return nil, err
	}
	server := py.Dict{"id": i["id"], "state": i["status"]}
	if n, err := strconv.ParseUint(py.Str(i["id"]), 10, 64); err == nil { // a 64 bits integer is a string in JSON
		server["id"] = n
	}
	return server, nil
}

func (gcp) UpdateVirtualMachineStatus(ctx context.Context, region, zone string, id any, action string) error {
	g, err := newGCP(ctx)
	if err != nil {
		return err
	}
	zone = region + "-" + zone
	logger.Infof(ctx, "[GcpDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	i, err := g.call(ctx, http.MethodGet, g.instances(zone, "/"+url.PathEscape(py.Str(id))), nil, nil)
	if err != nil {
		return err
	}
	verb, ok := map[string]string{"poweroff": "stop", "reboot": "reset", "poweron": "start"}[action]
	if !ok {
		return nil
	}
	_, err = g.call(ctx, http.MethodPost, g.instances(zone, "/"+url.PathEscape(py.AsStr(i["name"]))+"/"+verb), nil, nil)
	return err
}

func (gcp) RefreshBucket(ctx context.Context, email, name string) (py.Dict, error) {
	logger.Infof(ctx, "[gcpDriver][refresh_bucket] user_email = %s, hashed_bucket_name = %s", email, name)
	return py.Dict{}, nil
}

func (gcp) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	key, secret, err := g.renewKey(ctx, util.Rehash(py.Val(b.Name), b.Hash))
	if err != nil {
		return nil, err
	}
	return py.Dict{"access_key": key, "secret_key": secret}, nil
}

// deleteWithAccount deletes the stack of a bucket or of a registry, and its service account.
func (gcp) deleteWithAccount(ctx context.Context, name, email string) error {
	if err := DestroyStack(ctx, name, email); err != nil {
		return err
	}
	g, err := newGCP(ctx)
	if err != nil {
		return err
	}
	return g.deleteServiceAccount(ctx, name)
}

func (d gcp) DeleteBucket(ctx context.Context, b *models.Bucket, email string) error {
	return d.deleteWithAccount(ctx, util.Rehash(py.Val(b.Name), b.Hash), email)
}

func (gcp) RefreshRegistry(ctx context.Context, email, name string) (py.Dict, error) {
	logger.Infof(ctx, "[GcpDriver][refresh_registry] user_email = %s, hashed_registry_name = %s", email, name)
	return py.Dict{}, nil
}

func (gcp) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	return g.renewRegistryKey(ctx, registryName(r), py.Val(r.Region))
}

func (d gcp) DeleteRegistry(ctx context.Context, r *models.Registry, email string) error {
	return d.deleteWithAccount(ctx, util.Rehash(py.Val(r.Name), r.Hash), email)
}

// cloudDNS is the DNS of GCP.
type cloudDNS struct{}

func (cloudDNS) traits() dnsTraits {
	return dnsTraits{provider: "gcp", plugin: gcpPlugin, project: "PULUMI_GCP_PROJECT_NAME", sets: true, legacy: true}
}

func (cloudDNS) settings() ([]setting, error) { return gcpSettings() }

// zone finds a managed zone: the configuration gives its name, or its domain (the names
// can't have dots).
func (cloudDNS) zone(ctx context.Context, name string) (z dnsZone, err error) {
	g, err := newGCP(ctx)
	if err != nil {
		return z, err
	}
	found := func(d py.Dict) dnsZone {
		return dnsZone{name, strings.TrimSuffix(py.AsStr(d["dnsName"]), "."), py.AsStr(d["name"])}
	}
	if !strings.Contains(name, ".") {
		d, err := g.call(ctx, http.MethodGet, g.managedZone(name), nil, nil)
		if err != nil {
			return z, err
		}
		z = found(d)
		z.id = name
	} else if err := g.each(ctx, strings.TrimSuffix(g.managedZone(""), "/"), url.Values{"dnsName": {strings.TrimSuffix(name, ".") + "."}}, "managedZones", func(d py.Dict) bool {
		public := d["visibility"] != "private" // the public one first
		if public || z.id == "" {
			z = found(d)
		}
		return !public
	}); err != nil {
		return z, err
	}
	if z.domain == "" {
		return z, errNoZone(name)
	}
	return z, nil
}

func (cloudDNS) records(ctx context.Context, z dnsZone) ([]dnsRecord, error) {
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	var out []dnsRecord
	err = g.each(ctx, g.managedZone(z.id)+"/rrsets", nil, "rrsets", func(d py.Dict) bool {
		data := py.AsList(d["rrdatas"])
		if data == nil { // a routing policy has no data of its own
			data = []any{}
		}
		r := dnsRecord{name: strings.TrimSuffix(py.AsStr(d["name"]), "."), kind: py.AsStr(d["type"]), ttl: d["ttl"], data: data}
		r.id = recordID(z.name, r.kind, r.name)
		out = append(out, r)
		return true
	})
	return out, err
}

// resource: the names end with a dot in the values, and the texts have quotes.
func (cloudDNS) resource(z dnsZone, r dnsRecord) (string, pulumi.Map, error) {
	value := input(r.data)
	if s, ok := r.data.(string); ok {
		switch r.kind {
		case "CNAME", "NS", "DNAME", "MX", "SRV", "PTR":
			value = pulumi.String(strings.TrimSuffix(s, ".") + ".")
		case "TXT":
			value = pulumi.String(quotedTXT(s))
		}
	}
	return "gcp:dns/recordSet:RecordSet", fields(map[string]pulumi.Input{
		"name": pulumi.String(r.name + "."), "managedZone": pulumi.String(z.id), "type": pulumi.String(r.kind), "ttl": input(r.ttl), "rrdatas": pulumi.Array{value},
	}), nil
}

func (cloudDNS) remove(ctx context.Context, z dnsZone, r dnsRecord) error {
	g, err := newGCP(ctx)
	if err != nil {
		return err
	}
	_, err = g.call(ctx, http.MethodDelete, g.managedZone(z.id)+"/rrsets/"+url.PathEscape(r.name+".")+"/"+url.PathEscape(r.kind), nil, nil)
	return err
}

// bucketStore: the endpoint is the one of the JSON API, and the keys are those of S3.
func (gcp) bucketStore(b *models.Bucket) (store, error) {
	name := (*b.Endpoint)[strings.LastIndexByte(*b.Endpoint, '/')+1:]
	return newS3(b, "storage.googleapis.com", name, py.Val(b.Region), true, minio.BucketLookupPath)
}
