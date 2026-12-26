package drivers

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/py"
)

const awsRecordSet = "<ResourceRecordSet><Name>%s.</Name><Type>%s</Type><TTL>60</TTL><ResourceRecords><ResourceRecord><Value>%s</Value></ResourceRecord></ResourceRecords></ResourceRecordSet>"

// route53Server has a private zone before the public one, one which isn't asked, and two
// pages of records.
func route53Server(t *testing.T, calls *[]string) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*calls = append(*calls, r.Method+" "+r.URL.Path+" "+string(b))
		switch {
		case strings.HasSuffix(r.URL.Path, "/hostedzonesbyname"):
			zones := ""
			for _, z := range [][3]string{{"ZPRIV", "a.aws.io.", "true"}, {"Z1", "a.aws.io.", "false"}, {"Z2", "b.aws.io.", "false"}} {
				zones += fmt.Sprintf("<HostedZone><Id>/hostedzone/%s</Id><Name>%s</Name><CallerReference>r</CallerReference><Config><PrivateZone>%s</PrivateZone></Config></HostedZone>", z[0], z[1], z[2])
			}
			_, _ = fmt.Fprintf(w, "<ListHostedZonesByNameResponse><HostedZones>%s</HostedZones><IsTruncated>false</IsTruncated><MaxItems>100</MaxItems></ListHostedZonesByNameResponse>", zones)
		case r.Method == http.MethodPost:
			_, _ = io.WriteString(w, "<ChangeResourceRecordSetsResponse><ChangeInfo><Id>c</Id><Status>PENDING</Status><SubmittedAt>2026-01-01T00:00:00Z</SubmittedAt></ChangeInfo></ChangeResourceRecordSetsResponse>")
		case r.URL.Query().Get("name") == "":
			_, _ = fmt.Fprintf(w, "<ListResourceRecordSetsResponse><ResourceRecordSets>%s%s</ResourceRecordSets><IsTruncated>true</IsTruncated><NextRecordName>x</NextRecordName><NextRecordType>A</NextRecordType><MaxItems>100</MaxItems></ListResourceRecordSetsResponse>",
				fmt.Sprintf(awsRecordSet, "www.a.aws.io", "A", "1.1.1.1"), fmt.Sprintf(awsRecordSet, "www.a.aws.io", "TXT", "&quot;x&quot;"))
		default:
			_, _ = fmt.Fprintf(w, "<ListResourceRecordSetsResponse><ResourceRecordSets>%s</ResourceRecordSets><IsTruncated>false</IsTruncated><MaxItems>100</MaxItems></ListResourceRecordSetsResponse>",
				fmt.Sprintf(awsRecordSet, `\052.a.aws.io`, "CNAME", "x.io"))
		}
	}))
	t.Cleanup(s.Close)
	t.Setenv("AWS_ENDPOINT_URL", s.URL)
}

const exoDNS = "api-ch-gva-2.exoscale.com/v2/dns-domain"

