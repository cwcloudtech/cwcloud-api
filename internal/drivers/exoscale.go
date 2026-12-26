package drivers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

func init() { Register("ExoscaleDriver", func() ProviderDriver { return exoscale{} }) }

// exoscale has no registries. A region is a zone of Exoscale (ch-gva-2), whose own zone is
// only a name. It needs the key sg: the id of the security group of the machines.
type exoscale struct {
	managedDNS[exoscaleDNS]
	noRefresh
	stackStorage
}

func exoscaleSettings() []setting {
	return []setting{fromEnv("exoscale:key", "EXOSCALE_API_KEY"), fromEnv("exoscale:secret", "EXOSCALE_API_SECRET")}
}

// exoscaleSOS configures the plugin of AWS for the buckets, as Exoscale documents it: its
// own plugin doesn't create them.
func exoscaleSOS(region string) []setting {
	return []setting{
		fromEnv("aws:accessKey", "EXOSCALE_API_KEY"), fromEnv("aws:secretKey", "EXOSCALE_API_SECRET"), value("aws:region", region),
		value("aws:endpoints", `[{"s3":"https://sos-`+region+`.exo.io"}]`),
		value("aws:skipCredentialsValidation", "true"), value("aws:skipRegionValidation", "true"), value("aws:skipRequestingAccountId", "true"),
	}
}

func (exoscale) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		group, err := zoneConfig(ctx, "exoscale", "sg", region, zone, "")
		if err != nil {
			return err
		}
		machine, err := machineSize(ctx, "exoscale", region, zone, instanceType)
		if err != nil {
			return err
		}
		if machine.disk < 10 {
			return fmt.Errorf("the type %s of exoscale needs a disk of at least 10 GB in cloud_environments.yml", instanceType)
		}
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		template := image
		if uuid.Validate(image) != nil { // the ids are different in each zone, not the names
			var found struct {
				ID string `pulumi:"id"`
			}
			if err := exoscalePlugin.invoke(p, "exoscale:index/getTemplate:getTemplate", struct {
				Name string `pulumi:"name"`
				Zone string `pulumi:"zone"`
			}{image, region}, &found); err != nil {
				return err
			}
			template = found.ID
		}
		var vm struct {
			pulumi.CustomResourceState
			IP pulumi.StringOutput `pulumi:"publicIpAddress"`
		}
		if err := exoscalePlugin.register(p, "exoscale:index/computeInstance:ComputeInstance", name, pulumi.Map{
			"name": pulumi.String(name), "zone": pulumi.String(region), "type": pulumi.String(instanceType), "templateId": pulumi.String(template),
			"diskSize": pulumi.Int(machine.disk), "securityGroupIds": strs(group), "userData": pulumi.ToSecret(script),
		}, &vm); err != nil {
			return err
		}
		if py.IsTrue(generateDNS) {
			if err := machineRecords(ctx, p, name, environment, vm.IP, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", vm.IP)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = append(exoscaleSettings(), cloudflareSetting()...)
	return ipOf(run.up(ctx))
}

func (exoscale) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{
		"running": "running", "starting": "starting", "migrating": "running", "stopping": "stopping", "stopped": "stopped", "error": "stopped",
	}, server)
}

