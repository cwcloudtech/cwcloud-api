package drivers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// fakeClever answers like the API of Clever Cloud (https://api.clever-cloud.com/openapi.json)
// and like the S3 of Cellar.
type fakeClever struct {
	t       *testing.T
	owner   string
	addons  []py.Dict           // as the platform lists them
	buckets map[string][]string // by real id
	full    []string            // the buckets with objects
	taken   []string            // the names used by the other customers
	pending int                 // the answers without keys of a new add-on
	secret  string
	odd     bool // the list of the buckets isn't the expected one
	noACL   bool
	acl     string
	calls   []string
}

func newFakeClever(t *testing.T) *fakeClever {
	f := &fakeClever{t: t, owner: "orga_1", addons: []py.Dict{}, buckets: map[string][]string{}, secret: "SK"}
	server := httptest.NewServer(f)
	oldTransport, oldWait := transport, cellarWait
	t.Cleanup(func() {
		server.Close()
		transport, cellarWait = oldTransport, oldWait
	})
	cellarWait = 0
	t.Setenv("CLEVERCLOUD_API_TOKEN", "tok")
	t.Setenv("CLEVERCLOUD_ORGANISATION_ID", "orga_1")
	t.Setenv("CLEVERCLOUD_API_URL", server.URL)
	// the host of Cellar comes from the keys: it's sent to the same server
	transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cellar.test" {
			r = r.Clone(r.Context())
			u, _ := url.Parse(server.URL)
			r.Host, r.URL.Scheme, r.URL.Host = "cellar.test", "http", u.Host
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	return f
}

func (f *fakeClever) add(name, provider string, buckets ...string) {
	n := string(rune('a' + len(f.addons)))
	f.addons = append(f.addons, py.Dict{"id": "addon_" + n, "realId": "cellar_" + n, "name": name, "provider": py.Dict{"id": provider}})
	f.buckets["cellar_"+n] = buckets
}

