package drivers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/auto/optup"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// registryEnv runs the stacks with the mocks, and returns their resources.
func registryEnv(t *testing.T) *cloudMocks {
	cloudEnv(t)
	oldDelay := retryDelay
	retryDelay = 0
	t.Cleanup(func() { retryDelay = oldDelay })
	mocks := &cloudMocks{recorder{resources: map[string]py.Dict{}}}
	apply = func(_ context.Context, r stackRun, _ ...optup.Option) (py.Dict, error) { return mockOutputs(r, mocks) }
	return mocks
}

func testRegistry(access, secret, endpoint, region string) *models.Registry {
	return &models.Registry{Name: py.Ptr("img"), Hash: py.Ptr("x1"), AccessKey: &access, SecretKey: &secret, Endpoint: &endpoint, Region: &region}
}

func position(calls []string, prefix string) int {
	return slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, prefix) })
}

func TestOVHRegistry(t *testing.T) {
	const api = "eu.api.ovh.com/1.0/cloud/project/svc/containerRegistry"
	mocks := registryEnv(t)
	for k, v := range map[string]string{"OVH_ENDPOINT": "ovh-eu", "OVH_APPLICATION_KEY": "k", "OVH_APPLICATION_SECRET": "s", "OVH_CONSUMER_KEY": "c", "OVH_SERVICENAME": "svc"} {
		t.Setenv(k, v)
	}
	routes := map[string]any{
		"GET eu.api.ovh.com/1.0/auth/time":                         1,
		"GET " + api:                                               []any{py.Dict{"id": "img-x1-id", "name": "img-x1"}},
		"GET " + api + "/img-x1-id/users":                          []any{py.Dict{"id": "1", "user": "alice"}, py.Dict{"id": "2", "user": "cloud"}},
		"DELETE " + api + "/img-x1-id/users/2":                     nil,
		"POST " + api + "/img-x1-id/users":                         py.Dict{"id": "3", "user": "cloud", "password": "SK"},
		"PUT " + api + "/img-x1-id/users/3/setAsAdmin":             nil,
		"POST h.gra9.container-registry.ovh.net/api/v2.0/projects": py.Dict{},
	}
	calls := answer(t, routes)
	got, err := ovhcloud{}.CreateRegistry(context.Background(), "a@b.c", "img-x1", "GRA11", "")
	if err != nil || got["access_key"] != "cloud" || got["secret_key"] != "SK" || got["endpoint"] != "h.gra9.container-registry.ovh.net/img-x1" || got["status"] != "active" {
		t.Fatalf("%v, %v, %q", got, err, *calls)
	}
	if in := plain(mocks.resources["ovh:CloudProject/containerRegistry:ContainerRegistry img-x1"]["object"]); at(in, "region") != "GRA" || at(in, "serviceName") != "svc" {
		t.Errorf("inputs %v", in)
	}
	if i := position(*calls, "POST h.gra9"); i < 0 || !strings.Contains((*calls)[i], `"public":"false"`) {
		t.Errorf("the project isn't private: %q", *calls)
	}
	if position(*calls, "DELETE "+api+"/img-x1-id/users/1") >= 0 {
		t.Error("a user added in Harbor was deleted")
	}

	// the registry stays usable when its project is refused
	delete(routes, "POST h.gra9.container-registry.ovh.net/api/v2.0/projects")
	answer(t, routes)
	if got, err = (ovhcloud{}).CreateRegistry(context.Background(), "a@b.c", "img-x1", "GRA11", ""); err != nil || got["endpoint"] != "h.gra9.container-registry.ovh.net" {
		t.Errorf("%v, %v", got, err)
	}
	if got, err = (ovhcloud{}).UpdateRegistryCredentials(context.Background(), testRegistry("cloud", "old", "", "GRA11")); err != nil || got["secret_key"] != "SK" {
		t.Errorf("%v, %v", got, err)
	}
}

