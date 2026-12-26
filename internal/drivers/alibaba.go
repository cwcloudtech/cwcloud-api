package drivers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() { Register("AlibabaDriver", func() ProviderDriver { return alibaba{} }) }

// alibaba needs the keys sg (the security group) and subnet (the vSwitch) in a zone, and
// for the registries registry_instances in the provider: the id of the Container Registry
// (Enterprise Edition) instance of each region.
type alibaba struct {
	managedDNS[alibabaDNS]
	noRefresh
	stackStorage
}

func alibabaSettings(region string) []setting {
	return []setting{
		fromEnv("alicloud:accessKey", "ALIBABA_CLOUD_ACCESS_KEY_ID"), fromEnv("alicloud:secretKey", "ALIBABA_CLOUD_ACCESS_KEY_SECRET"), value("alicloud:region", region),
	}
}

// alibabaZone is eu-central-1a, but cn-hangzhou-h.
func alibabaZone(region, zone string) string {
	if last := region[max(len(region)-1, 0):]; last >= "0" && last <= "9" {
		return region + zone
	}
	return region + "-" + zone
}

func (alibaba) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		group, err := zoneConfig(ctx, "alibaba", "sg", region, zone, "")
		if err != nil {
			return err
		}
		subnet, err := zoneConfig(ctx, "alibaba", "subnet", region, zone, "")
		if err != nil {
			return err
		}
		disk, err := zoneConfig(ctx, "alibaba", "disk_category", region, zone, "cloud_essd")
		if err != nil {
			return err
		}
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		var machine struct {
			pulumi.CustomResourceState
			IP pulumi.StringOutput `pulumi:"publicIp"`
		}
		if err := alibabaPlugin.register(p, "alicloud:ecs/instance:Instance", name, pulumi.Map{
			"instanceName": pulumi.String(name), "hostName": pulumi.String(name), "instanceType": pulumi.String(instanceType), "imageId": pulumi.String(image),
			"availabilityZone": pulumi.String(alibabaZone(region, zone)), "vswitchId": pulumi.String(subnet), "securityGroups": strs(group),
			"systemDiskCategory": pulumi.String(disk), "userData": pulumi.ToSecret(script),
			// a machine only has a public address with some bandwidth
			"internetChargeType": pulumi.String("PayByTraffic"), "internetMaxBandwidthOut": pulumi.Int(100),
		}, &machine); err != nil {
			return err
		}
		if py.IsTrue(generateDNS) {
			if err := machineRecords(ctx, p, name, environment, machine.IP, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", machine.IP)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = append(alibabaSettings(region), cloudflareSetting()...)
	return ipOf(run.up(ctx))
}

func (alibaba) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{"running": "running", "starting": "starting", "pending": "starting", "stopping": "stopping", "stopped": "stopped"}, server)
}

func (alibaba) GetVirtualMachine(ctx context.Context, region, _, name string) (py.Dict, error) {
	res, err := alibabaCall(ctx, "ecs."+region+".aliyuncs.com", "2014-05-26", "DescribeInstances", url.Values{"RegionId": {region}, "InstanceName": {name}})
	if err != nil {
		return nil, err
	}
	i := firstItem(at(res, "Instances", "Instance"))
	if i == nil {
		return nil, nil
	}
	return py.Dict{"id": i["InstanceId"], "state": i["Status"]}, nil
}

