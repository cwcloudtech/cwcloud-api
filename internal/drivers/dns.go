package drivers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/auto"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optdestroy"
	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/py"
)

type (
	// dnsZone is a zone at its provider. Its name is the one of the configuration.
	dnsZone struct{ name, domain, id string }

	// dnsRecord is a record at its provider. Its name is the full one.
	dnsRecord struct {
		id, name, kind string
		ttl, data      any
		raw            any  // what the provider needs to delete it
		foreign        bool // it can't have been made here
	}

	// dnsTraits is what changes between the providers.
	dnsTraits struct {
		provider string
		plugin   plugin
		// project is the variable with the project of the stacks
		project string
		// sets tells that a name has a single record of each type, with several values
		sets bool
		// legacy tells that the stacks made before the version 4.0.18 are named after
		// the record only, whatever its type
		legacy bool
	}

	// dnsBackend is the DNS of a provider.
	dnsBackend interface {
		traits() dnsTraits
		settings() ([]setting, error)
		zone(ctx context.Context, name string) (dnsZone, error)
		records(ctx context.Context, z dnsZone) ([]dnsRecord, error)
		// resource is the type and the inputs of a record. A single value is given, which
		// is an input of pulumi for the record of a machine.
		resource(z dnsZone, r dnsRecord) (string, pulumi.Map, error)
		remove(ctx context.Context, z dnsZone, r dnsRecord) error
	}

	// managedDNS gives the methods of a driver from the DNS of its provider. Each custom
	// record has its own stack.
	managedDNS[B dnsBackend] struct{}
)

var errNoRecord = errs.New(http.StatusNotFound, "dns_record_not_found", "the DNS record doesn't exist")

func errRecordExists(kind, name string) error {
	return errs.New(http.StatusConflict, "dns_record_already_exists", "the "+kind+" record "+name+" already exists")
}

func errRecordType(kind string) error {
	return errs.New(http.StatusBadRequest, "dns_record_type_not_supported", "the type "+kind+" isn't supported by this provider")
}

func (managedDNS[B]) ListDNSRecords(ctx context.Context) ([]any, error) {
	var b B
	zones, err := ProviderDNSZones(b.traits().provider)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, name := range zones {
		z, err := b.zone(ctx, py.Str(name))
		if err != nil {
			return nil, err
		}
		records, err := b.records(ctx, z)
		if err != nil {
			return nil, err
		}
		for _, r := range records {
			out = append(out, py.Dict{"id": r.id, "zone": z.name, "record": r.name, "type": r.kind, "ttl": r.ttl, "data": r.data})
		}
	}
	return out, nil
}

func (managedDNS[B]) CreateCustomDNSRecord(ctx context.Context, name, zone, recordType string, ttl, data any) (any, error) {
	var b B
	z, err := b.zone(ctx, zone)
	if err != nil {
		return nil, err
	}
	r := dnsRecord{name: recordName(name, z.domain), kind: recordType, ttl: ttl, data: strings.TrimSpace(py.Str(data))}
	existing, err := b.records(ctx, z)
	if err != nil {
		return nil, err
	}
	t := b.traits()
	for _, e := range existing {
		if e.kind == r.kind && strings.EqualFold(e.name, r.name) && (t.sets || recordValue(e) == recordValue(r)) {
			return nil, errRecordExists(r.kind, r.name)
		}
	}
	token, in, err := b.resource(z, r)
	if err != nil {
		return nil, err
	}
	config, err := b.settings()
	if err != nil {
		return nil, err
	}
	// the state may have a record which was deleted elsewhere: it's refreshed
	if _, err := (stackRun{stack: t.stack(r), project: dnsProject(t), config: config, program: func(p *pulumi.Context) error {
		return t.plugin.register(p, token, r.name, in, nil)
	}}).up(ctx, optup.ProgressStreams(os.Stdout), optup.Refresh()); err != nil {
		return nil, err
	}
	return customRecord(name, zone, recordType, ttl, data), nil
}

// DeleteDNSRecords deletes the record which has this id, with its stack if it was made here.
func (managedDNS[B]) DeleteDNSRecords(ctx context.Context, id any, name, zone string) (any, error) {
	var b B
	z, err := b.zone(ctx, zone)
	if err != nil {
		return nil, err
	}
	find := func() (*dnsRecord, error) {
		records, err := b.records(ctx, z)
		for i := range records {
			if records[i].id == py.Str(id) {
				return &records[i], err
			}
		}
		return nil, err
	}
	r, err := find()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errNoRecord
	}
	if !r.foreign {
		if err := deleteStacks(ctx, b, *r); err != nil {
			return nil, err
		}
		if r, err = find(); err != nil {
			return nil, err
		}
	}
	if r != nil {
		if err := b.remove(ctx, z, *r); err != nil {
			return nil, err
		}
	}
	return deletedRecord(id, name, zone), nil
}