// exoscaleSign is the header of the signature EXO2-HMAC-SHA256 of a call without parameters.
func exoscaleSign(key, secret, method, path, body string, expires time.Time) string {
	end := expires.Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "%s %s\n%s\n\n\n%d", method, path, body, end)
	return fmt.Sprintf("EXO2-HMAC-SHA256 credential=%s,expires=%d,signature=%s", key, end, base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

var exoscaleZone = regexp.MustCompile(`^[a-z0-9-]+$`)

func exoscaleREST(ctx context.Context, zone, method, path string, body any) (py.Dict, error) {
	key, err := projectFromEnv("EXOSCALE_API_KEY")
	if err != nil {
		return nil, err
	}
	secret, err := projectFromEnv("EXOSCALE_API_SECRET")
	if err != nil {
		return nil, err
	}
	if !exoscaleZone.MatchString(zone) { // it's a part of the host
		return nil, fmt.Errorf("%q isn't a zone of exoscale", zone)
	}
	address, err := url.Parse("https://api-" + zone + ".exoscale.com/v2" + path)
	if err != nil {
		return nil, err
	}
	content := ""
	if body != nil {
		raw, err := json.Marshal(body) // as rest sends it
		if err != nil {
			return nil, err
		}
		content = string(raw)
	}
	return rest(ctx, "exoscale", method, address.String(), map[string]string{
		"Authorization": exoscaleSign(key, secret, method, address.EscapedPath(), content, time.Now().Add(10*time.Minute)),
	}, body)
}

// exoscaleNamed is the object of a list which has exactly this name, nil when there's none.
func exoscaleNamed(ctx context.Context, zone, path, key, name string) (py.Dict, error) {
	res, err := exoscaleREST(ctx, zone, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	for _, i := range py.AsList(res[key]) {
		if d := py.AsDict(i); d["name"] == name {
			return d, nil
		}
	}
	return nil, nil
}

func (exoscale) GetVirtualMachine(ctx context.Context, region, _, name string) (py.Dict, error) {
	vm, err := exoscaleNamed(ctx, region, "/instance", "instances", name)
	if err != nil || vm == nil {
		return nil, err
	}
	return py.Dict{"id": vm["id"], "state": vm["state"]}, nil
}

func (exoscale) UpdateVirtualMachineStatus(ctx context.Context, region, _ string, id any, action string) error {
	logger.Infof(ctx, "[ExoscaleDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	verb, ok := map[string]string{"poweroff": "stop", "reboot": "reboot", "poweron": "start"}[action]
	if !ok {
		return nil
	}
	var body any
	if verb == "start" { // the only one with options
		body = py.Dict{}
	}
	_, err := exoscaleREST(ctx, region, http.MethodPut, "/instance/"+url.PathEscape(py.Str(id))+":"+verb, body)
	return err
}

// exoscaleRules only gives the objects of a bucket.
func exoscaleRules(bucket string) pulumi.Array {
	rule := func(action, expression string) pulumi.Map {
		return pulumi.Map{"action": pulumi.String(action), "expression": pulumi.String(expression)}
	}
	return pulumi.Array{
		rule("deny", "!(parameters.bucket == '"+bucket+"')"),
		rule("deny", "operation in ['create-bucket', 'delete-bucket']"),
		rule("allow", "true"),
	}
}

// CreateBucket gives the bucket a key of its own, whose role only reaches it.
func (exoscale) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	if strings.ContainsAny(name, `'\`) { // it's a part of the rules
		return nil, fmt.Errorf("%q can't be the name of a bucket", name)
	}
	return withKeys(userStack(name, email, func(p *pulumi.Context) error {
		var bucket, role pulumi.CustomResourceState
		if err := awsPlugin.register(p, "aws:s3/bucketV2:BucketV2", name, pulumi.Map{"bucket": pulumi.String(name)}, &bucket); err != nil {
			return err
		}
		if bucketType != "private" {
			if err := awsPlugin.register(p, "aws:s3/bucketAclV2:BucketAclV2", name, pulumi.Map{"bucket": bucket.ID(), "acl": pulumi.String("public-read")}, nil); err != nil {
				return err
			}
		}
		if err := exoscalePlugin.register(p, "exoscale:index/iamRole:IamRole", name, pulumi.Map{
			"name": pulumi.String(name), "description": pulumi.String("cwcloud"), "editable": pulumi.Bool(true),
			"policy": pulumi.Map{
				"defaultServiceStrategy": pulumi.String("deny"),
				"services":               pulumi.Map{"sos": pulumi.Map{"type": pulumi.String("rules"), "rules": exoscaleRules(name)}},
			},
		}, &role); err != nil {
			return err
		}
		var key struct {
			pulumi.CustomResourceState
			Key    pulumi.StringOutput `pulumi:"key"`
			Secret pulumi.StringOutput `pulumi:"secret"`
		}
		if err := exoscalePlugin.register(p, "exoscale:index/iamApiKey:IamApiKey", name, pulumi.Map{"name": pulumi.String(name), "roleId": role.ID()}, &key,
			pulumi.AdditionalSecretOutputs([]string{"secret"})); err != nil {
			return err
		}
		p.Export("endpoint", pulumi.String("https://"+name+".sos-"+region+".exo.io"))
		p.Export("access_key", key.Key)
		p.Export("secret_key", key.Secret)
		return nil
	}, append(exoscaleSettings(), exoscaleSOS(region)...)...).up(ctx))
}

func (exoscale) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	name, region := bucketName(b), py.Val(b.Region)
	role, err := exoscaleNamed(ctx, region, "/iam-role", "iam-roles", name)
	if err != nil {
		return nil, err
	}
	if role == nil {
		return nil, fmt.Errorf("the exoscale role of the bucket %s doesn't exist", name)
	}
	k, err := exoscaleREST(ctx, region, http.MethodPost, "/api-key", py.Dict{"role-id": role["id"], "name": name})
	if err != nil {
		return nil, err
	}
	if old := py.Val(b.AccessKey); old != "" {
		if _, err := exoscaleREST(ctx, region, http.MethodDelete, "/api-key/"+url.PathEscape(old), nil); err != nil && !isNotFound(err) {
			logger.Errorf(ctx, "[ExoscaleDriver] the former key of %s can't be deleted: %v", name, err)
		}
	}
	return keys(k["key"], k["secret"])
}

var errNoExoscaleRegistry = errs.New(http.StatusNotImplemented, "storage_not_supported", "Exoscale has no registries")

func (exoscale) CreateRegistry(context.Context, string, string, string, string) (py.Dict, error) {
	return nil, errNoExoscaleRegistry
}

func (exoscale) UpdateRegistryCredentials(context.Context, *models.Registry) (py.Dict, error) {
	return nil, errNoExoscaleRegistry
}

func (exoscale) DeleteRegistry(context.Context, *models.Registry, string) error {
	return errNoExoscaleRegistry
}

func (exoscale) CloudInitScript() string { return "cloud-init.yml" }

// exoscaleDNSZone is the one whose API is called: the domains are common to all of them.
const exoscaleDNSZone = "ch-gva-2"

// exoscaleDNS is the DNS of Exoscale.
type exoscaleDNS struct{}

func (exoscaleDNS) traits() dnsTraits {
	return dnsTraits{provider: "exoscale", plugin: exoscalePlugin}
}

func (exoscaleDNS) settings() ([]setting, error) { return exoscaleSettings(), nil }

func (exoscaleDNS) zone(ctx context.Context, name string) (dnsZone, error) {
	id, err := ZoneID(name)
	if err != nil {
		return dnsZone{}, err
	}
	if py.IsNotEmpty(id) {
		return dnsZone{name, name, py.Str(id)}, nil
	}
	res, err := exoscaleREST(ctx, exoscaleDNSZone, http.MethodGet, "/dns-domain", nil)
	if err != nil {
		return dnsZone{}, err
	}
	for _, i := range py.AsList(res["dns-domains"]) {
		if d := py.AsDict(i); d["unicode-name"] == name {
			return dnsZone{name, name, py.AsStr(d["id"])}, nil
		}
	}
	return dnsZone{}, errNoZone(name)
}

func (exoscaleDNS) records(ctx context.Context, z dnsZone) ([]dnsRecord, error) {
	res, err := exoscaleREST(ctx, exoscaleDNSZone, http.MethodGet, "/dns-domain/"+url.PathEscape(z.id)+"/record", nil)
	if err != nil {
		return nil, err
	}
	var out []dnsRecord
	for _, i := range py.AsList(res["dns-domain-records"]) {
		d := py.AsDict(i)
		kind := py.AsStr(d["type"])
		out = append(out, dnsRecord{
			id: py.AsStr(d["id"]), name: recordName(py.AsStr(d["name"]), z.domain), kind: kind, ttl: d["ttl"], data: joinPriority(kind, d["priority"], d["content"], "MX", "SRV"),
		})
	}
	return out, nil
}

func (exoscaleDNS) resource(z dnsZone, r dnsRecord) (string, pulumi.Map, error) {
	return "exoscale:index/domainRecord:DomainRecord", fields(map[string]pulumi.Input{
		"domain": pulumi.String(z.id), "name": pulumi.String(relativeName(r.name, z.domain, "")), "recordType": pulumi.String(r.kind), "ttl": input(r.ttl), "content": input(r.data),
	}), nil
}

func (exoscaleDNS) remove(ctx context.Context, z dnsZone, r dnsRecord) error {
	_, err := exoscaleREST(ctx, exoscaleDNSZone, http.MethodDelete, "/dns-domain/"+url.PathEscape(z.id)+"/record/"+url.PathEscape(r.id), nil)
	return err
}
