package drivers

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/ovh/go-ovh/ovh"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() {
	Register("OvhDriver", func() ProviderDriver { return ovhcloud{} })
	// the addresses used until now: a filter of the outgoing traffic may not allow the
	// newer ones of the module
	ovh.Endpoints["ovh-eu"] = "https://eu.api.ovh.com/1.0"
	ovh.Endpoints["ovh-ca"] = "https://ca.api.ovh.com/1.0"
}

type ovhcloud struct{}

func (ovhcloud) client() (*ovh.Client, error) {
	c, err := ovh.NewClient(os.Getenv("OVH_ENDPOINT"), os.Getenv("OVH_APPLICATION_KEY"), os.Getenv("OVH_APPLICATION_SECRET"), os.Getenv("OVH_CONSUMER_KEY"))
	if err != nil {
		return nil, err
	}
	c.Client.Transport = transport
	return c, nil
}

// projectPath is a path of the public cloud project.
func projectPath(elem ...string) string {
	path := "/cloud/project/" + url.PathEscape(os.Getenv("OVH_SERVICENAME"))
	for _, e := range elem {
		path += "/" + url.PathEscape(e)
	}
	return path
}

func (ovhcloud) CreateDNSRecords(ctx context.Context, name string, environment py.Dict, ip any, zone string) (any, error) {
	return nil, eachRecord(ctx, name, environment, ip, zone, ovhRecord)
}

type ovhInstance struct {
	pulumi.CustomResourceState
	AccessIP pulumi.StringOutput `pulumi:"accessIpV4"`
	Flavor   pulumi.StringOutput `pulumi:"flavorName"`
}

var ovhInstanceSecrets = pulumi.AdditionalSecretOutputs([]string{"adminPass"})

func (d ovhcloud) RefreshInstance(ctx context.Context, name string, environment py.Dict, region, zone string) (py.Dict, error) {
	vm, err := d.GetVirtualMachine(ctx, region, zone, name)
	if err != nil {
		return nil, err
	}
	if vm == nil {
		return nil, fmt.Errorf("the machine %s doesn't exist", name)
	}
	logger.Debugf(ctx, "[refresh_instance] target_vm[id] = %s", py.Str(vm["id"]))
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		var i ovhInstance
		if err := openstackPlugin.register(p, "openstack:compute/instance:Instance", name, pulumi.Map{"name": pulumi.String(name)}, &i,
			pulumi.Import(pulumi.ID(py.Str(vm["id"]))), ovhInstanceSecrets); err != nil {
			return err
		}
		p.Export("ip_address", i.AccessIP)
		p.Export("type", i.Flavor)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out, err := run.up(ctx)
	if err != nil {
		return nil, err
	}
	ip, err := output(out, "ip_address")
	if err != nil {
		return nil, err
	}
	flavor, err := output(out, "type")
	return py.Dict{"ip": ip, "type": flavor}, err
}