func (alibaba) UpdateVirtualMachineStatus(ctx context.Context, region, _ string, id any, action string) error {
	logger.Infof(ctx, "[AlibabaDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	verb, ok := map[string]string{"poweroff": "StopInstance", "reboot": "RebootInstance", "poweron": "StartInstance"}[action]
	if !ok {
		return nil
	}
	_, err := alibabaCall(ctx, "ecs."+region+".aliyuncs.com", "2014-05-26", verb, url.Values{"RegionId": {region}, "InstanceId": {py.Str(id)}})
	return err
}

type (
	alibabaPolicy struct {
		Version   string
		Statement []alibabaRule
	}
	alibabaRule struct {
		Effect           string
		Action, Resource []string
	}
)

// alibabaKeys creates the RAM user of a bucket or of a registry, which only has these
// rights, and exports its key.
func alibabaKeys(p *pulumi.Context, name string, rules ...alibabaRule) error {
	user := pulumi.String("user-" + name)
	var u, policy pulumi.CustomResourceState
	// force deletes the keys which were renewed too
	if err := alibabaPlugin.register(p, "alicloud:ram/user:User", name, pulumi.Map{"name": user, "comments": pulumi.String("cwcloud"), "force": pulumi.Bool(true)}, &u); err != nil {
		return err
	}
	if err := alibabaPlugin.register(p, "alicloud:ram/policy:Policy", name, pulumi.Map{
		"policyName": pulumi.String("policy-" + name), "policyDocument": pulumi.String(py.MustDumps(alibabaPolicy{"1", rules})), "force": pulumi.Bool(true),
	}, &policy); err != nil {
		return err
	}
	if err := alibabaPlugin.register(p, "alicloud:ram/userPolicyAttachment:UserPolicyAttachment", name, pulumi.Map{
		"policyName": policy.ID(), "policyType": pulumi.String("Custom"), "userName": user,
	}, nil, pulumi.DependsOn([]pulumi.Resource{&u})); err != nil {
		return err
	}
	var key struct {
		pulumi.CustomResourceState
		Secret pulumi.StringOutput `pulumi:"secret"`
	}
	if err := alibabaPlugin.register(p, "alicloud:ram/accessKey:AccessKey", name, pulumi.Map{"userName": user}, &key,
		pulumi.DependsOn([]pulumi.Resource{&u}), pulumi.AdditionalSecretOutputs([]string{"secret"})); err != nil {
		return err
	}
	p.Export("access_key", key.ID())
	p.Export("secret_key", key.Secret)
	return nil
}

func (alibaba) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	return withKeys(userStack(name, email, func(p *pulumi.Context) error {
		var b struct {
			pulumi.CustomResourceState
			Endpoint pulumi.StringOutput `pulumi:"extranetEndpoint"`
		}
		if err := alibabaPlugin.register(p, "alicloud:oss/bucket:Bucket", name, pulumi.Map{"bucket": pulumi.String(name)}, &b); err != nil {
			return err
		}
		acl := []pulumi.ResourceOption{pulumi.DependsOn([]pulumi.Resource{&b})}
		if bucketType != "private" {
			// the new buckets refuse the public rights
			var block pulumi.CustomResourceState
			if err := alibabaPlugin.register(p, "alicloud:oss/bucketPublicAccessBlock:BucketPublicAccessBlock", name, pulumi.Map{
				"bucket": b.ID(), "blockPublicAccess": pulumi.Bool(false),
			}, &block); err != nil {
				return err
			}
			acl = []pulumi.ResourceOption{pulumi.DependsOn([]pulumi.Resource{&block})}
		}
		if err := alibabaPlugin.register(p, "alicloud:oss/bucketAcl:BucketAcl", name, pulumi.Map{"bucket": b.ID(), "acl": pulumi.String(bucketType)}, nil, acl...); err != nil {
			return err
		}
		p.Export("endpoint", pulumi.Sprintf("%s.%s", name, b.Endpoint))
		return alibabaKeys(p, name,
			alibabaRule{"Allow", []string{"oss:ListObjects", "oss:ListObjectVersions", "oss:GetBucketInfo", "oss:GetBucketLocation", "oss:ListMultipartUploads"}, []string{"acs:oss:*:*:" + name}},
			alibabaRule{"Allow", []string{"oss:GetObject*", "oss:PutObject*", "oss:DeleteObject*", "oss:AbortMultipartUpload", "oss:ListParts"}, []string{"acs:oss:*:*:" + name + "/*"}},
		)
	}, alibabaSettings(region)...).up(ctx))
}

