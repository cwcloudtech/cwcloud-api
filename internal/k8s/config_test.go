package k8s

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The expected values of testdata/kubeconfigs.json were written by the kubernetes
// python client 35.0.0. An error which isn't one of its own messages is the name of the
// exception: only the failure is compared.
func TestKubeconfigs(t *testing.T) {
	raw, err := os.ReadFile("testdata/kubeconfigs.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Config, Host, Authorization, ServerName, Error string
		Insecure                                       bool
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		c, err := New(context.Background(), []byte(tc.Config))
		switch {
		case tc.Error != "":
			if err == nil {
				t.Errorf("%s\naccepted instead of %q", tc.Config, tc.Error)
			} else if strings.Contains(tc.Error, " ") && err.Error() != tc.Error {
				t.Errorf("%s\n got %q\nwant %q", tc.Config, err, tc.Error)
			}
		case err != nil:
			t.Errorf("%s\nrefused: %v", tc.Config, err)
		case c.host != tc.Host || c.authorization != tc.Authorization || c.tls.InsecureSkipVerify != tc.Insecure || c.tls.ServerName != tc.ServerName:
			t.Errorf("%s\n got %q %q %v %q\nwant %q %q %v %q", tc.Config, c.host, c.authorization, c.tls.InsecureSkipVerify, c.tls.ServerName, tc.Host, tc.Authorization, tc.Insecure, tc.ServerName)
		}
	}
}

func kubeconfig(server, ca, user string) []byte {
	return []byte(fmt.Sprintf("current-context: x\ncontexts: [{name: x, context: {cluster: k, user: u}}]\nclusters: [{name: k, cluster: {server: %q%s}}]\nusers: [{name: u, user: {%s}}]", server, ca, user))
}

// A kubeconfig is sent by an user: it can neither run a command nor read a file here.
func TestLocalResourcesAreOutOfReach(t *testing.T) {
	secret, touched := filepath.Join(t.TempDir(), "secret"), filepath.Join(t.TempDir(), "touched")
	if err := os.WriteFile(secret, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(context.Background(), kubeconfig("http://h", "", "tokenFile: "+secret)); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("tokenFile: %v", err)
	}
	if _, err := New(context.Background(), kubeconfig("https://h", ", certificate-authority: "+secret, "token: t")); err == nil {
		t.Error("certificate-authority was read")
	}
	c, err := New(context.Background(), kubeconfig("http://h", "", "exec: {command: touch, args: ["+touched+"]}"))
	if err != nil || c.authorization != "" {
		t.Errorf("exec: %v", err)
	}
	if _, err := os.Stat(touched); err == nil {
		t.Error("the command was run")
	}
}

func TestTLSAndDiscovery(t *testing.T) {
	seen := []string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.RequestURI)
		body, ok := map[string]string{
			"/apis":                   `{"groups":[{"name":"g","versions":[{"version":"v1"}]},{"name":"h","versions":[{"version":"v1"}]}]}`,
			"/api/v1":                 `{"resources":[{"name":"pods/log","kind":"Pod","namespaced":true},{"name":"pods","kind":"Pod","namespaced":true}]}`,
			"/apis/g/v1":              `{"resources":[{"name":"pods","kind":"Pod","namespaced":true},{"name":"twins","kind":"Twin"},{"name":"onlies","kind":"Only"}]}`,
			"/apis/h/v1":              `{"resources":[{"name":"twins","kind":"Twin"}]}`,
			"/apis/g/v1/onlies/a%2Fb": `{"kind":"Only"}`,
			"/api/v1/namespaces/n/pods/..%2Fsecrets%3Fx": `{"kind":"Pod"}`,
		}[r.RequestURI]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"nothing here"}`
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	ctx := context.Background()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))

	stranger, err := New(ctx, kubeconfig(srv.URL, "", "token: t"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.NewDynamic(ctx); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("an unknown authority is accepted: %v", err)
	}
	c, err := New(ctx, kubeconfig(srv.URL, ", certificate-authority-data: "+ca, "token: t"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.NewDynamic(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ version, kind, namespace, name, wanted string }{
		{"v1", "Pod", "n", "../secrets?x", ""},
		{"v1", "Only", "", "a/b", ""},
		{"g/v1", "Only", "", "a/b", ""},
		{"v1", "Twin", "", "a", "Multiple matches"},
		{"v1", "Nope", "", "a", "No matches"},
		{"z/v1", "Pod", "n", "a", "No matches"},
		{"v1", "Pod", "n", "gone", "nothing here"},
	} {
		_, err := d.Read(ctx, tc.version, tc.kind, tc.namespace, tc.name)
		if (err == nil) != (tc.wanted == "") || err != nil && !strings.Contains(err.Error(), tc.wanted) {
			t.Errorf("%+v: %v (%v)", tc, err, seen[len(seen)-1])
		}
	}
	if _, err := d.Read(ctx, "v1", "Pod", "n", "gone"); !IsNotFound(err) {
		t.Errorf("not a 404: %v", err)
	}
}