func (ovhcloud) RefreshBucket(context.Context, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

// RefreshRegistry has always failed: it looked for a machine type named after the
// registry, and read an attribute which doesn't exist. Running a stack without its
// registry would delete it.
func (ovhcloud) RefreshRegistry(context.Context, string, string) (py.Dict, error) {
	return nil, errors.New("the refresh of a registry isn't supported by the ovh provider")
}

func (d ovhcloud) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		os, err := newOpenstack(ctx, region)
		if err != nil {
			return err
		}
		network, err := os.network(ctx, "Ext-Net")
		if err != nil {
			return err
		}
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		var i ovhInstance
		if err := openstackPlugin.register(p, "openstack:compute/instance:Instance", name, pulumi.Map{
			"region": pulumi.String(region), "availabilityZone": pulumi.String(zone), "flavorName": pulumi.String(instanceType), "imageId": pulumi.String(image), "name": pulumi.String(name),
			"networks": pulumi.Array{pulumi.Map{"name": input(network["name"]), "uuid": input(network["id"])}},
			"userData": script,
		}, &i, ovhInstanceSecrets); err != nil {
			return err
		}
		if generateDNS == "true" { // a boolean isn't accepted here, unlike the other drivers
			if err := machineRecords(ctx, p, name, environment, i.AccessIP, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", i.AccessIP)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = cloudflareSetting()
	return ipOf(run.up(ctx))
}

func (ovhcloud) GetServerState(server py.Dict) string {
	return map[string]string{"SHUTOFF": "stopped", "HARD_REBOOT": "rebooting", "ACTIVE": "running"}[py.AsStr(server["status"])]
}

func (ovhcloud) GetVirtualMachine(ctx context.Context, region, _, name string) (py.Dict, error) {
	os, err := newOpenstack(ctx, region)
	if err != nil {
		return nil, err
	}
	return os.server(ctx, name)
}

func (ovhcloud) UpdateVirtualMachineStatus(ctx context.Context, region, _ string, id any, action string) error {
	os, err := newOpenstack(ctx, region)
	if err != nil {
		return err
	}
	logger.Infof(ctx, "[OvhDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	switch action {
	case "poweroff":
		return os.action(ctx, py.Str(id), py.Dict{"os-stop": nil})
	case "reboot":
		return os.action(ctx, py.Str(id), py.Dict{"reboot": py.Dict{"type": "HARD"}})
	case "poweron":
		return os.action(ctx, py.Str(id), py.Dict{"os-start": nil})
	}
	return nil
}

func (d ovhcloud) CreateBucket(ctx context.Context, email, name, region, _ string) (py.Dict, error) {
	out, err := userStack(name, email, func(p *pulumi.Context) error {
		var user pulumi.CustomResourceState
		if err := ovhPlugin.register(p, "ovh:CloudProject/user:User", name, pulumi.Map{
			"serviceName": pulumi.String(os.Getenv("OVH_SERVICENAME")), "description": pulumi.String(name), "roleName": pulumi.String("objectstore_operator"),
		}, &user, pulumi.AdditionalSecretOutputs([]string{"password"})); err != nil {
			return err
		}
		p.Export("user_id", user.ID())
		return nil
	}).up(ctx)
	if err != nil {
		return nil, err
	}
	user, err := output(out, "user_id")
	if err != nil {
		return nil, err
	}
	owner, err := strconv.ParseInt(py.Str(user), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid id of the user of the bucket: %w", err)
	}
	c, err := d.client()
	if err != nil {
		return nil, err
	}
	var bucket struct {
		VirtualHost string `json:"virtualHost"`
	}
	if err := c.PostWithContext(ctx, projectPath("region", withoutDigits(region), "storage"), py.Dict{"name": name, "ownerId": owner}, &bucket); err != nil {
		return nil, err
	}
	credentials, err := d.renewS3(ctx, c, py.Str(user))
	if err != nil {
		return nil, err
	}
	return py.Dict{"endpoint": bucket.VirtualHost, "user_id": user, "access_key": credentials["access_key"], "secret_key": credentials["secret_key"], "status": "active"}, nil
}

type s3Credentials struct {
	Access string `json:"access"`
	Secret string `json:"secret"`
}

func (ovhcloud) deleteS3(ctx context.Context, c *ovh.Client, user string) error {
	var all []s3Credentials
	path := projectPath("user", user, "s3Credentials")
	if err := c.GetWithContext(ctx, path, &all); err != nil {
		return err
	}
	for _, k := range all {
		if err := c.DeleteWithContext(ctx, path+"/"+url.PathEscape(k.Access), nil); err != nil {
			return err
		}
	}
	return nil
}

// renewS3 replaces all the keys of the user of a bucket.
func (d ovhcloud) renewS3(ctx context.Context, c *ovh.Client, user string) (py.Dict, error) {
	if err := d.deleteS3(ctx, c, user); err != nil {
		return nil, err
	}
	var k s3Credentials
	err := c.PostWithContext(ctx, projectPath("user", user, "s3Credentials"), nil, &k)
	return py.Dict{"access_key": k.Access, "secret_key": k.Secret}, err
}

func (d ovhcloud) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	c, err := d.client()
	if err != nil {
		return nil, err
	}
	return d.renewS3(ctx, c, py.Str(b.BucketUserID))
}

func (d ovhcloud) DeleteBucket(ctx context.Context, b *models.Bucket, email string) error {
	name, user := util.Rehash(py.Val(b.Name), b.Hash), py.Str(b.BucketUserID)
	if err := DestroyStack(ctx, name, email); err != nil {
		return err
	}
	c, err := d.client()
	if err != nil {
		return err
	}
	region := strings.ToUpper(withoutDigits(py.Val(b.Region)))
	if err := c.DeleteWithContext(ctx, projectPath("region", region, "storage", name), nil); err != nil {
		return err
	}
	if err := d.deleteS3(ctx, c, user); err != nil {
		return err
	}
	return c.DeleteWithContext(ctx, projectPath("user", user), nil)
}

// harborLogin is the user of the registries: each one is a Harbor of its own.
const harborLogin = "cloud"

// CreateRegistry creates a Harbor, which takes some minutes, its user, and a project as no
// image can be pushed without one. The plan is the default one of OVH.
func (d ovhcloud) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	out, err := userStack(name, email, func(p *pulumi.Context) error {
		var r struct {
			pulumi.CustomResourceState
			URL pulumi.StringOutput `pulumi:"url"`
		}
		if err := ovhPlugin.register(p, "ovh:CloudProject/containerRegistry:ContainerRegistry", name, pulumi.Map{
			"serviceName": pulumi.String(os.Getenv("OVH_SERVICENAME")), "name": pulumi.String(name), "region": pulumi.String(withoutDigits(region)),
		}, &r); err != nil {
			return err
		}
		p.Export("registry_id", r.ID())
		p.Export("endpoint", r.URL)
		return nil
	}).up(ctx)
	if err != nil {
		return nil, err
	}
	id, err := output(out, "registry_id")
	if err != nil {
		return nil, err
	}
	address, err := output(out, "endpoint")
	if err != nil {
		return nil, err
	}
	c, err := d.client()
	if err != nil {
		return nil, err
	}
	res, err := d.renewHarborUser(ctx, c, py.Str(id), name)
	if err != nil {
		return nil, err
	}
	res["status"], res["endpoint"] = "active", registryHost(py.Str(address))
	project := strings.ToLower(name)
	if err := harborProject(ctx, py.Str(res["endpoint"]), project, registryType == "public", py.Str(res["access_key"]), py.Str(res["secret_key"])); err != nil {
		// not fatal: the user can create it in Harbor
		logger.Errorf(ctx, "[OvhDriver] the project %s can't be created in the registry: %v", project, err)
	} else {
		res["endpoint"] = py.Str(res["endpoint"]) + "/" + project
	}
	return res, nil
}