// CreateRegistry creates a namespace in the registry of the region. As for AWS, the key
// gives the password of docker: aliyun cr GetAuthorizationToken --InstanceId ...
func (alibaba) CreateRegistry(ctx context.Context, email, name, region, registryType string) (py.Dict, error) {
	instances, err := ProviderInfos("alibaba", "registry_instances")
	if err != nil {
		return nil, fmt.Errorf("the registries of alibaba aren't configured: %w", err)
	}
	instance := py.AsStr(at(instances, region))
	if instance == "" {
		return nil, fmt.Errorf("registry_instances has no Container Registry instance for the region %s of alibaba", region)
	}
	res, err := alibabaCall(ctx, "cr."+region+".aliyuncs.com", "2018-12-01", "GetInstanceEndpoint", url.Values{"InstanceId": {instance}, "EndpointType": {"internet"}, "ModuleName": {"Registry"}})
	if err != nil {
		return nil, err
	}
	domain := py.AsStr(firstItem(res["Domains"])["Domain"])
	if domain == "" {
		return nil, fmt.Errorf("the Container Registry instance %s has no internet endpoint", instance)
	}
	visibility := "PUBLIC"
	if registryType == "private" {
		visibility = "PRIVATE"
	}
	return withKeys(userStack(name, email, func(p *pulumi.Context) error {
		if err := alibabaPlugin.register(p, "alicloud:cs/registryEnterpriseNamespace:RegistryEnterpriseNamespace", name, pulumi.Map{
			"instanceId": pulumi.String(instance), "name": pulumi.String(name), "autoCreate": pulumi.Bool(true), "defaultVisibility": pulumi.String(visibility),
		}, nil); err != nil {
			return err
		}
		p.Export("endpoint", pulumi.String(domain+"/"+name))
		return alibabaKeys(p, name,
			alibabaRule{"Allow", []string{"cr:GetAuthorizationToken"}, []string{"*"}},
			alibabaRule{"Allow", []string{"cr:PullRepository", "cr:PushRepository"}, []string{"acs:cr:*:*:repository/" + instance + "/" + name + "/*"}},
		)
	}, alibabaSettings(region)...).up(ctx))
}

func (alibaba) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	return renewAlibabaKey(ctx, bucketName(b), py.Val(b.AccessKey))
}

func (alibaba) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	return renewAlibabaKey(ctx, registryName(r), py.Val(r.AccessKey))
}

// renewAlibabaKey deletes the former key first: a user has two keys at most.
func renewAlibabaKey(ctx context.Context, name, oldKey string) (py.Dict, error) {
	user := "user-" + name
	ram := func(action string, params url.Values) (py.Dict, error) {
		return alibabaCall(ctx, "ram.aliyuncs.com", "2015-05-01", action, params)
	}
	if oldKey == "" {
		return nil, errors.New("the access key to replace is unknown")
	}
	if _, err := ram("DeleteAccessKey", url.Values{"UserName": {user}, "UserAccessKeyId": {oldKey}}); err != nil && !isNotFound(err) {
		return nil, err
	}
	res, err := ram("CreateAccessKey", url.Values{"UserName": {user}})
	if err != nil {
		return nil, err
	}
	return keys(at(res, "AccessKey", "AccessKeyId"), at(res, "AccessKey", "AccessKeySecret"))
}

var alibabaHost = regexp.MustCompile(`^[a-z0-9.-]+\.aliyuncs\.com$`)

// alibabaCall is a call to an API of Alibaba Cloud, signed with ACS3-HMAC-SHA256.
func alibabaCall(ctx context.Context, host, version, action string, params url.Values) (py.Dict, error) {
	id, secret := os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID"), os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET")
	if id == "" || secret == "" {
		return nil, errors.New("ALIBABA_CLOUD_ACCESS_KEY_ID and ALIBABA_CLOUD_ACCESS_KEY_SECRET aren't configured")
	}
	// the region comes from a request: the signed calls never leave Alibaba Cloud
	if !alibabaHost.MatchString(host) {
		return nil, fmt.Errorf("wrong region of alibaba: %q", host)
	}
	query := strings.ReplaceAll(params.Encode(), "+", "%20")
	header := alibabaSign(id, secret, host, version, action, query, util.RandomBytes(32), time.Now())
	return rest(ctx, "alibaba", http.MethodPost, "https://"+host+"/?"+query, header, nil)
}