func TestGCPRegistry(t *testing.T) {
	const (
		sa   = "serviceAccount:img-x1-sa@proj.iam.gserviceaccount.com"
		iam  = "iam.googleapis.com/v1/projects/"
		keys = iam + "-/serviceAccounts/img-x1-sa@proj.iam.gserviceaccount.com/keys"
		repo = "artifactregistry.googleapis.com/v1/projects/proj/locations/europe-west1/repositories/img-x1"
	)
	registryEnv(t)
	t.Setenv("GCP_PROJECT_ID", "proj")
	t.Setenv("GCP_APPLICATION_CREDENTIALS", base64.StdEncoding.EncodeToString([]byte(testServiceAccount(t))))
	routes := map[string]any{
		"POST oauth2.googleapis.com/token":               py.Dict{"access_token": "t", "expires_in": 3600, "token_type": "Bearer"},
		"POST " + iam + "proj/serviceAccounts":           py.Dict{"email": "img-x1-sa@proj.iam.gserviceaccount.com"},
		"POST " + repo + ":setIamPolicy":                 py.Dict{},
		"GET " + repo + ":getIamPolicy":                  py.Dict{"etag": "e", "bindings": []any{py.Dict{"role": formerRegistryRole, "members": []any{sa}}}},
		"GET " + keys:                                    py.Dict{"keys": []any{py.Dict{"name": "projects/-/serviceAccounts/x/keys/old"}}},
		"POST " + keys:                                   py.Dict{"name": "projects/-/serviceAccounts/x/keys/new", "privateKeyData": "S0VZ"},
		"DELETE " + iam + "-/serviceAccounts/x/keys/old": py.Dict{},
	}
	calls := answer(t, routes)
	got, err := gcp{}.CreateRegistry(context.Background(), "a@b.c", "img-x1", "europe-west1", "private")
	if err != nil || got["access_key"] != "_json_key_base64" || got["secret_key"] != "S0VZ" || got["endpoint"] != "europe-west1-docker.pkg.dev/proj/img-x1" {
		t.Fatalf("%v, %v", got, err)
	}
	if i := position(*calls, "POST "+repo+":setIamPolicy"); i < 0 || strings.Contains((*calls)[i], "allUsers") || !strings.Contains((*calls)[i], registryRole) {
		t.Errorf("wrong rights: %q", *calls)
	}

	calls = answer(t, routes)
	got, err = gcp{}.UpdateRegistryCredentials(context.Background(), testRegistry("token", "", "", "europe-west1"))
	if err != nil || got["secret_key"] != "S0VZ" {
		t.Fatalf("%v, %v", got, err)
	}
	created, deleted := position(*calls, "POST "+keys), position(*calls, "DELETE "+iam+"-/serviceAccounts/x/keys/old")
	if created < 0 || deleted < created {
		t.Errorf("the former key must be deleted after the creation of the new one: %q", *calls)
	}
	if i := position(*calls, "POST "+repo+":setIamPolicy"); i < 0 || strings.Contains((*calls)[i], formerRegistryRole) || !strings.Contains((*calls)[i], `"etag":"e"`) {
		t.Errorf("the role isn't limited: %q", *calls)
	}
}

func TestServiceAccountName(t *testing.T) {
	long := strings.Repeat("a", 40)
	if saName("img-x1") != "img-x1-sa" || len(saName(long+"-1")) != 30 || saName(long+"-1") == saName(long+"-2") {
		t.Errorf("%s, %s, %s", saName("img-x1"), saName(long+"-1"), saName(long+"-2"))
	}
}