func harborProject(ctx context.Context, host, name string, public bool, user, password string) error {
	header := map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))}
	return eventually(ctx, func() error {
		_, err := rest(ctx, "harbor", http.MethodPost, "https://"+host+"/api/v2.0/projects", header, py.Dict{
			"project_name": name, "metadata": py.Dict{"public": strconv.FormatBool(public)},
		})
		var refused *restError
		if errors.As(err, &refused) && refused.status == http.StatusConflict { // it already exists
			return nil
		}
		return err
	})
}

// renewHarborUser replaces the user made by the API, not those added in Harbor.
func (ovhcloud) renewHarborUser(ctx context.Context, c *ovh.Client, registry, name string) (py.Dict, error) {
	type harborUser struct{ ID, User, Password string }
	var users []harborUser
	path := projectPath("containerRegistry", registry, "users")
	if err := c.GetWithContext(ctx, path, &users); err != nil {
		return nil, err
	}
	for _, u := range users {
		if u.User != harborLogin {
			continue
		}
		if err := c.DeleteWithContext(ctx, path+"/"+url.PathEscape(u.ID), nil); err != nil {
			return nil, err
		}
	}
	var created harborUser
	if err := c.PostWithContext(ctx, path, py.Dict{"email": name + "@gmail.com", "login": harborLogin}, &created); err != nil {
		return nil, err
	}
	// the projects of the former user stay reachable
	if err := c.PutWithContext(ctx, path+"/"+url.PathEscape(created.ID)+"/setAsAdmin", nil, nil); err != nil {
		logger.Warnf(ctx, "[OvhDriver] the user of the registry %s can't be an administrator of it: %v", name, err)
	}
	return keys(created.User, created.Password)
}

