package drivers

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/py"
)

// The stacks in production were created by the former implementation: the test replays
// the requests that it sent to the engine of pulumi (testdata/stacks.json). A difference
// would replace, or lose, the resources of the users.

type stackCase struct {
	Name, Driver, Method, Stack, Project string
	Args                                 []any
	Config                               map[string]string
	Resources                            map[string]py.Dict
}

// recorder keeps the registrations, and answers the outputs which the programs read.
type recorder struct {
	sync.Mutex
	resources map[string]py.Dict
}

// short removes the stack and the project of a URN, and the types of the parents.
func short(urn string) string {
	s := strings.Join(strings.Split(urn, "::")[2:], "::")
	return s[strings.LastIndex(s, "$")+1:]
}

func (r *recorder) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	in := a.RegisterRPC
	b, err := in.GetObject().MarshalJSON()
	if err != nil {
		return "", nil, err
	}
	var object any
	if err := json.Unmarshal(b, &object); err != nil {
		return "", nil, err
	}
	d := py.Dict{"type": in.GetType(), "name": in.GetName(), "object": object, "version": in.GetVersion()}
	for k, v := range map[string]string{"pluginDownloadURL": in.GetPluginDownloadURL(), "importId": in.GetImportId()} {
		if v != "" {
			d[k] = v
		}
	}
	if p := in.GetProvider(); p != "" {
		d["provider"] = short(p)
	}
	var dependencies []string
	for _, u := range in.GetDependencies() {
		dependencies = append(dependencies, short(u))
	}
	for k, l := range map[string][]string{"dependencies": dependencies, "additionalSecretOutputs": in.GetAdditionalSecretOutputs()} {
		if len(l) > 0 {
			slices.Sort(l)
			var v []any
			for _, x := range l {
				v = append(v, x)
			}
			d[k] = v
		}
	}
	r.Lock()
	r.resources[in.GetType()+" "+in.GetName()] = d
	r.Unlock()

	id := in.GetImportId()
	if id == "" {
		id = in.GetName() + "-id"
	}
	out := a.Inputs.Copy()
	for k, v := range map[string]py.Dict{
		"scaleway:index/instanceIp:InstanceIp":     {"address": "51.15.0.1"},
		"aws:ec2/eip:Eip":                          {"publicIp": "3.3.3.3"},
		"gcp:compute/address:Address":              {"address": "34.1.1.1"},
		"gcp:compute/instance:Instance":            {"networkInterfaces": []any{py.Dict{"accessConfigs": []any{py.Dict{"natIp": "34.1.1.1"}}}}},
		"openstack:compute/instance:Instance":      {"accessIpV4": "5.5.5.5", "flavorName": "d2-2"},
		"scaleway:index/objectBucket:ObjectBucket": {"endpoint": "e"},
	}[in.GetType()] {
		out[resource.PropertyKey(k)] = resource.NewPropertyValue(v)
	}
	return id, out, nil
}

func (r *recorder) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return resource.NewPropertyMapFromMap(map[string]any{"zoneId": "Z1", "dnsName": "g.io."}), nil
}