var dnsRoutes = map[string]any{
	azureToken:                         py.Dict{"access_token": "t"},
	"POST oauth2.googleapis.com/token": py.Dict{"access_token": "t", "expires_in": 3600, "token_type": "Bearer"},
	"GET dns.googleapis.com/dns/v1/projects/proj/managedZones/gzone": py.Dict{"dnsName": "g.io."},
	"GET dns.googleapis.com/dns/v1/projects/proj/managedZones": py.Dict{"managedZones": []any{
		py.Dict{"name": "private", "dnsName": "a.gcp.io.", "visibility": "private"}, py.Dict{"name": "a-gcp-io", "dnsName": "a.gcp.io.", "visibility": "public"},
	}},
	"GET dns.googleapis.com/dns/v1/projects/proj/managedZones/gzone/rrsets": py.Dict{"rrsets": []any{py.Dict{"name": "www.g.io.", "type": "A", "ttl": 60}}},
	"GET dns.googleapis.com/dns/v1/projects/proj/managedZones/a-gcp-io/rrsets": py.Dict{"rrsets": []any{
		py.Dict{"name": "www.a.gcp.io.", "type": "A", "ttl": 60, "rrdatas": []any{"1.1.1.1"}}, py.Dict{"name": "www.a.gcp.io.", "type": "TXT", "ttl": 60, "rrdatas": []any{`"x"`}},
	}},
	"DELETE dns.googleapis.com/dns/v1/projects/proj/managedZones/a-gcp-io/rrsets/www.a.gcp.io./TXT": py.Dict{},
	"GET api.cloudflare.com/client/v4/zones":                                                        py.Dict{"result": []any{py.Dict{"id": "cf2"}}},
	"GET api.cloudflare.com/client/v4/zones/cf2/dns_records":                                        py.Dict{"result": []any{}},
	"GET api.cloudflare.com/client/v4/zones/cfzone/dns_records": py.Dict{"result_info": py.Dict{"total_pages": 1}, "result": []any{
		py.Dict{"id": "r1", "name": "www.a.cf.io", "type": "A", "ttl": 1, "content": "1.1.1.1"}, py.Dict{"id": "r2", "name": "a.cf.io", "type": "MX", "ttl": 1, "content": "mail.io", "priority": 10},
	}},
	"DELETE api.cloudflare.com/client/v4/zones/cfzone/dns_records/r1": py.Dict{},
	"GET " + azureRG + "Microsoft.Network/dnsZones/a.azure.io/recordsets": py.Dict{"value": []any{
		py.Dict{"id": "/az/A/www", "name": "www", "type": "Microsoft.Network/dnszones/A", "properties": py.Dict{"TTL": 60, "ARecords": []any{py.Dict{"ipv4Address": "1.1.1.1"}, py.Dict{"ipv4Address": "2.2.2.2"}}}},
		py.Dict{"id": "/az/TXT/@", "name": "@", "type": "Microsoft.Network/dnszones/TXT", "properties": py.Dict{"TTL": 60, "TXTRecords": []any{py.Dict{"value": []any{"a", "b"}}}}},
		py.Dict{"id": "/az/CNAME/c", "name": "c", "type": "Microsoft.Network/dnszones/CNAME", "properties": py.Dict{"TTL": 60, "CNAMERecord": py.Dict{"cname": "x.io"}}},
	}},
	"DELETE " + azureRG + "Microsoft.Network/dnsZones/a.azure.io/TXT/@": py.Dict{},
	"POST alidns.aliyuncs.com/ DescribeDomainRecords": py.Dict{"TotalCount": 2, "DomainRecords": py.Dict{"Record": []any{
		py.Dict{"RecordId": "1", "RR": "www", "Type": "A", "TTL": 600, "Value": "1.1.1.1"}, py.Dict{"RecordId": "2", "RR": "@", "Type": "MX", "TTL": 600, "Value": "mail.io", "Priority": 10},
	}}},
	"POST alidns.aliyuncs.com/ DeleteDomainRecord": py.Dict{},
	"GET dns.de-fra.ionos.com/zones": py.Dict{"items": []any{
		py.Dict{"id": "z0", "properties": py.Dict{"zoneName": "sub.a.ionos.io"}}, py.Dict{"id": "z1", "properties": py.Dict{"zoneName": "a.ionos.io"}},
	}},
	"GET dns.de-fra.ionos.com/records": py.Dict{"items": []any{
		py.Dict{"id": "r1", "properties": py.Dict{"name": "www", "type": "A", "ttl": 60, "content": "1.1.1.1"}}, py.Dict{"id": "r2", "properties": py.Dict{"name": "", "type": "TXT", "ttl": 60, "content": "x"}},
	}},
	"DELETE dns.de-fra.ionos.com/zones/z1/records/r1": py.Dict{},
	"GET " + exoDNS: py.Dict{"dns-domains": []any{py.Dict{"id": "d1", "unicode-name": "a.exo.io"}}},
	"GET " + exoDNS + "/d1/record": py.Dict{"dns-domain-records": []any{
		py.Dict{"id": "r1", "name": "www", "type": "A", "ttl": 60, "content": "1.1.1.1"}, py.Dict{"id": "r2", "name": "", "type": "MX", "ttl": 60, "content": "mail.io", "priority": 10},
	}},
	"DELETE " + exoDNS + "/d1/record/r1": py.Dict{},
}

