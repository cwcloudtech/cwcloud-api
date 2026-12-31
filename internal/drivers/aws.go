package drivers

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() { Register("AwsDriver", func() ProviderDriver { return amazon{} }) }

type amazon struct{ managedDNS[route53DNS] }

// CreateDNSRecords keeps the records that the stacks in production have.
func (amazon) CreateDNSRecords(ctx context.Context, name string, environment py.Dict, ip any, zone string) (any, error) {
	return nil, eachRecord(ctx, name, environment, ip, zone, awsRecord)
}

// explicitProvider is the provider of a stack which has its own one, in addition to the
// configuration. Its options which aren't strings are encoded in JSON.
func explicitProvider(p *pulumi.Context, name, region string) (pulumi.ProviderResource, error) {
	id, _ := awsEnv("ACCESS_KEY_ID")
	secret, _ := awsEnv("SECRET_ACCESS_KEY")
	var provider struct{ pulumi.ProviderResourceState }
	err := awsPlugin.register(p, "pulumi:providers:aws", name, pulumi.Map{
		"region": pulumi.String(region), "accessKey": pulumi.ToSecret(pulumi.String(id)), "secretKey": pulumi.ToSecret(pulumi.String(secret)),
		"skipCredentialsValidation": pulumi.String("false"), "skipRegionValidation": pulumi.String("true"),
	}, &provider, pulumi.AdditionalSecretOutputs([]string{"accessKey", "secretKey", "token"}))
	return &provider, err
}

func (amazon) CreateInstance(ctx context.Context, name string, environment py.Dict, region, zone, instanceType, image string, generateDNS any, rootDNSZone string) (py.Dict, error) {
	run, err := machineStack(name, environment, func(p *pulumi.Context) error {
		sg, err := SpecificConfig(ctx, "aws", "sg", region, zone)
		if err != nil {
			return err
		}
		subnet, err := SpecificConfig(ctx, "aws", "subnet", region, zone)
		if err != nil {
			return err
		}
		script, err := userData(ctx)
		if err != nil {
			return err
		}
		provider, err := explicitProvider(p, "instance-provider", region)
		if err != nil {
			return err
		}
		var eip struct {
			pulumi.CustomResourceState
			PublicIP pulumi.StringOutput `pulumi:"publicIp"`
		}
		if err := awsPlugin.register(p, "aws:ec2/eip:Eip", name, pulumi.Map{"tags": pulumi.Map{"Name": pulumi.String("ip-" + name)}}, &eip); err != nil {
			return err
		}
		var instance pulumi.CustomResourceState
		if err := awsPlugin.register(p, "aws:ec2/instance:Instance", name, fields(map[string]pulumi.Input{
			"instanceType": pulumi.String(instanceType), "availabilityZone": pulumi.String(region + zone), "associatePublicIpAddress": pulumi.Bool(true),
			"ami": pulumi.String(image), "subnetId": input(subnet), "vpcSecurityGroupIds": pulumi.Array{input(sg)},
			"tags": pulumi.Map{"Name": pulumi.String(name)}, "userData": script,
		}), &instance, pulumi.Provider(provider)); err != nil {
			return err
		}
		if err := awsPlugin.register(p, "aws:ec2/eipAssociation:EipAssociation", "associating-"+name, pulumi.Map{"instanceId": instance.ID(), "allocationId": eip.ID()}, nil); err != nil {
			return err
		}
		if py.IsTrue(generateDNS) {
			if err := machineRecords(ctx, p, name, environment, eip.PublicIP, rootDNSZone); err != nil {
				return err
			}
		}
		p.Export("public_ip", eip.PublicIP)
		return nil
	})
	if err != nil {
		return nil, err
	}
	run.config = append(awsSettings(region), cloudflareSetting()...)
	return ipOf(run.up(ctx))
}

func (amazon) RefreshInstance(context.Context, string, py.Dict, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (amazon) GetServerState(server py.Dict) string {
	return instanceState(map[string]string{"running": "running", "shutting-down": "stopped", "stopping": "stopped", "stopped": "stopped", "terminated": "deleted"}, server)
}

func ec2Client(ctx context.Context, region string) (*ec2.Client, error) {
	c, err := awsConfig(ctx, region)
	return ec2.NewFromConfig(c), err
}

func (amazon) GetVirtualMachine(ctx context.Context, region, _, name string) (py.Dict, error) {
	c, err := ec2Client(ctx, region)
	if err != nil {
		return nil, err
	}
	res, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: []types.Filter{{Name: aws.String("tag:Name"), Values: []string{name}}}})
	if err != nil || len(res.Reservations) == 0 || len(res.Reservations[0].Instances) == 0 {
		return nil, err
	}
	i := res.Reservations[0].Instances[0]
	server := py.Dict{"id": aws.ToString(i.InstanceId), "state": nil}
	if i.State != nil {
		server["state"] = string(i.State.Name)
	}
	return server, nil
}

