package drivers

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() { Register("GcpDriver", func() ProviderDriver { return gcp{} }) }

type gcp struct{}

// CreateDNSRecords does nothing: a machine never has a record in a zone of GCP.
func (gcp) CreateDNSRecords(context.Context, string, py.Dict, any, string) (any, error) {
	return nil, nil
}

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
	token, err := g.registryAccess(ctx, name, region, registryType)
	if err != nil {
		return nil, err
	}
	endpoint, err := output(out, "endpoint")
	return py.Dict{"endpoint": endpoint, "access_key": token, "status": "active"}, err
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
	token, err := g.accessToken(ctx, g.saEmail(util.Rehash(py.Val(r.Name), r.Hash)))
	return py.Dict{"access_key": token}, err
}

func (d gcp) DeleteRegistry(ctx context.Context, r *models.Registry, email string) error {
	return d.deleteWithAccount(ctx, util.Rehash(py.Val(r.Name), r.Hash), email)
}

// The custom records have a stack each, named after their full name.

func (gcp) CreateCustomDNSRecord(ctx context.Context, name, zone, recordType string, ttl, data any) (any, error) {
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	z, err := g.call(ctx, http.MethodGet, g.managedZone(zone), nil, nil)
	if err != nil {
		return nil, err
	}
	domain := py.AsStr(z["dnsName"])
	if domain == "" {
		return nil, errNoZone(zone)
	}
	project, err := projectFromEnv("PULUMI_GCP_PROJECT_NAME")
	if err != nil {
		return nil, err
	}
	config, err := gcpSettings()
	if err != nil {
		return nil, err
	}
	_, err = stackRun{stack: name + "." + domain[:len(domain)-1], project: project, config: config, preview: true, program: func(p *pulumi.Context) error {
		var z struct {
			DNSName string `pulumi:"dnsName"`
		}
		if err := gcpPlugin.invoke(p, "gcp:dns/getManagedZone:getManagedZone", struct {
			Name    string `pulumi:"name"`
			Project string `pulumi:"project"`
		}{zone, g.project}, &z); err != nil {
			return err
		}
		fqdn := name + "." + z.DNSName
		var r struct {
			pulumi.CustomResourceState
			Project pulumi.StringOutput `pulumi:"project"`
		}
		in := fields(map[string]pulumi.Input{
			"name": pulumi.String(fqdn), "managedZone": pulumi.String(zone), "type": pulumi.String(recordType), "ttl": input(ttl), "rrdatas": pulumi.Array{input(data)},
		})
		if err := gcpPlugin.register(p, "gcp:dns/recordSet:RecordSet", fqdn, in, &r); err != nil {
			return err
		}
		p.Export("record", exported(in, r.URN(), r.ID(), pulumi.Map{"managed_zone": pulumi.String(zone), "project": r.Project}, "managedZone"))
		return nil
	}}.up(ctx)
	if err != nil {
		return nil, err
	}
	return customRecord(name, zone, recordType, ttl, data), nil
}

func (gcp) DeleteDNSRecords(ctx context.Context, id any, name, zone string) (any, error) {
	project, err := projectFromEnv("PULUMI_GCP_PROJECT_NAME")
	if err != nil {
		return nil, err
	}
	config, err := gcpSettings()
	if err != nil {
		return nil, err
	}
	if err := (stackRun{stack: name, project: project, config: config}).destroy(ctx, true); err != nil {
		return nil, err
	}
	return deletedRecord(id, name, zone), nil
}

func (gcp) ListDNSRecords(ctx context.Context) ([]any, error) {
	zones, err := ProviderDNSZones("gcp")
	if err != nil {
		return nil, err
	}
	g, err := newGCP(ctx)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, z := range zones {
		id, zone := 0, py.Str(z)
		if err := g.each(ctx, g.managedZone(zone)+"/rrsets", nil, "rrsets", func(r py.Dict) bool {
			id++
			out = append(out, py.Dict{"id": id, "zone": zone, "record": strings.TrimSuffix(py.AsStr(r["name"]), "."), "type": r["type"], "ttl": r["ttl"], "data": r["rrdatas"]})
			return true
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}