func dnsEnv(t *testing.T) (calls, aws *[]string) {
	cloudEnv(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"AWS_ACCESS_KEY_ID": "", "AWS_SECRET_ACCESS_KEY": "", "AWS_STRATEGY_ACCESS_KEY_ID": "ak", "AWS_STRATEGY_SECRET_ACCESS_KEY": "sk", "PULUMI_AWS_PROJECT_NAME": "aws-dns", "PULUMI_GCP_PROJECT_NAME": "",
		"GCP_PROJECT_ID": "proj", "GCP_APPLICATION_CREDENTIALS": base64.StdEncoding.EncodeToString([]byte(py.MustDumps(py.Dict{
			"type": "service_account", "client_email": "a@b", "token_uri": "https://oauth2.googleapis.com/token",
			"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		}))),
	} {
		t.Setenv(k, v)
	}
	aws = &[]string{}
	route53Server(t, aws)
	return answer(t, dnsRoutes), aws
}

var dnsCases = []struct {
	driver, zone string
	records      []any // [id, name, type, data]
	created      string
	token        string
	project      string
	want         py.Dict // the TXT record "txt" which is created
	existing     [2]string
	id, removed  string
	stacks       []string // those which are looked for at the deletion of id
}{
	{
		driver: "AwsDriver", zone: "a.aws.io",
		records: []any{
			[]any{"a.aws.io/A/www.a.aws.io", "www.a.aws.io", "A", []any{"1.1.1.1"}}, []any{"a.aws.io/TXT/www.a.aws.io", "www.a.aws.io", "TXT", []any{`"x"`}}, []any{"a.aws.io/CNAME/*.a.aws.io", "*.a.aws.io", "CNAME", []any{"x.io"}},
		},
		created: "txt.a.aws.io-txt", token: "aws:route53/record:Record", project: "aws-dns",
		want:     py.Dict{"zoneId": "Z1", "name": "txt.a.aws.io", "type": "TXT", "ttl": 60.0, "records": []any{`say \"hi\"`}},
		existing: [2]string{"www", "9.9.9.9"},
		id:       "a.aws.io/TXT/www.a.aws.io", removed: "<Name>www.a.aws.io.</Name><ResourceRecords><ResourceRecord><Value>&#34;x&#34;</Value></ResourceRecord></ResourceRecords><TTL>60</TTL><Type>TXT</Type>",
		stacks: []string{"aws-dns www.a.aws.io-txt ", "aws-dns www.a.aws.io TXT"},
	},
	{
		driver: "GcpDriver", zone: "a.gcp.io",
		records: []any{
			[]any{"gzone/A/www.g.io", "www.g.io", "A", []any{}}, []any{"a.gcp.io/A/www.a.gcp.io", "www.a.gcp.io", "A", []any{"1.1.1.1"}}, []any{"a.gcp.io/TXT/www.a.gcp.io", "www.a.gcp.io", "TXT", []any{`"x"`}},
		},
		created: "txt.a.gcp.io-txt", token: "gcp:dns/recordSet:RecordSet", project: "dns-records",
		want:     py.Dict{"managedZone": "a-gcp-io", "name": "txt.a.gcp.io.", "type": "TXT", "ttl": 60.0, "rrdatas": []any{`"say \"hi\""`}},
		existing: [2]string{"www", "9.9.9.9"},
		id:       "a.gcp.io/TXT/www.a.gcp.io", removed: "DELETE dns.googleapis.com/dns/v1/projects/proj/managedZones/a-gcp-io/rrsets/www.a.gcp.io./TXT",
		stacks: []string{"dns-records www.a.gcp.io-txt ", "dns-records www.a.gcp.io TXT"},
	},
	{
		driver: "CloudflareDriver", zone: "a.cf.io",
		records: []any{[]any{"r1", "www.a.cf.io", "A", "1.1.1.1"}, []any{"r2", "a.cf.io", "MX", "10 mail.io"}},
		created: "txt.a.cf.io-txt-", token: "cloudflare:index/record:Record", project: "dns-records",
		want:     py.Dict{"zoneId": "cfzone", "name": "txt.a.cf.io", "type": "TXT", "ttl": 60.0, "content": `say "hi"`},
		existing: [2]string{"www", "1.1.1.1"},
		id:       "r1", removed: "DELETE api.cloudflare.com/client/v4/zones/cfzone/dns_records/r1", stacks: []string{"dns-records www.a.cf.io-a-"},
	},
	{
		driver: "AzureDriver", zone: "a.azure.io",
		records: []any{
			[]any{"/az/A/www", "www.a.azure.io", "A", []any{"1.1.1.1", "2.2.2.2"}}, []any{"/az/TXT/@", "a.azure.io", "TXT", []any{`"a" "b"`}}, []any{"/az/CNAME/c", "c.a.azure.io", "CNAME", []any{"x.io"}},
		},
		created: "txt.a.azure.io-txt", token: "azure-native:dns:RecordSet", project: "dns-records",
		want:     py.Dict{"resourceGroupName": "rg", "zoneName": "a.azure.io", "relativeRecordSetName": "txt", "recordType": "TXT", "ttl": 60.0, "txtRecords": []any{map[string]any{"value": []any{`say "hi"`}}}},
		existing: [2]string{"www", "9.9.9.9"},
		id:       "/az/TXT/@", removed: "DELETE " + azureRG + "Microsoft.Network/dnsZones/a.azure.io/TXT/@", stacks: []string{"dns-records a.azure.io-txt "},
	},
	{
		driver: "AlibabaDriver", zone: "a.alibaba.io",
		records: []any{[]any{"1", "www.a.alibaba.io", "A", "1.1.1.1"}, []any{"2", "a.alibaba.io", "MX", "10 mail.io"}},
		created: "txt.a.alibaba.io-txt-", token: "alicloud:dns/alidnsRecord:AlidnsRecord", project: "dns-records",
		want:     py.Dict{"domainName": "a.alibaba.io", "rr": "txt", "type": "TXT", "ttl": 60.0, "value": `say "hi"`},
		existing: [2]string{"www", "1.1.1.1"},
		id:       "1", removed: "POST alidns.aliyuncs.com/ DeleteDomainRecord", stacks: []string{"dns-records www.a.alibaba.io-a-"},
	},
	{
		driver: "IonosDriver", zone: "a.ionos.io",
		records: []any{[]any{"r1", "www.a.ionos.io", "A", "1.1.1.1"}, []any{"r2", "a.ionos.io", "TXT", "x"}},
		created: "txt.a.ionos.io-txt-", token: "ionoscloud:dns/record:Record", project: "dns-records",
		want:     py.Dict{"zoneId": "z1", "name": "txt", "type": "TXT", "ttl": 60.0, "content": `say "hi"`},
		existing: [2]string{"www", "1.1.1.1"},
		id:       "r1", removed: "DELETE dns.de-fra.ionos.com/zones/z1/records/r1", stacks: []string{"dns-records www.a.ionos.io-a-"},
	},
	{
		driver: "ExoscaleDriver", zone: "a.exo.io",
		records: []any{[]any{"r1", "www.a.exo.io", "A", "1.1.1.1"}, []any{"r2", "a.exo.io", "MX", "10 mail.io"}},
		created: "txt.a.exo.io-txt-", token: "exoscale:index/domainRecord:DomainRecord", project: "dns-records",
		want:     py.Dict{"domain": "d1", "name": "txt", "recordType": "TXT", "ttl": 60.0, "content": `say "hi"`},
		existing: [2]string{"www", "1.1.1.1"},
		id:       "r1", removed: "DELETE " + exoDNS + "/d1/record/r1", stacks: []string{"dns-records www.a.exo.io-a-"},
	},
}

func status(err error) int {
	if e, ok := errs.As(err); ok {
		return e.Status
	}
	return 0
}

func TestManagedDNS(t *testing.T) {
	oldDestroy := destroyRecord
	defer func() { destroyRecord = oldDestroy }()
	for _, c := range dnsCases {
		t.Run(c.driver, func(t *testing.T) {
			calls, aws := dnsEnv(t)
			ctx := context.Background()
			d, err := ByName(c.driver)
			if err != nil {
				t.Fatal(err)
			}

			list, err := d.ListDNSRecords(ctx)
			var got []any
			for _, r := range list {
				r := py.AsDict(r)
				got = append(got, []any{r["id"], r["record"], r["type"], r["data"]})
			}
			if err != nil || !reflect.DeepEqual(got, c.records) {
				t.Errorf("list %v, %v\nwant %v", got, err, c.records)
			}

			var run stackRun
			mocks := &cloudMocks{recorder{resources: map[string]py.Dict{}}}
			apply = func(_ context.Context, r stackRun, _ ...optup.Option) (py.Dict, error) {
				run = r
				return nil, pulumi.RunErr(r.program, pulumi.WithMocks(r.project, r.stack, mocks))
			}
			if _, err := d.CreateCustomDNSRecord(ctx, "txt", c.zone, "TXT", 60, `say "hi"`); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(run.stack, c.created) || run.project != c.project || len(run.config) == 0 {
				t.Errorf("stack %s in %s", run.stack, run.project)
			}
			if o := mocks.resources[c.token+" txt."+c.zone]["object"]; !reflect.DeepEqual(plain(o), map[string]any(c.want)) {
				t.Errorf("created %v\nwant %v", o, c.want)
			}

			run = stackRun{}
			if _, err := d.CreateCustomDNSRecord(ctx, c.existing[0], c.zone, "A", 60, c.existing[1]); status(err) != 409 || run.stack != "" {
				t.Errorf("an existing record was created again: %v", err)
			}

			var stacks []string
			destroyRecord = func(_ context.Context, r stackRun, kind string) error {
				stacks = append(stacks, r.project+" "+r.stack+" "+kind)
				return nil
			}
			if _, err := d.DeleteDNSRecords(ctx, "0", "www", c.zone); status(err) != 404 || stacks != nil {
				t.Errorf("an unknown record was deleted: %v, %v", err, stacks)
			}
			if _, err := d.DeleteDNSRecords(ctx, c.id, "www", c.zone); err != nil {
				t.Error(err)
			}
			if !slices.EqualFunc(stacks, c.stacks, func(a, b string) bool { return strings.HasPrefix(a, b) }) {
				t.Errorf("deleted the stacks %q, want %q", stacks, c.stacks)
			}
			all := append(*calls, *aws...)
			if !slices.ContainsFunc(all, func(s string) bool { return strings.Contains(s, c.removed) }) {
				t.Errorf("not removed: %q", all)
			}

			// a failure of the stack leaves the record
			*calls, *aws = nil, nil
			destroyRecord = func(context.Context, stackRun, string) error { return errors.New("locked") }
			if _, err := d.DeleteDNSRecords(ctx, c.id, "www", c.zone); err == nil || slices.ContainsFunc(append(*calls, *aws...), func(s string) bool { return strings.Contains(s, c.removed) }) {
				t.Errorf("removed after an error: %v", err)
			}
		})
	}
}

// The machines have their records in the zones of any provider, with its credentials.
func TestMachineRecords(t *testing.T) {
	for _, c := range []struct{ zone, token, plugin, field string }{
		{"a.gcp.io", "gcp:dns/recordSet:RecordSet", "gcp", "rrdatas"}, {"a.azure.io", "azure-native:dns:RecordSet", "azure-native", "aRecords"},
		{"a.alibaba.io", "alicloud:dns/alidnsRecord:AlidnsRecord", "alicloud", "value"}, {"a.ionos.io", "ionoscloud:dns/record:Record", "ionoscloud", "content"},
		{"a.exo.io", "exoscale:index/domainRecord:DomainRecord", "exoscale", "content"},
	} {
		t.Run(c.zone, func(t *testing.T) {
			dnsEnv(t)
			mocks := &cloudMocks{recorder{resources: map[string]py.Dict{}}}
			if err := pulumi.RunErr(func(p *pulumi.Context) error {
				return machineRecords(context.Background(), p, "web", py.Dict{"path": "wp", "subdomains": "a;b"}, pulumi.String("1.1.1.1"), c.zone)
			}, pulumi.WithMocks("wp", "web", mocks)); err != nil {
				t.Fatal(err)
			}
			if len(mocks.resources) != 4 {
				t.Errorf("%d resources, want the provider and 3 records", len(mocks.resources))
			}
			for _, name := range []string{"web.wp", "a.web.wp", "b.web.wp"} {
				r := mocks.resources[c.token+" "+name]
				if v := fmt.Sprint(at(r["object"], c.field)); !strings.Contains(v, "1.1.1.1") || !strings.Contains(py.AsStr(r["provider"]), "pulumi:providers:"+c.plugin) {
					t.Errorf("%s: %v", name, r)
				}
			}
		})
	}
}

func TestRecordNames(t *testing.T) {
	for _, c := range [][3]string{{"", "a.io", "a.io"}, {"@", "a.io", "a.io"}, {"www", "a.io", "www.a.io"}, {"www.a.io.", "a.io", "www.a.io"}, {"*", "a.io", "*.a.io"}, {"xa.io", "a.io", "xa.io.a.io"}} {
		if got := recordName(c[0], c[1]); got != c[2] {
			t.Errorf("recordName(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	if got := recordStack("*.a.io-a"); got != "wildcard.a.io-a" {
		t.Error(got)
	}
	long := strings.Repeat("a", 120)
	if a, b := recordStack(long+"1"), recordStack(long+"2"); len(a) != 100 || a == b {
		t.Errorf("%s, %s", a, b)
	}
	if got := quotedTXT(strings.Repeat("k", 300)); got != `"`+strings.Repeat("k", 255)+`" "`+strings.Repeat("k", 45)+`"` {
		t.Error(got)
	}
	_, in, err := route53DNS{}.resource(dnsZone{}, dnsRecord{kind: "TXT", data: `"a" "b"`})
	if err != nil || !reflect.DeepEqual(in["records"], pulumi.Array{pulumi.String(`a""b`)}) {
		t.Errorf("%v, %v", in, err)
	}
	if _, _, err := (azureDNS{}).resource(dnsZone{}, dnsRecord{kind: "DNAME", data: "x"}); status(err) != 400 {
		t.Error(err)
	}
}

// The addresses, the names and the texts of the zones without a zone_id.
func TestCloudflareZone(t *testing.T) {
	dnsEnv(t)
	z, err := cloudflareDNS{}.zone(context.Background(), "a.nozone.io")
	if err != nil || z.id != "cf2" {
		t.Errorf("%v, %v", z, err)
	}
}

func TestScalewayPages(t *testing.T) {
	cloudEnv(t)
	var pages []string
	transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		pages = append(pages, r.URL.Query().Get("page"))
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"total_count": 3, "records": [{"id": "%d"}]}`, len(pages))))}, nil
	})
	l, err := scaleway{}.list(context.Background(), "/x", "records")
	if err != nil || len(l) != 3 || !slices.Equal(pages, []string{"", "2", "3"}) {
		t.Errorf("%v, %v, %q", l, err, pages)
	}
}