func (amazon) UpdateVirtualMachineStatus(ctx context.Context, region, _ string, id any, action string) error {
	logger.Infof(ctx, "[AwsDriver][update_virtual_machine_status] Updating instance %s status with action %s", py.Str(id), action)
	c, err := ec2Client(ctx, region)
	if err != nil {
		return err
	}
	ids := []string{py.Str(id)}
	switch action {
	case "poweroff":
		_, err = c.StopInstances(ctx, &ec2.StopInstancesInput{InstanceIds: ids})
	case "reboot":
		_, err = c.RebootInstances(ctx, &ec2.RebootInstancesInput{InstanceIds: ids})
	case "poweron":
		_, err = c.StartInstances(ctx, &ec2.StartInstancesInput{InstanceIds: ids})
	}
	return err
}

func (amazon) CreateBucket(ctx context.Context, email, name, region, bucketType string) (py.Dict, error) {
	_, err := userStack(name, email, func(p *pulumi.Context) error {
		in := pulumi.Map{"hostedZoneId": pulumi.String(region), "tags": pulumi.Map{"Name": pulumi.String(name)}}
		if bucketType == "private" {
			in["acl"] = pulumi.String(bucketType)
		}
		return awsPlugin.register(p, "aws:s3/bucket:Bucket", name, in, nil)
	}, awsSettings(region)...).up(ctx)
	if err != nil {
		// not fatal when the bucket has been created
		logger.Errorf(ctx, "[AwsDriver][create_bucket] unexpected exception : e = %v", err)
	}
	bucket, nameErr := awsBucketName(ctx, name, region)
	if nameErr != nil {
		return nil, nameErr
	}
	if bucket == "" && err != nil {
		return nil, err
	}
	id, secret, err := createAWSUser(ctx, name, region, awsBucketName, bucketPolicy)
	if err != nil {
		return nil, err
	}
	return py.Dict{"endpoint": bucket + ".s3." + region + ".amazonaws.com/", "access_key": id, "secret_key": secret, "status": "active"}, nil
}

func (amazon) RefreshBucket(ctx context.Context, email, name string) (py.Dict, error) {
	logger.Infof(ctx, "[AwsDriver][refresh_bucket] user_email = %s, hashed_bucket_name = %s", email, name)
	return py.Dict{}, nil
}

func (amazon) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	return renewAWSKey(ctx, util.Rehash(py.Val(b.Name), b.Hash), b.AccessKey)
}

func (amazon) DeleteBucket(ctx context.Context, b *models.Bucket, email string) error {
	name := util.Rehash(py.Val(b.Name), b.Hash)
	if err := DestroyStack(ctx, name, email); err != nil {
		return err
	}
	return deleteAWSUser(ctx, name)
}

func (amazon) CreateRegistry(ctx context.Context, email, name, region, _ string) (py.Dict, error) {
	out, err := userStack(name, email, func(p *pulumi.Context) error {
		provider, err := explicitProvider(p, "registry-provider", region)
		if err != nil {
			return err
		}
		var r struct {
			pulumi.CustomResourceState
			URL pulumi.StringOutput `pulumi:"repositoryUrl"`
		}
		if err := awsPlugin.register(p, "aws:ecr/repository:Repository", name, pulumi.Map{"tags": pulumi.Map{"Name": pulumi.String(name)}}, &r, pulumi.Provider(provider)); err != nil {
			return err
		}
		p.Export("endpoint", r.URL)
		return nil
	}, awsSettings(region)...).up(ctx)
	if err != nil {
		return nil, err
	}
	id, secret, err := createAWSUser(ctx, name, region, awsRegistryName, registryPolicy)
	if err != nil {
		return nil, err
	}
	endpoint, err := output(out, "endpoint")
	return py.Dict{"endpoint": endpoint, "access_key": id, "secret_key": secret, "status": "active"}, err
}

func (amazon) RefreshRegistry(ctx context.Context, email, name string) (py.Dict, error) {
	logger.Infof(ctx, "[AwsDriver][refresh_registry] user_email = %s, hashed_registry_name = %s", email, name)
	return py.Dict{}, nil
}

func (amazon) UpdateRegistryCredentials(ctx context.Context, r *models.Registry) (py.Dict, error) {
	return renewAWSKey(ctx, util.Rehash(py.Val(r.Name), r.Hash), r.AccessKey)
}

func (amazon) DeleteRegistry(ctx context.Context, r *models.Registry, email string) error {
	name := registryName(r)
	if err := deleteAWSUser(ctx, name); err != nil {
		return err
	}
	// the stack can't delete a repository which has images
	if err := deleteAWSRepository(ctx, name, py.Val(r.Region)); err != nil {
		return err
	}
	return DestroyStack(ctx, name, email)
}