// CreateDNSRecords gives a machine its records, whatever its provider: its stack has
// another provider of pulumi, with the credentials of the DNS.
func (managedDNS[B]) CreateDNSRecords(ctx context.Context, name string, environment py.Dict, ip any, zone string) (any, error) {
	var b B
	z, err := b.zone(ctx, zone)
	if err != nil {
		return nil, err
	}
	p, err := program(ctx)
	if err != nil {
		return nil, err
	}
	config, err := b.settings()
	if err != nil {
		return nil, err
	}
	t := b.traits()
	in, secrets := pulumi.Map{}, []string{}
	for _, c := range config {
		if !c.ok {
			return nil, errNoSetting(c.key)
		}
		k := c.key[strings.Index(c.key, ":")+1:]
		in[k] = pulumi.ToSecret(pulumi.String(c.value))
		secrets = append(secrets, k)
	}
	var provider struct{ pulumi.ProviderResourceState }
	if err := t.plugin.register(p, "pulumi:providers:"+t.plugin.name, "dns-provider", in, &provider, pulumi.AdditionalSecretOutputs(secrets)); err != nil {
		return nil, err
	}
	return nil, eachRecord(ctx, name, environment, ip, zone, func(p *pulumi.Context, name, environment string, ip pulumi.Input, zone string) error {
		logDomain(p, t.provider, name, environment, zone)
		name += "." + environment
		token, in, err := b.resource(z, dnsRecord{name: recordName(name, z.domain), kind: "A", ttl: 300, data: ip})
		if err != nil {
			return err
		}
		return t.plugin.register(p, token, name, in, nil, pulumi.Provider(&provider))
	})
}

// dnsProject is the project of the stacks of the custom records.
func dnsProject(t dnsTraits) string {
	if t.project == "" {
		return "dns-records"
	}
	return py.EnvOr(t.project, "dns-records")
}

// stack is the name of the stack of a record. It has its value where a name can have
// several records of the same type.
func (t dnsTraits) stack(r dnsRecord) string {
	name := strings.ToLower(r.name + "-" + r.kind)
	if !t.sets {
		sum := sha256.Sum256([]byte(recordValue(r)))
		name += "-" + hex.EncodeToString(sum[:4])
	}
	return recordStack(name)
}

// recordValue is the value of a record without what the providers change.
func recordValue(r dnsRecord) string {
	s := strings.Trim(strings.TrimSpace(py.Str(r.data)), `"`)
	if r.kind == "TXT" {
		return s
	}
	return strings.ToLower(strings.TrimSuffix(s, "."))
}

// recordName is the full name of a record: "@" or nothing is the domain itself.
func recordName(name, domain string) string {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".")
	switch {
	case name == "" || name == "@":
		return domain
	case name == domain || strings.HasSuffix(name, "."+domain):
		return name
	}
	return name + "." + domain
}

// relativeName is the name of a record in its domain, or root for the domain itself.
func relativeName(name, domain, root string) string {
	if strings.EqualFold(name, domain) {
		return root
	}
	return strings.TrimSuffix(name, "."+domain)
}

var notInStackName = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// recordStack is a valid name of stack: 100 characters at most, and no wildcard.
func recordStack(name string) string {
	s := notInStackName.ReplaceAllString(strings.ReplaceAll(name, "*", "wildcard"), "_")
	if len(s) > 100 {
		sum := sha256.Sum256([]byte(name))
		s = s[:83] + "-" + hex.EncodeToString(sum[:8])
	}
	return s
}

// recordID identifies a record among those of all the zones, for the providers whose
// records don't have any id.
func recordID(zone string, parts ...string) string { return zone + "/" + strings.Join(parts, "/") }

const txtMax = 255

// txtParts cuts the text of a TXT record in strings of 255 bytes at most.
func txtParts(text string) []string {
	var parts []string
	for len(text) > txtMax {
		parts, text = append(parts, text[:txtMax]), text[txtMax:]
	}
	return append(parts, text)
}

func isQuoted(s string) bool {
	return len(s) > 1 && strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`)
}

// quotedTXT is the text of a TXT record between quotes, as in a zone file. It's left as
// it is when it already has them.
func quotedTXT(text string) string {
	if isQuoted(text) {
		return text
	}
	parts := txtParts(text)
	for i, p := range parts {
		parts[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) + `"`
	}
	return strings.Join(parts, " ")
}

// joinPriority is the value of a record whose priority is apart.
func joinPriority(kind string, priority, content any, kinds ...string) any {
	for _, k := range kinds {
		if kind == k && priority != nil {
			return py.Str(priority) + " " + py.Str(content)
		}
	}
	return content
}

var errOtherRecord = errors.New("the stack has another record")

// destroyRecord deletes the stack of a record, and does nothing when it doesn't exist.
// With a kind, a stack whose record has another type is left. It's replaced by the tests.
var destroyRecord = func(ctx context.Context, r stackRun, kind string) error {
	r.op, r.open = "select_stack", auto.SelectStackInlineSource
	err := r.with(ctx, func(ctx context.Context, s auto.Stack) error {
		if kind != "" {
			out, err := s.Outputs(ctx)
			if err != nil {
				return err
			}
			if d, _ := out["record"].Value.(map[string]any); d["type"] != kind {
				return errOtherRecord
			}
		}
		if _, err := s.Destroy(ctx, optdestroy.ProgressStreams(os.Stdout)); err != nil {
			return err
		}
		return s.Workspace().RemoveStack(ctx, s.Name())
	})
	if errors.Is(err, errOtherRecord) || auto.IsSelectStack404Error(err) {
		return nil
	}
	return err
}

// deleteStacks deletes the stack of a record, if it was made here.
func deleteStacks(ctx context.Context, b dnsBackend, r dnsRecord) error {
	config, err := b.settings()
	if err != nil {
		return err
	}
	t := b.traits()
	run := stackRun{stack: t.stack(r), project: dnsProject(t), config: config}
	if err := destroyRecord(ctx, run, ""); err != nil {
		return err
	}
	if run.stack = r.name; !t.legacy || recordStack(r.name) != r.name { // it couldn't have a stack
		return nil
	}
	return destroyRecord(ctx, run, r.kind)
}
