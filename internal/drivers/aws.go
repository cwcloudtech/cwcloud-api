package drivers

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/pulumi/pulumi/sdk/v3/go/auto"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/adapters/cache"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

func init() { Register("AwsDriver", func() ProviderDriver { return amazon{} }) }

type amazon struct{}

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
	res, err := c.DescribeInstances(ctx, &ec2.DescribeInstancesInput{Filters: []types.Filter{{Name: aws.String(nameTagFilter), Values: []string{name}}}})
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
	if err := cache.Default().Put(ctx, "aws_bucket_"+name, bucket, 24*time.Hour); err != nil {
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
	return deleteAWSUser(ctx, name, py.Val(b.Region), "aws_bucket_"+name, b.AccessKey)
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
	registry, err := awsRegistryName(ctx, name, region)
	if err != nil {
		return nil, err
	}
	if err := cache.Default().Put(ctx, "aws_registry_"+name, registry, 24*time.Hour); err != nil {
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
	name := util.Rehash(py.Val(r.Name), r.Hash)
	if err := DestroyStack(ctx, name, email); err != nil {
		return err
	}
	return deleteAWSUser(ctx, name, py.Val(r.Region), "aws_registry_"+name, r.AccessKey)
}

func (amazon) CloudInitScript() string { return "cloud-init.yml" }

// The custom records have a stack each, named after them, in the region of route 53.
const route53Region = "us-east-1"

func (amazon) CreateCustomDNSRecord(ctx context.Context, name, zone, recordType string, ttl, data any) (any, error) {
	project, err := projectFromEnv("PULUMI_AWS_PROJECT_NAME")
	if err != nil {
		return nil, err
	}
	fqdn := name + "." + zone
	_, err = stackRun{stack: fqdn, project: project, op: "create_stack", open: auto.NewStackInlineSource, config: awsSettings(route53Region), program: func(p *pulumi.Context) error {
		var z struct {
			ZoneID string `pulumi:"zoneId"`
		}
		if err := awsPlugin.invoke(p, "aws:route53/getZone:getZone", struct {
			Name        string `pulumi:"name"`
			PrivateZone bool   `pulumi:"privateZone"`
		}{Name: zone}, &z); err != nil {
			return err
		}
		var r struct {
			pulumi.CustomResourceState
			FQDN pulumi.StringOutput `pulumi:"fqdn"`
		}
		in := fields(map[string]pulumi.Input{
			"zoneId": pulumi.String(z.ZoneID), "name": pulumi.String(name), "type": pulumi.String(recordType), "ttl": input(ttl), "records": pulumi.Array{input(data)},
		})
		if err := awsPlugin.register(p, "aws:route53/record:Record", fqdn, in, &r); err != nil {
			return err
		}
		p.Export("record", exported(in, r.URN(), r.ID(), pulumi.Map{"zone_id": in["zoneId"], "fqdn": r.FQDN}, "zoneId"))
		return nil
	}}.up(ctx, optup.ProgressStreams(os.Stdout))
	if err != nil {
		return nil, err
	}
	return customRecord(name, zone, recordType, ttl, data), nil
}

// exported describes a record in the outputs of its stack: its inputs, except those of
// skip, and more.
func exported(in pulumi.Map, urn pulumi.URNOutput, id pulumi.IDOutput, more pulumi.Map, skip string) pulumi.Map {
	out := pulumi.Map{"urn": urn, "id": id}
	for k, v := range in {
		if k != skip {
			out[k] = v
		}
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

func (amazon) DeleteDNSRecords(ctx context.Context, id any, name, zone string) (any, error) {
	project, err := projectFromEnv("PULUMI_AWS_PROJECT_NAME")
	if err != nil {
		return nil, err
	}
	if err := (stackRun{stack: name, project: project, config: awsSettings(route53Region)}).destroy(ctx, true); err != nil {
		return nil, err
	}
	return deletedRecord(id, name, zone), nil
}

func (amazon) ListDNSRecords(ctx context.Context) ([]any, error) {
	conf, err := awsConfig(ctx, "")
	if err != nil {
		return nil, err
	}
	zones, err := ProviderDNSZones("aws")
	if err != nil {
		return nil, err
	}
	c := route53.NewFromConfig(conf)
	out := []any{}
	for _, zone := range zones {
		hosted, err := c.ListHostedZonesByName(ctx, &route53.ListHostedZonesByNameInput{DNSName: aws.String(py.Str(zone))})
		if err != nil {
			return nil, err
		}
		if len(hosted.HostedZones) == 0 {
			return nil, errNoZone(py.Str(zone))
		}
		res, err := c.ListResourceRecordSets(ctx, &route53.ListResourceRecordSetsInput{HostedZoneId: hosted.HostedZones[0].Id})
		if err != nil {
			return nil, err
		}
		for i, r := range res.ResourceRecordSets {
			record := py.Dict{"id": i, "zone": zone, "record": strings.TrimSuffix(aws.ToString(r.Name), "."), "type": string(r.Type), "ttl": "-"}
			if r.TTL != nil {
				record["ttl"] = *r.TTL
			}
			values := make([]any, len(r.ResourceRecords))
			for j, v := range r.ResourceRecords {
				values[j] = aws.ToString(v.Value)
			}
			switch r.Type {
			case r53types.RRTypeA, r53types.RRTypeNs, r53types.RRTypeSoa, r53types.RRTypeCname:
				record["data"] = values
				if r.Type == r53types.RRTypeA && r.AliasTarget != nil {
					record["data"] = aws.ToString(r.AliasTarget.DNSName)
				}
				out = append(out, record)
			}
		}
	}
	return out, nil
}