func (amazon) CloudInitScript() string { return "cloud-init.yml" }

// The region of route 53, whatever the one of the resources.
const route53Region = "us-east-1"

func route53Client(ctx context.Context) (*route53.Client, error) {
	c, err := awsConfig(ctx, "")
	return route53.NewFromConfig(c), err
}

// route53Zone is the id of a hosted zone: the zone_id of the configuration, or the one
// which has this name, the public one first.
func route53Zone(ctx context.Context, c *route53.Client, zone string) (string, error) {
	id, err := ZoneID(zone)
	if err != nil {
		return "", err
	}
	if py.IsNotEmpty(id) {
		return py.Str(id), nil
	}
	// the zones are sorted from this name, which may not exist
	res, err := c.ListHostedZonesByName(ctx, &route53.ListHostedZonesByNameInput{DNSName: &zone})
	if err != nil {
		return "", err
	}
	found := ""
	for _, z := range res.HostedZones {
		if strings.TrimSuffix(aws.ToString(z.Name), ".") != strings.TrimSuffix(zone, ".") {
			continue
		}
		id := strings.TrimPrefix(aws.ToString(z.Id), "/hostedzone/")
		if z.Config == nil || !z.Config.PrivateZone {
			return id, nil
		}
		if found == "" {
			found = id
		}
	}
	if found == "" {
		return "", errNoZone(zone)
	}
	return found, nil
}

var octal = regexp.MustCompile(`\\[0-3][0-7]{2}`)

// route53Name is the name of a record, whose special characters are given in octal: \052 is *.
func route53Name(r r53types.ResourceRecordSet) string {
	return octal.ReplaceAllStringFunc(strings.TrimSuffix(aws.ToString(r.Name), "."), func(s string) string {
		n, _ := strconv.ParseUint(s[1:], 8, 8)
		return string([]byte{byte(n)})
	})
}

// route53DNS is the DNS of AWS.
type route53DNS struct{}

func (route53DNS) traits() dnsTraits {
	return dnsTraits{provider: "aws", plugin: awsPlugin, project: "PULUMI_AWS_PROJECT_NAME", sets: true, legacy: true}
}

func (route53DNS) settings() ([]setting, error) { return awsSettings(route53Region), nil }

func (route53DNS) zone(ctx context.Context, name string) (dnsZone, error) {
	c, err := route53Client(ctx)
	if err != nil {
		return dnsZone{}, err
	}
	id, err := route53Zone(ctx, c, name)
	return dnsZone{name, name, id}, err
}

func (route53DNS) records(ctx context.Context, z dnsZone) ([]dnsRecord, error) {
	c, err := route53Client(ctx)
	if err != nil {
		return nil, err
	}
	var out []dnsRecord
	pages := route53.NewListResourceRecordSetsPaginator(c, &route53.ListResourceRecordSetsInput{HostedZoneId: &z.id})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range page.ResourceRecordSets {
			values := make([]any, len(r.ResourceRecords))
			for i, v := range r.ResourceRecords {
				values[i] = aws.ToString(v.Value)
			}
			// those of the routing policies have an identifier, and are never made here
			record := dnsRecord{name: route53Name(r), kind: string(r.Type), ttl: "-", data: values, raw: r, foreign: r.SetIdentifier != nil}
			parts := []string{record.kind, record.name}
			if record.foreign {
				parts = append(parts, *r.SetIdentifier)
			}
			record.id = recordID(z.name, parts...)
			if r.TTL != nil {
				record.ttl = *r.TTL
			}
			if r.AliasTarget != nil {
				record.data = []any{aws.ToString(r.AliasTarget.DNSName)}
			}
			out = append(out, record)
		}
	}
	return out, nil
}

func (route53DNS) resource(z dnsZone, r dnsRecord) (string, pulumi.Map, error) {
	value := input(r.data)
	if s, ok := r.data.(string); ok && r.kind == "TXT" { // the plugin adds the outer quotes
		s = quotedTXT(s)
		value = pulumi.String(strings.ReplaceAll(s[1:len(s)-1], `" "`, `""`))
	}
	return "aws:route53/record:Record", fields(map[string]pulumi.Input{
		"zoneId": pulumi.String(z.id), "name": pulumi.String(r.name), "type": pulumi.String(r.kind), "ttl": input(r.ttl), "records": pulumi.Array{value},
	}), nil
}

func (route53DNS) remove(ctx context.Context, z dnsZone, r dnsRecord) error {
	c, err := route53Client(ctx)
	if err != nil {
		return err
	}
	set := r.raw.(r53types.ResourceRecordSet)
	_, err = c.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{HostedZoneId: &z.id, ChangeBatch: &r53types.ChangeBatch{
		Changes: []r53types.Change{{Action: r53types.ChangeActionDelete, ResourceRecordSet: &set}},
	}})
	return err
}