func (f *fakeClever) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	reply := func(status int, v any) {
		w.WriteHeader(status)
		if v != nil {
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	if r.Host == "cellar.test" {
		f.calls = append(f.calls, "S3 "+r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=AK/") || f.noACL {
			reply(403, nil)
			return
		}
		f.acl = r.Header.Get("X-Amz-Acl")
		reply(200, nil)
		return
	}
	f.calls = append(f.calls, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(raw)))
	if r.Header.Get("Authorization") != "Bearer tok" {
		reply(401, py.Dict{"id": 2001, "message": "Invalid token", "type": "error"})
		return
	}
	body := map[string]any{}
	_ = json.Unmarshal(raw, &body)
	addons := "/v2/organisations/" + f.owner + "/addons"
	switch {
	case r.URL.Path == "/v2/self":
		reply(200, py.Dict{"id": "user_1"})
	case r.URL.Path == "/v2/products/addonproviders":
		reply(200, []any{py.Dict{"id": "kv"}, py.Dict{"id": "cellar-addon", "plans": []any{py.Dict{"id": "plan_1", "slug": "S", "zones": []string{"par", "parhds"}}}}})
	case r.URL.Path == addons && r.Method == http.MethodGet:
		reply(200, f.addons)
	case r.URL.Path == addons:
		f.add(body["name"].(string), body["providerId"].(string))
		reply(200, f.addons[len(f.addons)-1])
	case strings.HasPrefix(r.URL.Path, addons+"/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(r.URL.Path, addons+"/")
		f.addons = slices.DeleteFunc(f.addons, func(a py.Dict) bool { return a["id"] == id })
		reply(200, py.Dict{"id": 1, "type": "success", "message": "deleted"})
	default:
		f.cellar(r, body, reply)
	}
}

func (f *fakeClever) cellar(r *http.Request, body map[string]any, reply func(int, any)) {
	id, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v4/cellar/organisations/"+f.owner+"/cellar/"), "/")
	list, ok := f.buckets[id]
	keys := py.Dict{"host": "cellar.test", "keyId": "AK", "keySecret": f.secret}
	switch call := r.Method + " " + path; {
	case !ok:
		reply(404, nil)
	case call == "GET credentials" && f.pending > 0:
		f.pending--
		reply(404, nil)
	case call == "GET credentials":
		reply(200, keys)
	case call == "POST credentials/renew":
		f.secret = "SK2"
		keys["keySecret"] = f.secret
		reply(200, keys)
	case call == "GET buckets" && f.odd:
		reply(200, py.Dict{"error": "?"})
	case call == "GET buckets":
		items := []any{}
		for _, b := range list {
			items = append(items, py.Dict{"name": b})
		}
		reply(200, py.Dict{"buckets": items, "total": len(items)})
	case call == "POST buckets":
		name := body["name"].(string)
		if slices.Contains(f.taken, name) {
			reply(409, py.Dict{"code": "clever.cellar.bucket-already-exists"})
			return
		}
		f.buckets[id] = append(list, name)
		reply(201, py.Dict{"name": name})
	case strings.HasPrefix(call, "DELETE buckets/"):
		name := strings.TrimPrefix(path, "buckets/")
		if slices.Contains(f.full, name) {
			reply(409, py.Dict{"code": "clever.cellar.bucket-not-empty"})
			return
		}
		f.buckets[id] = slices.DeleteFunc(list, func(b string) bool { return b == name })
		reply(200, nil)
	default:
		f.t.Errorf("unexpected call: %s", r.URL.Path)
		reply(500, nil)
	}
}

// left is the names of the add-ons which are still there.
func (f *fakeClever) left() string {
	var names []string
	for _, a := range f.addons {
		names = append(names, py.Str(a["id"]))
	}
	return strings.Join(names, ",")
}

func cellarModel() *models.Bucket { return &models.Bucket{Name: py.Ptr("Data"), Hash: py.Ptr("x1")} }

func TestCleverCloudCreate(t *testing.T) {
	want := py.Dict{"endpoint": "https://data-x1.cellar.test", "access_key": "AK", "secret_key": "SK", "status": "active"}
	const cellarPath = "/v4/cellar/organisations/orga_1/cellar/cellar_a/"
	private := []string{
		"GET /v2/organisations/orga_1/addons",
		"GET /v2/products/addonproviders",
		`POST /v2/organisations/orga_1/addons {"name":"Data-x1","options":{},"plan":"plan_1","providerId":"cellar-addon","region":"par"}`,
		"GET " + cellarPath + "credentials",
		"POST " + cellarPath + `buckets {"name":"data-x1","versioning":false}`,
	}
	for _, c := range []struct {
		name, kind, acl string
		pending         int
		calls           []string
	}{
		{"private", "private", "", 0, private},
		{"public", "public-read", "public-read", 0, append(slices.Clone(private), "S3 PUT /data-x1?acl=")},
		{"slow add-on", "private", "", 2, slices.Insert(slices.Clone(private), 3, private[3], private[3])},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeClever(t)
			f.pending = c.pending
			got, err := cleverCloud{}.CreateBucket(context.Background(), "a@b.c", "Data-x1", "par", c.kind)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, %v", got, err)
			}
			if !reflect.DeepEqual(f.calls, c.calls) || f.acl != c.acl {
				t.Errorf("acl %q, calls\n%s", f.acl, strings.Join(f.calls, "\n"))
			}
		})
	}
}

// Nothing which would be billed stays after a failure, and nothing else is deleted.
func TestCleverCloudFailedCreation(t *testing.T) {
	for _, c := range []struct {
		name, region string
		set          func(f *fakeClever)
		left         string
		created      bool
	}{
		{"name already taken", "par", func(f *fakeClever) { f.taken = []string{"data-x1"} }, "", true},
		{"no keys", "par", func(f *fakeClever) { f.pending = 100 }, "", true},
		{"no acl", "par", func(f *fakeClever) { f.noACL = true }, "", true},
		{"unknown region", "mtl", func(*fakeClever) {}, "", false},
		{"existing add-on", "par", func(f *fakeClever) { f.add("Data-x1", "cellar-addon") }, "addon_a", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeClever(t)
			c.set(f)
			if _, err := (cleverCloud{}).CreateBucket(context.Background(), "a@b.c", "Data-x1", c.region, "public-read"); err == nil {
				t.Error("no error")
			}
			created := slices.ContainsFunc(f.calls, func(s string) bool { return strings.HasPrefix(s, "POST /v2/") })
			if f.left() != c.left || created != c.created {
				t.Errorf("left %q, calls\n%s", f.left(), strings.Join(f.calls, "\n"))
			}
		})
	}
}