func alibabaSign(id, secret, host, version, action, query, nonce string, now time.Time) map[string]string {
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return hex.EncodeToString(sum[:])
	}
	empty := hash("")
	header := map[string]string{
		"x-acs-action": action, "x-acs-content-sha256": empty, "x-acs-date": now.UTC().Format("2006-01-02T15:04:05Z"), "x-acs-signature-nonce": nonce, "x-acs-version": version,
	}
	names := []string{"host", "x-acs-action", "x-acs-content-sha256", "x-acs-date", "x-acs-signature-nonce", "x-acs-version"}
	var canonical strings.Builder
	for _, n := range names {
		v := header[n]
		if n == "host" {
			v = host
		}
		canonical.WriteString(n + ":" + v + "\n")
	}
	signed := strings.Join(names, ";")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("ACS3-HMAC-SHA256\n" + hash("POST\n/\n"+query+"\n"+canonical.String()+"\n"+signed+"\n"+empty)))
	header["Authorization"] = "ACS3-HMAC-SHA256 Credential=" + id + ",SignedHeaders=" + signed + ",Signature=" + hex.EncodeToString(mac.Sum(nil))
	return header
}

func (alibaba) CloudInitScript() string { return "cloud-init.yml" }

const alibabaDNSHost = "alidns.aliyuncs.com"

// alibabaDNS is Alibaba Cloud DNS.
type alibabaDNS struct{}

func (alibabaDNS) traits() dnsTraits { return dnsTraits{provider: "alibaba", plugin: alibabaPlugin} }

// settings: the service is global, the region only has to exist.
func (alibabaDNS) settings() ([]setting, error) { return alibabaSettings("cn-hangzhou"), nil }

func (alibabaDNS) zone(_ context.Context, name string) (dnsZone, error) {
	return dnsZone{name, name, name}, nil
}

func (alibabaDNS) records(ctx context.Context, z dnsZone) ([]dnsRecord, error) {
	var out []dnsRecord
	for page := 1; ; page++ {
		res, err := alibabaCall(ctx, alibabaDNSHost, "2015-01-09", "DescribeDomainRecords", url.Values{"DomainName": {z.id}, "PageNumber": {strconv.Itoa(page)}, "PageSize": {"500"}})
		if err != nil {
			return nil, err
		}
		items := py.AsList(at(res, "DomainRecords", "Record"))
		for _, i := range items {
			d := py.AsDict(i)
			kind := py.AsStr(d["Type"])
			out = append(out, dnsRecord{
				id: py.Str(d["RecordId"]), name: recordName(py.AsStr(d["RR"]), z.domain), kind: kind, ttl: d["TTL"], data: joinPriority(kind, d["Priority"], d["Value"], "MX"),
			})
		}
		if total, _ := strconv.Atoi(py.Str(res["TotalCount"])); len(items) == 0 || len(out) >= total {
			return out, nil
		}
	}
}

func (alibabaDNS) resource(z dnsZone, r dnsRecord) (string, pulumi.Map, error) {
	return "alicloud:dns/alidnsRecord:AlidnsRecord", fields(map[string]pulumi.Input{
		"domainName": pulumi.String(z.id), "rr": pulumi.String(relativeName(r.name, z.domain, "@")), "type": pulumi.String(r.kind), "ttl": input(r.ttl), "value": input(r.data),
	}), nil
}

func (alibabaDNS) remove(ctx context.Context, _ dnsZone, r dnsRecord) error {
	_, err := alibabaCall(ctx, alibabaDNSHost, "2015-01-09", "DeleteDomainRecord", url.Values{"RecordId": {r.id}})
	return err
}