func (d ovhcloud) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	name := registryName(r)
	c, err := d.client()
	if err != nil {
		return nil, err
	}
	var registries []struct{ ID, Name string }
	if err := c.GetWithContext(ctx, projectPath("containerRegistry"), &registries); err != nil {
		return nil, err
	}
	for _, r := range registries {
		if r.Name == name {
			return d.renewHarborUser(ctx, c, r.ID, name)
		}
	}
	return nil, fmt.Errorf("the registry %s doesn't exist", name)
}

func (ovhcloud) DeleteRegistry(ctx context.Context, r *models.Registry, email string) error {
	return DestroyStack(ctx, util.Rehash(py.Val(r.Name), r.Hash), email)
}

func (ovhcloud) CloudInitScript() string { return "cloud-init.yml" }

// records changes the records of a zone inside a stack without any resource.
func (d ovhcloud) records(ctx context.Context, stack string, change func(ctx context.Context, c *ovh.Client) error) error {
	_, err := stackRun{stack: recordStack(stack), project: "dns-records", program: func(*pulumi.Context) error {
		c, err := d.client()
		if err != nil {
			return err
		}
		return change(ctx, c)
	}}.up(ctx)
	return err
}

func recordPath(zone string) string { return "/domain/zone/" + url.PathEscape(zone) + "/record" }

// applyZone gives the changes of a zone to its DNS servers. The key may not have this
// right: the zone can then be refreshed in the console of OVH.
func applyZone(ctx context.Context, c *ovh.Client, zone string) {
	if err := c.PostWithContext(ctx, "/domain/zone/"+url.PathEscape(zone)+"/refresh", nil, nil); err != nil {
		logger.Errorf(ctx, "[OvhDriver] the zone %s can't be refreshed: %v", zone, err)
	}
}

func (d ovhcloud) CreateCustomDNSRecord(ctx context.Context, name, zone, recordType string, ttl, data any) (any, error) {
	if err := d.records(ctx, "ovh-create"+name+"-"+zone, func(ctx context.Context, c *ovh.Client) error {
		if err := c.PostWithContext(ctx, recordPath(zone), py.Dict{"fieldType": recordType, "subDomain": name, "ttl": ttl, "target": data}, nil); err != nil {
			return err
		}
		applyZone(ctx, c, zone)
		return nil
	}); err != nil {
		return nil, err
	}
	return customRecord(name, zone, recordType, ttl, data), nil
}

func (d ovhcloud) DeleteDNSRecords(ctx context.Context, id any, name, zone string) (any, error) {
	if err := d.records(ctx, "ovh-delete"+py.Str(id)+"-"+name, func(ctx context.Context, c *ovh.Client) error {
		if err := c.DeleteWithContext(ctx, recordPath(zone)+"/"+url.PathEscape(py.Str(id)), nil); err != nil {
			return err
		}
		applyZone(ctx, c, zone)
		return nil
	}); err != nil {
		return nil, err
	}
	return deletedRecord(id, name, zone), nil
}

func (d ovhcloud) ListDNSRecords(ctx context.Context) ([]any, error) {
	zones, err := ProviderDNSZones("ovh")
	if err != nil {
		return nil, err
	}
	c, err := d.client()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, z := range zones {
		var ids []int64
		path := recordPath(py.Str(z))
		if err := c.GetWithContext(ctx, path, &ids); err != nil {
			return nil, err
		}
		for _, id := range ids {
			var r struct {
				SubDomain, FieldType, Target *string
				TTL                          *int64
			}
			if err := c.GetWithContext(ctx, path+"/"+strconv.FormatInt(id, 10), &r); err != nil {
				return nil, err
			}
			out = append(out, py.Dict{"id": id, "zone": z, "record": py.Deref(r.SubDomain), "type": py.Deref(r.FieldType), "ttl": py.Deref(r.TTL), "data": py.Deref(r.Target)})
		}
	}
	return out, nil
}
