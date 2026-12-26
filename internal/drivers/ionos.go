package drivers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() { Register("IonosDriver", func() ProviderDriver { return ionos{} }) }

// ionos has no types of machines: the instance_types of the zones give their core, ram and
// disk. Each machine has its own virtual datacenter, unless its zone has the keys
// datacenter (an id) and lan (the number of a public one).
//
// The locations are written de-fra: a slash wouldn't fit in the addresses of the API.
type ionos struct {
	managedDNS[ionosDNS]
	noRefresh
	stackStorage
}

const (
	ionosAPI        = "https://api.ionos.com/cloudapi/v6"
	ionosRegistries = "https://api.ionos.com/containerregistries"
)

func ionosSettings() []setting { return []setting{fromEnv("ionoscloud:token", "IONOS_TOKEN")} }

func ionosLocation(region string) string { return strings.ReplaceAll(region, "-", "/") }

func ionosREST(ctx context.Context, method, address string, body any) (py.Dict, error) {
	token, err := projectFromEnv("IONOS_TOKEN")
	if err != nil {
		return nil, err
	}
	return rest(ctx, "ionos", method, address, map[string]string{"Authorization": "Bearer " + token}, body)
}

// ionosDatacenter is the one which is configured in a zone, "" when the machines have their own.
func ionosDatacenter(ctx context.Context, region, zone string) (string, error) {
	v, err := SpecificConfig(ctx, "ionos", "datacenter", region, zone)
	return py.AsStr(v), err
}

func (ionos) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		machine, err := machineSize(ctx, "ionos", region, zone, instanceType)
		if err != nil {
			return err
		}
		if machine.disk < 1 {
			return fmt.Errorf("the type %s of ionos needs its disk in cloud_environments.yml", instanceType)
		}
		disk, err := zoneConfig(ctx, "ionos", "disk_type", region, zone, "SSD Standard")
		if err != nil {
			return err
		}
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		location := pulumi.String(ionosLocation(region))
		datacenter, lan, err := ionosNetwork(ctx, p, name, region, zone)
		if err != nil {
			return err
		}
		var block struct {
			pulumi.CustomResourceState
			IPs pulumi.StringArrayOutput `pulumi:"ips"`
		}
		if err := ionosPlugin.register(p, "ionoscloud:compute/iPBlock:IPBlock", "public-ip", pulumi.Map{
			"name": pulumi.String(name), "location": location, "size": pulumi.Int(1),
		}, &block); err != nil {
			return err
		}
		if err := ionosPlugin.register(p, "ionoscloud:compute/server:Server", name, pulumi.Map{
			"name": pulumi.String(name), "datacenterId": datacenter, "cores": pulumi.Int(machine.cores), "ram": pulumi.Int(machine.ram * 1024), "imageName": pulumi.String(image),
			// IONOS wants one: nobody knows it, the playbooks create the accounts
			"imagePassword": pulumi.ToSecret(pulumi.String(util.RandomBytes(40))),
			"volume": pulumi.Map{
				"name": pulumi.String("system"), "size": pulumi.Int(machine.disk), "diskType": pulumi.String(disk), "bus": pulumi.String("VIRTIO"),
				"userData": pulumi.ToSecret(base64Of(script)),
			},
			"nic": pulumi.Map{"lan": lan, "dhcp": pulumi.Bool(true), "firewallActive": pulumi.Bool(false), "ips": block.IPs},
		}, nil); err != nil {
			return err
		}
		ip := block.IPs.Index(pulumi.Int(0))
		if py.IsTrue(generateDNS) {
			if err := machineRecords(ctx, p, name, environment, ip, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", ip)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = append(ionosSettings(), cloudflareSetting()...)
	return ipOf(run.up(ctx))
}

// ionosNetwork is the datacenter of a machine, and the number of its public LAN.
func ionosNetwork(ctx context.Context, p *pulumi.Context, name, region, zone string) (datacenter, lan pulumi.Input, err error) {
	id, err := ionosDatacenter(ctx, region, zone)
	if err != nil {
		return nil, nil, err
	}
	if id != "" {
		n, err := zoneConfig(ctx, "ionos", "lan", region, zone, "1")
		if err != nil {
			return nil, nil, err
		}
		number, err := strconv.Atoi(n)
		return pulumi.String(id), pulumi.Int(number), err
	}
	var d, l pulumi.CustomResourceState
	if err := ionosPlugin.register(p, "ionoscloud:compute/datacenter:Datacenter", name, pulumi.Map{
		"name": pulumi.String(name), "location": pulumi.String(ionosLocation(region)), "description": pulumi.String("cwcloud"),
	}, &d); err != nil {
		return nil, nil, err
	}
	if err := ionosPlugin.register(p, "ionoscloud:compute/lan:Lan", name, pulumi.Map{
		"name": pulumi.String("public"), "datacenterId": d.ID(), "public": pulumi.Bool(true),
	}, &l); err != nil {
		return nil, nil, err
	}
	number := l.ID().ToStringOutput().ApplyT(func(id string) (int, error) {
		if id == "" { // unknown in a preview
			return 0, nil
		}
		return strconv.Atoi(id)
	})
	return d.ID(), number, nil
}

func (ionos) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{
		"running": "running", "blocked": "running", "paused": "stopped", "shutdown": "stopping", "shutoff": "stopped", "crashed": "stopped", "suspended": "stopped",
	}, server)
}

