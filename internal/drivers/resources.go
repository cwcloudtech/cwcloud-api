package drivers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

// The resources are registered by their type with the core SDK of pulumi, rather than
// with the SDK of each provider. The stacks in production were created with these types,
// names, inputs and versions of the providers: a difference would replace or lose their
// resources. The plugins aren't in the image: see plugins.go.
var (
	awsPlugin        = plugin{name: "aws", version: "6.83.4"}
	gcpPlugin        = plugin{name: "gcp", version: "8.41.1"}
	openstackPlugin  = plugin{name: "openstack", version: "5.7.0"}
	cloudflarePlugin = plugin{name: "cloudflare", version: "5.49.1"}
	ovhPlugin        = plugin{name: "ovh", version: "1.6.0", url: "github://api.github.com/ovh/pulumi-ovh"}
	scalewayPlugin   = plugin{name: "scaleway", version: "1.65.0", url: "github://api.github.com/pulumiverse"}
	alibabaPlugin    = plugin{name: "alicloud", version: "4.0.2"}
	azurePlugin      = plugin{name: "azure-native", version: "3.32.2"}
	ionosPlugin      = plugin{name: "ionoscloud", version: "0.3.5", url: "github://api.github.com/ionos-cloud/pulumi-ionoscloud"}
	exoscalePlugin   = plugin{name: "exoscale", version: "0.66.1", url: "github://api.github.com/pulumiverse/pulumi-exoscale"}
	proxmoxPlugin    = plugin{name: "proxmoxve", version: "8.9.0", url: "github://api.github.com/muhlba91/pulumi-proxmoxve"}
)

type plugin struct{ name, version, url string }

func (p plugin) options(opts ...pulumi.ResourceOption) []pulumi.ResourceOption {
	opts = append(opts, pulumi.Version(p.version))
	if p.url != "" {
		opts = append(opts, pulumi.PluginDownloadURL(p.url))
	}
	return opts
}

// register creates a resource, its outputs being read into res.
func (p plugin) register(ctx *pulumi.Context, token, name string, in pulumi.Map, res pulumi.CustomResource, opts ...pulumi.ResourceOption) error {
	if res == nil {
		res = &pulumi.CustomResourceState{}
	}
	return ctx.RegisterResource(token, name, in, res, p.options(opts...)...)
}

func (p plugin) invoke(ctx *pulumi.Context, token string, args, res any) error {
	opts := []pulumi.InvokeOption{pulumi.Version(p.version)}
	if p.url != "" {
		opts = append(opts, pulumi.PluginDownloadURL(p.url))
	}
	return ctx.Invoke(token, args, res, opts...)
}

// fields is an input object without its nil values.
func fields(m map[string]pulumi.Input) pulumi.Map {
	out := pulumi.Map{}
	for k, v := range m {
		if v != nil {
			out[k] = v
		}
	}
	return out
}

// input is a value of the configuration or of a request as an input, nil when there's none.
func input(v any) pulumi.Input {
	if v = py.Deref(v); v == nil {
		return nil
	}
	return pulumi.Any(v)
}

type programKey struct{}

// CreateDNSRecords registers its records in the stack of the machine: the program of
// this stack goes through the context.
func inProgram(ctx context.Context, p *pulumi.Context) context.Context {
	return context.WithValue(ctx, programKey{}, p)
}

func program(ctx context.Context) (*pulumi.Context, error) {
	p, ok := ctx.Value(programKey{}).(*pulumi.Context)
	if !ok {
		return nil, errors.New("the DNS records of a machine are only created with its stack")
	}
	return p, nil
}

// machineRecords creates the DNS records of a machine with the driver of the zone.
func machineRecords(ctx context.Context, p *pulumi.Context, name string, environment py.Dict, ip any, zone string) error {
	d, err := ByDNSZone(zone)
	if err != nil {
		return err
	}
	_, err = d.CreateDNSRecords(inProgram(ctx, p), name, environment, ip, zone)
	return err
}

// record registers the A record "<name>" of the environment in a zone.
type record func(p *pulumi.Context, name, environment string, ip pulumi.Input, zone string) error

// eachRecord registers the record of the machine, and those of the subdomains of its
// environment.
func eachRecord(ctx context.Context, name string, environment py.Dict, ip any, zone string, register record) error {
	p, err := program(ctx)
	if err != nil {
		return err
	}
	path, err := Get(environment, "path")
	if err != nil {
		return err
	}
	subdomains, err := Get(environment, "subdomains")
	if err != nil {
		return err
	}
	names := []string{name}
	for _, s := range util.SplitList(subdomains) {
		names = append(names, py.Str(s)+"."+name)
	}
	for _, n := range names {
		if err := register(p, n, py.Str(path), input(ip), zone); err != nil {
			return err
		}
	}
	return nil
}

func logDomain(p *pulumi.Context, provider, name, environment, zone string) {
	logger.Infof(p.Context(), "[register_domain][%s] register domain %s.%s.%s", provider, name, environment, zone)
}