// fakeClouds answers the calls made by the programs and before them.
func fakeClouds(r *http.Request) (int, any) {
	path := r.URL.Path
	switch {
	case r.URL.Host == "oauth2.googleapis.com":
		return 200, py.Dict{"access_token": "t", "expires_in": 3600, "token_type": "Bearer"}
	case r.URL.Host == "dns.googleapis.com":
		return 200, py.Dict{"dnsName": "g.io."}
	case strings.HasSuffix(path, "/dns-zones"):
		return 200, py.Dict{"dns_zones": []any{py.Dict{"subdomain": "known"}}}
	case strings.HasSuffix(path, "/auth/tokens"):
		endpoint := func(name string) py.Dict {
			return py.Dict{"type": name, "endpoints": []any{py.Dict{"interface": "public", "region": "GRA11", "url": "http://openstack/" + name}}}
		}
		return 201, py.Dict{"token": py.Dict{"catalog": []any{endpoint("compute"), endpoint("network")}}}
	case strings.HasSuffix(path, "/networks"):
		return 200, py.Dict{"networks": []any{py.Dict{"id": "net-1", "name": "Ext-Net"}}}
	case strings.HasSuffix(path, "/servers/ovh-1"):
		return 200, py.Dict{"server": py.Dict{"id": "0b5b4c2e-0000-4000-8000-000000000001"}}
	}
	return 403, py.Dict{}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const testScript = "#cloud-config\nruncmd:\r\n  - echo \"é\"\n"

func TestStacks(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	credentials := py.MustDumps(py.Dict{
		"type": "service_account", "client_email": "a@b", "token_uri": "https://oauth2.googleapis.com/token",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
	})
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }))
	defer refused.Close()
	for k, v := range map[string]string{
		"SCW_ACCESS_KEY": "SCWDUMMY", "SCW_SECRET_KEY": "scw-dummy-secret", "SCW_PROJECT_ID": "scw-proj", "CLOUDFLARE_API_TOKEN": "cf-dummy",
		"AWS_ACCESS_KEY_ID": "", "AWS_SECRET_ACCESS_KEY": "", "AWS_STRATEGY_ACCESS_KEY_ID": "AKIADUMMY", "AWS_STRATEGY_SECRET_ACCESS_KEY": "awsdummy",
		"AWS_ENDPOINT_URL": refused.URL, "PULUMI_AWS_PROJECT_NAME": "aws-dns", "PULUMI_GCP_PROJECT_NAME": "gcp-dns", "GCP_PROJECT_ID": "proj", "GCP_NETWORK": "default",
		"GCP_APPLICATION_CREDENTIALS": base64.StdEncoding.EncodeToString([]byte(credentials)), "OVH_SERVICENAME": "svc", "OS_AUTH_URL": "http://openstack/v3",
	} {
		t.Setenv(k, v)
	}
	oldRoot, oldTransport, oldApply := config.RootDir, transport, apply
	defer func() { config.RootDir, transport, apply = oldRoot, oldTransport, oldApply }()
	config.RootDir = "testdata"
	transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		status, body := fakeClouds(r)
		b, err := json.Marshal(body)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, err
	})

	b, err := os.ReadFile("testdata/stacks.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []stackCase
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			captured := errors.New("captured")
			calls := 0
			apply = func(_ context.Context, r stackRun, _ ...optup.Option) (py.Dict, error) {
				calls++
				if r.stack != c.Stack || r.project != c.Project {
					t.Errorf("stack %s in %s, want %s in %s", r.stack, r.project, c.Stack, c.Project)
				}
				conf := map[string]string{}
				for _, s := range r.config {
					conf[s.key] = strings.ReplaceAll(s.value, credentials, "<credentials>")
				}
				if len(conf)+len(c.Config) > 0 && !reflect.DeepEqual(conf, c.Config) {
					t.Errorf("config %v, want %v", conf, c.Config)
				}
				rec := &recorder{resources: map[string]py.Dict{}}
				if err := pulumi.RunErr(r.program, pulumi.WithMocks(r.project, r.stack, rec)); err != nil {
					t.Error(err)
				}
				for k, want := range c.Resources {
					if got := rec.resources[k]; !reflect.DeepEqual(got, want) {
						t.Errorf("%s\n got %v\nwant %v", k, got, want)
					}
				}
				if len(rec.resources) != len(c.Resources) {
					t.Errorf("%d resources, want %d", len(rec.resources), len(c.Resources))
				}
				return nil, captured
			}
			d, err := ByName(c.Driver)
			if err != nil {
				t.Fatal(err)
			}
			ctx := WithCloudInit(context.Background(), testScript)
			s := func(i int) string { return py.AsStr(c.Args[i]) }
			switch c.Method {
			case "create_instance":
				_, err = d.CreateInstance(ctx, s(0), py.AsDict(c.Args[1]), s(2), s(3), s(4), s(5), c.Args[6], s(7))
			case "refresh_instance":
				_, err = d.RefreshInstance(ctx, s(0), py.AsDict(c.Args[1]), s(2), s(3))
			case "create_bucket":
				_, err = d.CreateBucket(ctx, s(0), s(1), s(2), s(3))
			case "create_registry":
				_, err = d.CreateRegistry(ctx, s(0), s(1), s(2), s(3))
			case "create_custom_dns_record":
				_, err = d.CreateCustomDNSRecord(ctx, s(0), s(1), s(2), c.Args[3], c.Args[4])
			default:
				t.Fatalf("unknown method %s", c.Method)
			}
			if err == nil || calls != 1 {
				t.Errorf("%d stacks, err = %v", calls, err)
			}
		})
	}
}