// ionosNamed is the object of a list which has exactly this name, nil when there's none.
func ionosNamed(ctx context.Context, address, key, name string) (py.Dict, error) {
	res, err := ionosREST(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	for _, i := range py.AsList(res["items"]) {
		if at(i, "properties", key) == name {
			return py.AsDict(i), nil
		}
	}
	return nil, nil
}

func (ionos) GetVirtualMachine(ctx context.Context, region, zone, name string) (py.Dict, error) {
	datacenter, err := ionosDatacenter(ctx, region, zone)
	if err != nil {
		return nil, err
	}
	if datacenter == "" {
		d, err := ionosNamed(ctx, ionosAPI+"/datacenters?depth=1&limit=1000", "name", name)
		if err != nil || d == nil {
			return nil, err
		}
		datacenter = py.AsStr(d["id"])
	}
	servers := "datacenters/" + url.PathEscape(datacenter) + "/servers"
	s, err := ionosNamed(ctx, ionosAPI+"/"+servers+"?depth=1&limit=1000", "name", name)
	if err != nil || s == nil {
		return nil, err
	}
	return py.Dict{"id": servers + "/" + py.AsStr(s["id"]), "state": at(s, "properties", "vmState")}, nil
}

func (ionos) UpdateVirtualMachineStatus(ctx context.Context, _, _ string, id any, action string) error {
	logger.Infof(ctx, "[IonosDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	verb, ok := map[string]string{"poweroff": "stop", "reboot": "reboot", "poweron": "start"}[action]
	if !ok {
		return nil
	}
	_, err := ionosREST(ctx, http.MethodPost, ionosAPI+"/"+py.Str(id)+"/"+verb, nil)
	return err
}

// ionosEmail identifies the user of a bucket: nothing is sent to it, but IONOS wants an address.
func ionosEmail(name string) (string, error) {
	domain := py.Env("IONOS_USERS_EMAIL_DOMAIN", "")
	if domain == "" {
		if u, err := url.Parse(config.APIURL()); err == nil {
			domain = u.Hostname()
		}
	}
	if !strings.Contains(domain, ".") {
		return "", errors.New("IONOS_USERS_EMAIL_DOMAIN isn't configured")
	}
	return name + "@" + domain, nil
}

type (
	ionosPolicy struct {
		Version   string
		Statement []ionosRule
	}
	ionosRule struct {
		Effect           string
		Principal        map[string][]string
		Action, Resource []string
	}
)

// CreateBucket gives the bucket to a user of its own: an IONOS key is the one of a user,
// who only reaches the buckets whose policy names them.
func (ionos) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	address, err := ionosEmail(name)
	if err != nil {
		return nil, err
	}
	contracts, err := ionosREST(ctx, http.MethodGet, ionosAPI+"/contracts?depth=1", nil)
	if err != nil {
		return nil, err
	}
	contract := py.Str(at(firstItem(contracts["items"]), "properties", "contractNumber"))
	if leadingInt(contract) == 0 {
		return nil, errors.New("the number of the IONOS contract can't be read")
	}
	settings := append(ionosSettings(), fromEnv("ionoscloud:s3AccessKey", "IONOS_S3_ACCESS_KEY"), fromEnv("ionoscloud:s3SecretKey", "IONOS_S3_SECRET_KEY"), value("ionoscloud:s3Region", region))
	return withKeys(userStack(name, email, func(p *pulumi.Context) error {
		var group, user, bucket pulumi.CustomResourceState
		if err := ionosPlugin.register(p, "ionoscloud:compute/group:Group", name, pulumi.Map{"name": pulumi.String(name), "s3Privilege": pulumi.Bool(true)}, &group); err != nil {
			return err
		}
		if err := ionosPlugin.register(p, "ionoscloud:compute/user:User", name, pulumi.Map{
			"firstName": pulumi.String("cwcloud"), "lastName": pulumi.String(name), "email": pulumi.String(address), "password": pulumi.ToSecret(pulumi.String("Aa1-" + util.RandomBytes(40))),
			"administrator": pulumi.Bool(false), "forceSecAuth": pulumi.Bool(false), "active": pulumi.Bool(true), "groupIds": pulumi.Array{group.ID()},
		}, &user); err != nil {
			return err
		}
		if err := ionosPlugin.register(p, "ionoscloud:objectstorage/bucket:Bucket", name, pulumi.Map{"name": pulumi.String(name), "region": pulumi.String(region)}, &bucket); err != nil {
			return err
		}
		onBucket := pulumi.DependsOn([]pulumi.Resource{&bucket})
		if bucketType != "private" {
			var block pulumi.CustomResourceState
			if err := ionosPlugin.register(p, "ionoscloud:objectstorage/publicAccessBlock:PublicAccessBlock", name, pulumi.Map{
				"bucket": pulumi.String(name), "blockPublicPolicy": pulumi.Bool(false), "restrictPublicBuckets": pulumi.Bool(false),
				"blockPublicAcls": pulumi.Bool(true), "ignorePublicAcls": pulumi.Bool(true),
			}, &block, onBucket); err != nil {
				return err
			}
			onBucket = pulumi.DependsOn([]pulumi.Resource{&block})
		}
		if err := ionosPlugin.register(p, "ionoscloud:objectstorage/bucketPolicy:BucketPolicy", name, pulumi.Map{
			"bucket": pulumi.String(name),
			"policy": user.ID().ToStringOutput().ApplyT(func(id string) string { return ionosBucketPolicy(name, contract+":"+id, bucketType != "private") }),
		}, nil, onBucket); err != nil {
			return err
		}
		var key struct {
			pulumi.CustomResourceState
			Secret pulumi.StringOutput `pulumi:"secretKey"`
		}
		if err := ionosPlugin.register(p, "ionoscloud:compute/s3Key:S3Key", name, pulumi.Map{"userId": user.ID(), "active": pulumi.Bool(true)}, &key,
			pulumi.AdditionalSecretOutputs([]string{"secretKey"})); err != nil {
			return err
		}
		p.Export("endpoint", pulumi.String("https://"+name+".s3."+region+".ionoscloud.com"))
		p.Export("access_key", key.ID())
		p.Export("secret_key", key.Secret)
		return nil
	}, settings...).up(ctx))
}

func ionosBucketPolicy(bucket, user string, public bool) string {
	owner := map[string][]string{"AWS": {"arn:aws:iam:::user/" + user}}
	arn := "arn:aws:s3:::" + bucket
	rules := []ionosRule{
		{"Allow", owner, []string{"s3:ListBucket", "s3:GetBucketLocation", "s3:ListBucketMultipartUploads"}, []string{arn}},
		{"Allow", owner, []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"}, []string{arn + "/*"}},
	}
	if public {
		rules = append(rules, ionosRule{"Allow", map[string][]string{"AWS": {"*"}}, []string{"s3:GetObject"}, []string{arn + "/*"}})
	}
	return py.MustDumps(ionosPolicy{"2012-10-17", rules})
}

func (ionos) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	name := bucketName(b)
	address, err := ionosEmail(name)
	if err != nil {
		return nil, err
	}
	user, err := ionosNamed(ctx, ionosAPI+"/um/users?depth=1&limit=1000", "email", address)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, fmt.Errorf("the ionos user of the bucket %s doesn't exist", name)
	}
	address = ionosAPI + "/um/users/" + url.PathEscape(py.AsStr(user["id"])) + "/s3keys"
	k, err := ionosREST(ctx, http.MethodPost, address, nil)
	if err != nil {
		return nil, err
	}
	if old := py.Val(b.AccessKey); old != "" {
		if _, err := ionosREST(ctx, http.MethodDelete, address+"/"+url.PathEscape(old), nil); err != nil && !isNotFound(err) {
			logger.Errorf(ctx, "[IonosDriver] the former key of %s can't be deleted: %v", name, err)
		}
	}
	return keys(k["id"], at(k, "properties", "secretKey"))
}

// ionosScope is every right on the images of a registry.
var ionosScope = py.Dict{"actions": []any{"pull", "push", "delete"}, "name": "*", "type": "repository"}

// CreateRegistry creates a registry which always needs a token: IONOS has no public ones.
func (ionos) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	if registryType != "private" {
		logger.Warnf(ctx, "[IonosDriver] the registry %s is private: ionos has no public ones", name)
	}
	return withKeys(userStack(name, email, func(p *pulumi.Context) error {
		var registry struct {
			pulumi.CustomResourceState
			Host pulumi.StringOutput `pulumi:"hostname"`
		}
		if err := ionosPlugin.register(p, "ionoscloud:creg/registry:Registry", name, pulumi.Map{
			"name": pulumi.String(name), "location": pulumi.String(ionosLocation(region)),
		}, &registry); err != nil {
			return err
		}
		var token struct {
			pulumi.CustomResourceState
			Credentials pulumi.ArrayOutput `pulumi:"credentials"`
		}
		if err := ionosPlugin.register(p, "ionoscloud:creg/registryToken:RegistryToken", name, pulumi.Map{
			"registryId": registry.ID(), "name": pulumi.String(name), "status": pulumi.String("enabled"),
			"scopes": pulumi.Array{pulumi.Map{"actions": strs("pull", "push", "delete"), "name": pulumi.String("*"), "type": pulumi.String("repository")}},
		}, &token, pulumi.AdditionalSecretOutputs([]string{"credentials"})); err != nil {
			return err
		}
		credential := func(key string) pulumi.Output {
			return token.Credentials.ApplyT(func(l []any) string { return py.AsStr(at(map[string]any(firstItem(l)), key)) })
		}
		p.Export("endpoint", registry.Host)
		p.Export("access_key", credential("username"))
		p.Export("secret_key", credential("password"))
		return nil
	}, ionosSettings()...).up(ctx))
}

func (ionos) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	name := registryName(r)
	registry, err := ionosNamed(ctx, ionosRegistries+"/registries?limit=100&filter.name="+url.QueryEscape(name), "name", name)
	if err != nil {
		return nil, err
	}
	if registry == nil {
		return nil, fmt.Errorf("the ionos registry %s doesn't exist", name)
	}
	address := ionosRegistries + "/registries/" + url.PathEscape(py.AsStr(registry["id"])) + "/tokens"
	tokens, err := ionosREST(ctx, http.MethodGet, address+"?limit=100", nil)
	if err != nil {
		return nil, err
	}
	t, err := ionosREST(ctx, http.MethodPost, address, py.Dict{"properties": py.Dict{
		"name": name + "-" + util.RandomBytes(6), "status": "enabled", "scopes": []any{ionosScope},
	}})
	if err != nil {
		return nil, err
	}
	k, err := keys(at(t, "properties", "credentials", "username"), at(t, "properties", "credentials", "password"))
	if err != nil {
		return nil, err
	}
	for _, old := range py.AsList(tokens["items"]) {
		if py.AsStr(at(old, "properties", "credentials", "username")) != py.Val(r.AccessKey) {
			continue
		}
		if _, err := ionosREST(ctx, http.MethodDelete, address+"/"+url.PathEscape(py.AsStr(at(old, "id"))), nil); err != nil && !isNotFound(err) {
			logger.Errorf(ctx, "[IonosDriver] the former token of %s can't be deleted: %v", name, err)
		}
	}
	return k, nil
}

func (ionos) CloudInitScript() string { return "cloud-init.yml" }

const ionosDNSAPI = "https://dns.de-fra.ionos.com"

// ionosDNS is IONOS Cloud DNS.
type ionosDNS struct{}

func (ionosDNS) traits() dnsTraits { return dnsTraits{provider: "ionos", plugin: ionosPlugin} }

func (ionosDNS) settings() ([]setting, error) { return ionosSettings(), nil }

// ionosDNSList reads all the pages of a list.
func ionosDNSList(ctx context.Context, path string, query url.Values) ([]any, error) {
	const limit = 100
	var all []any
	query.Set("limit", strconv.Itoa(limit))
	for {
		query.Set("offset", strconv.Itoa(len(all)))
		res, err := ionosREST(ctx, http.MethodGet, ionosDNSAPI+path+"?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		items := py.AsList(res["items"])
		if all = append(all, items...); len(items) < limit {
			return all, nil
		}
	}
}

func (ionosDNS) zone(ctx context.Context, name string) (dnsZone, error) {
	id, err := ZoneID(name)
	if err != nil {
		return dnsZone{}, err
	}
	if py.IsNotEmpty(id) {
		return dnsZone{name, name, py.Str(id)}, nil
	}
	zones, err := ionosDNSList(ctx, "/zones", url.Values{"filter.zoneName": {name}})
	if err != nil {
		return dnsZone{}, err
	}
	for _, i := range zones { // the filter also finds the names which contain this one
		if at(i, "properties", "zoneName") == name {
			return dnsZone{name, name, py.AsStr(at(i, "id"))}, nil
		}
	}
	return dnsZone{}, errNoZone(name)
}

func (ionosDNS) records(ctx context.Context, z dnsZone) ([]dnsRecord, error) {
	items, err := ionosDNSList(ctx, "/records", url.Values{"filter.zoneId": {z.id}})
	if err != nil {
		return nil, err
	}
	var out []dnsRecord
	for _, i := range items {
		d := py.AsDict(at(i, "properties"))
		kind := py.AsStr(d["type"])
		out = append(out, dnsRecord{
			id: py.AsStr(at(i, "id")), name: recordName(py.AsStr(d["name"]), z.domain), kind: kind, ttl: d["ttl"], data: joinPriority(kind, d["priority"], d["content"], "MX", "SRV"),
		})
	}
	return out, nil
}

func (ionosDNS) resource(z dnsZone, r dnsRecord) (string, pulumi.Map, error) {
	return "ionoscloud:dns/record:Record", fields(map[string]pulumi.Input{
		"zoneId": pulumi.String(z.id), "name": pulumi.String(relativeName(r.name, z.domain, "")), "type": pulumi.String(r.kind), "ttl": input(r.ttl), "content": input(r.data),
	}), nil
}

func (ionosDNS) remove(ctx context.Context, z dnsZone, r dnsRecord) error {
	_, err := ionosREST(ctx, http.MethodDelete, ionosDNSAPI+"/zones/"+url.PathEscape(z.id)+"/records/"+url.PathEscape(r.id), nil)
	return err
}