func cloudflareRecord(p *pulumi.Context, name, environment string, ip pulumi.Input, zone string) error {
	name += "." + environment
	logDomain(p, "cloudflare", name, environment, zone)
	id, err := ZoneID(zone)
	if err != nil {
		return err
	}
	if py.IsEmpty(id) {
		z, err := cloudflareDNS{}.zone(p.Context(), zone)
		if err != nil {
			logger.Errorf(p.Context(), "[dns_zones][register_cloudflare_domain] No zone id found for root_dns_zone = %s: %v", zone, err)
			return nil
		}
		id = z.id
	}
	return cloudflarePlugin.register(p, "cloudflare:index/record:Record", name, pulumi.Map{
		"zoneId": input(id), "name": pulumi.String(name), "value": ip, "type": pulumi.String("A"), "ttl": pulumi.Int(3600),
	}, nil)
}

func scalewayRecord(p *pulumi.Context, name, environment string, ip pulumi.Input, zone string) error {
	logDomain(p, "scaleway", name, environment, zone)
	return scalewayPlugin.register(p, "scaleway:index/domainRecord:DomainRecord", name, pulumi.Map{
		"name": pulumi.String(name), "data": ip, "dnsZone": pulumi.String(environment + "." + zone), "ttl": pulumi.Int(3600), "type": pulumi.String("A"),
	}, nil)
}

func ovhRecord(p *pulumi.Context, name, environment string, ip pulumi.Input, zone string) error {
	logDomain(p, "ovh", name, environment, zone)
	name += "." + environment
	return ovhPlugin.register(p, "ovh:Domain/zoneRecord:ZoneRecord", name, pulumi.Map{
		"fieldtype": pulumi.String("A"), "subdomain": pulumi.String(name), "target": ip, "ttl": pulumi.Int(3600), "zone": pulumi.String(zone),
	}, nil)
}

// awsHostedZone is the zone_id of the zone, the dns_hosted_zone_id of the whole
// configuration, or the id of the zone which has this name.
func awsHostedZone(ctx context.Context, zone string) (any, error) {
	id, err := ZoneID(zone)
	if err != nil || py.IsNotEmpty(id) {
		return id, err
	}
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	if py.IsNotEmptyKey(c, "dns_hosted_zone_id") {
		return c["dns_hosted_zone_id"], nil
	}
	client, err := route53Client(ctx)
	if err != nil {
		return nil, err
	}
	return route53Zone(ctx, client, zone)
}

func awsRecord(p *pulumi.Context, name, environment string, ip pulumi.Input, zone string) error {
	logDomain(p, "aws", name, environment, zone)
	name += "." + environment
	hostedZone, err := awsHostedZone(p.Context(), zone)
	if err != nil {
		return err
	}
	return awsPlugin.register(p, "aws:route53/record:Record", name, fields(map[string]pulumi.Input{
		"zoneId": input(hostedZone), "name": pulumi.String(name), "type": pulumi.String("A"), "ttl": pulumi.Int(300), "records": pulumi.Array{ip},
	}), nil)
}

// userData is the cloud-init script of the context, with the line ends which the file
// had when it was read back.
func userData(ctx context.Context) (pulumi.String, error) {
	s := CloudInit(ctx)
	if s == "" {
		return "", errors.New("the machine has no cloud-init script")
	}
	return pulumi.String(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)), nil
}

// machineStack is the stack of a machine: it's named after it, in the project of its environment.
func machineStack(name string, environment py.Dict, program pulumi.RunFunc) (stackRun, error) {
	path, err := Get(environment, "path")
	return stackRun{stack: name, project: ProjectName(py.Str(path)), program: program}, err
}

// userStack is the stack of a bucket or of a registry, in the project of its owner.
func userStack(name, email string, program pulumi.RunFunc, config ...setting) stackRun {
	return stackRun{stack: name, project: ProjectName(email), program: program, config: config}
}

// instanceState translates the state of a machine, starting when it's unknown.
func instanceState(states map[string]string, server py.Dict) string {
	if s := server["state"]; py.IsNotEmpty(s) {
		if v, ok := states[strings.ToLower(py.Str(s))]; ok {
			return v
		}
	}
	return "starting"
}

// customRecord is the answer of the creation of a DNS record.
func customRecord(name, zone, recordType string, ttl, data any) py.Dict {
	return py.Dict{"record": name, "zone": zone, "type": recordType, "ttl": ttl, "data": data}
}

func deletedRecord(id any, name, zone string) py.Dict {
	return py.Dict{"id": id, "record": name, "zone": zone}
}

// withoutDigits is the region of a zone of OVH: GRA11 -> GRA.
func withoutDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}
		return r
	}, s)
}

func projectFromEnv(name string) (string, error) {
	v := py.Env(name, "")
	if v == "" {
		return "", fmt.Errorf("%s isn't configured", name)
	}
	return v, nil
}

func errNoZone(zone string) error { return fmt.Errorf("the DNS zone %s doesn't exist", zone) }