func TestCleverCloudDelete(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(f *fakeClever)
		left string
		fail bool
	}{
		{"alone", func(f *fakeClever) { f.add("Data-x1", "cellar-addon", "data-x1") }, "", false},
		{"bucket already deleted", func(f *fakeClever) { f.add("Data-x1", "cellar-addon") }, "", false},
		{"add-on already deleted", func(f *fakeClever) { f.add("Data-x10", "cellar-addon", "data-x10") }, "addon_a", false},
		{"another bucket", func(f *fakeClever) { f.add("Data-x1", "cellar-addon", "data-x1", "theirs") }, "addon_a", false},
		{"another provider", func(f *fakeClever) { f.add("Data-x1", "postgresql-addon") }, "addon_a", false},
		{"with objects", func(f *fakeClever) {
			f.add("Data-x1", "cellar-addon", "data-x1")
			f.full = []string{"data-x1"}
		}, "addon_a", true},
		{"unexpected list", func(f *fakeClever) {
			f.add("Data-x1", "cellar-addon", "data-x1")
			f.odd = true
		}, "addon_a", true},
		{"same name twice", func(f *fakeClever) {
			f.add("Data-x1", "cellar-addon")
			f.add("Data-x1", "cellar-addon", "data-x1")
		}, "addon_a,addon_b", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeClever(t)
			c.set(f)
			err := cleverCloud{}.DeleteBucket(context.Background(), cellarModel(), "a@b.c")
			if (err != nil) != c.fail || f.left() != c.left {
				t.Errorf("%v, left %q, calls\n%s", err, f.left(), strings.Join(f.calls, "\n"))
			}
			if c.name == "another bucket" && !reflect.DeepEqual(f.buckets["cellar_a"], []string{"theirs"}) {
				t.Errorf("buckets %v", f.buckets)
			}
		})
	}
}

func TestCleverCloudKeys(t *testing.T) {
	ctx := context.Background()
	f := newFakeClever(t)
	if _, err := (cleverCloud{}).UpdateBucketCredentials(ctx, cellarModel()); err == nil {
		t.Error("the keys of a missing add-on were renewed")
	}
	_, err := cleverCloud{}.RefreshBucket(ctx, "a@b.c", "Data-x1")
	if e, ok := errs.As(err); !ok || e.Status != 404 {
		t.Errorf("refresh of a missing add-on: %v", err)
	}
	f.add("Data-x1", "cellar-addon", "data-x1")
	got, err := cleverCloud{}.UpdateBucketCredentials(ctx, cellarModel())
	if err != nil || !reflect.DeepEqual(got, py.Dict{"access_key": "AK", "secret_key": "SK2"}) {
		t.Errorf("got %v, %v", got, err)
	}
	if got, err = (cleverCloud{}).RefreshBucket(ctx, "a@b.c", "Data-x1"); err != nil || got["secret_key"] != "SK2" {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestCleverCloudOwner(t *testing.T) {
	f := newFakeClever(t)
	f.owner = "user_1"
	t.Setenv("CLEVERCLOUD_ORGANISATION_ID", "")
	if _, err := (cleverCloud{}).CreateBucket(context.Background(), "a@b.c", "Data-x1", "par", "private"); err != nil || f.left() != "addon_a" {
		t.Errorf("personal space: %v, calls %q", err, f.calls)
	}
	f.calls = nil
	t.Setenv("CLEVERCLOUD_API_TOKEN", "")
	if _, err := (cleverCloud{}).CreateBucket(context.Background(), "a@b.c", "Data-x1", "par", "private"); err == nil || len(f.calls) > 0 {
		t.Errorf("without a token: %v, calls %q", err, f.calls)
	}
}