func TestAlibabaRegistry(t *testing.T) {
	const cr, ram = "POST cr.eu-central-1.aliyuncs.com/ ", "POST ram.aliyuncs.com/ "
	mocks := registryEnv(t)
	routes := map[string]any{
		cr + "GetInstanceEndpoint":                py.Dict{"Domains": []any{py.Dict{"Domain": "cri.example"}}},
		cr + "ResetLoginPassword":                 py.Dict{"IsSuccess": true},
		"POST ims.aliyuncs.com/ GetDefaultDomain": py.Dict{"DefaultDomainName": "corp.onaliyun.com"},
		ram + "CreateAccessKey":                   py.Dict{"AccessKey": py.Dict{"AccessKeyId": "TMP", "AccessKeySecret": "S"}},
		ram + "DeleteAccessKey":                   py.Dict{},
		ram + "CreatePolicyVersion":               py.Dict{},
	}
	calls := answer(t, routes)
	next := transport
	refusals, password := 2, ""
	transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Acs-Action") == "ResetLoginPassword" {
			if !strings.Contains(r.Header.Get("Authorization"), "Credential=TMP,") {
				t.Error("the password isn't set by the user of the registry")
			}
			if refusals--; refusals >= 0 { // the new key isn't known yet
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
			}
			password = r.URL.Query().Get("Password")
		}
		return next.RoundTrip(r)
	})
	got, err := alibaba{}.CreateRegistry(context.Background(), "a@b.c", "img-x1", "eu-central-1", "private")
	if err != nil || got["access_key"] != "user-img-x1@corp.onaliyun.com" || got["secret_key"] != password || len(password) != 32 || got["endpoint"] != "cri.example/img-x1" || got["status"] != "active" {
		t.Fatalf("%v, %v", got, err)
	}
	if l := *calls; l[len(l)-1] != ram+"DeleteAccessKey" {
		t.Errorf("the temporary key stays: %q", l)
	}
	if ns := mocks.resources["alicloud:cs/registryEnterpriseNamespace:RegistryEnterpriseNamespace img-x1"]["object"]; at(plain(ns), "defaultVisibility") != "PRIVATE" || at(plain(ns), "instanceId") != "cri-1" {
		t.Errorf("namespace %v", ns)
	}
	var p alibabaPolicy
	if err := json.Unmarshal([]byte(py.AsStr(at(plain(mocks.resources["alicloud:ram/policy:Policy img-x1"]["object"]), "policyDocument"))), &p); err != nil {
		t.Fatal(err)
	}
	for _, s := range p.Statement {
		for _, r := range s.Resource {
			if r == "*" && !slices.Equal(s.Action, []string{"cr:GetAuthorizationToken"}) || strings.Contains(r, "repository/") && !strings.HasPrefix(r, "acs:cr:*:*:repository/cri-1/img-x1") {
				t.Errorf("%q on %s", s.Action, r)
			}
		}
	}

	// a registry which had a key gets a password, and loses this key
	calls = answer(t, routes)
	r := testRegistry("LTAI", "s", "cri.example/img-x1", "eu-central-1")
	if _, err := LoginOf(context.Background(), alibaba{}, r); err != errRenewRegistry {
		t.Errorf("a key isn't a login of docker: %v", err)
	}
	got, err = alibaba{}.UpdateRegistryCredentials(context.Background(), r)
	if err != nil || got["access_key"] != "user-img-x1@corp.onaliyun.com" {
		t.Fatalf("%v, %v", got, err)
	}
	deleted := 0
	for _, c := range *calls {
		if c == ram+"DeleteAccessKey" {
			deleted++
		}
	}
	if deleted != 2 || position(*calls, ram+"CreatePolicyVersion") < 0 {
		t.Errorf("%q", *calls)
	}
}

func TestDockerLogin(t *testing.T) {
	ctx := context.Background()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=REGISTRYKEY/") {
			t.Errorf("the key of the API was used: %s", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		_, _ = fmt.Fprintf(w, `{"authorizationData":[{"authorizationToken":%q,"expiresAt":1893456000}]}`, base64.StdEncoding.EncodeToString([]byte("AWS:pass:word")))
	}))
	defer s.Close()
	for k, v := range map[string]string{"AWS_ENDPOINT_URL": s.URL, "AWS_ACCESS_KEY_ID": "ak", "AWS_SECRET_ACCESS_KEY": "sk"} {
		t.Setenv(k, v)
	}
	l, err := LoginOf(ctx, amazon{}, testRegistry("REGISTRYKEY", "s", "1.dkr.ecr.eu-west-1.amazonaws.com/img-x1-0123abc", "eu-west-1"))
	if err != nil || l.Username != "AWS" || l.Password != "pass:word" || l.ExpiresAt == nil || l.Server != "1.dkr.ecr.eu-west-1.amazonaws.com" || l.Image != "1.dkr.ecr.eu-west-1.amazonaws.com/img-x1-0123abc:latest" {
		t.Errorf("%+v, %v", l, err)
	}
	l, err = LoginOf(ctx, ovhcloud{}, testRegistry("cloud", "SK", "https://h.ovh.net", "GRA"))
	if err != nil || l != (DockerLogin{Server: "h.ovh.net", Username: "cloud", Password: "SK", Image: "h.ovh.net/my-image:latest"}) {
		t.Errorf("%+v, %v", l, err)
	}
	if _, err = LoginOf(ctx, gcp{}, testRegistry("token", "", "h/p/img", "europe-west1")); err != errRenewRegistry {
		t.Errorf("a token of one hour isn't a login: %v", err)
	}
	if _, err = LoginOf(ctx, gcp{}, testRegistry("a", "b", "", "europe-west1")); err != errRegistryNotReady {
		t.Errorf("%v", err)
	}
}

func TestDeleteAWSRepository(t *testing.T) {
	actions, _ := awsServer(t, "")
	if err := deleteAWSRepository(context.Background(), "data-x1", "eu-west-1"); err != nil || (*actions)[len(*actions)-1] != "DeleteRepository" {
		t.Errorf("%v, %q", err, *actions)
	}
	actions, _ = awsServer(t, "")
	if err := deleteAWSRepository(context.Background(), "unknown", "eu-west-1"); err != nil || slices.Contains(*actions, "DeleteRepository") {
		t.Errorf("%v, %q", err, *actions)
	}
}
