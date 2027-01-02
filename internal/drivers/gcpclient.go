package drivers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

const (
	gcpScope       = "https://www.googleapis.com/auth/cloud-platform"
	iamAPI         = "https://iam.googleapis.com/v1/"
	computeAPI     = "https://compute.googleapis.com/compute/v1/"
	dnsAPI         = "https://dns.googleapis.com/dns/v1/"
	artifactAPI    = "https://artifactregistry.googleapis.com/"
	gcsDefaultHost = "https://storage.googleapis.com"
)

// gcpClient calls the REST APIs of Google with the service account of the configuration.
type gcpClient struct {
	project string
	http    *http.Client
}

// gcpCredentials is the JSON of the service account.
func gcpCredentials() (string, error) {
	s, err := py.Unbase64(os.Getenv("GCP_APPLICATION_CREDENTIALS"))
	if err == nil && py.IsDisabled(s) {
		err = errors.New("GCP_APPLICATION_CREDENTIALS isn't configured")
	}
	return s, err
}

func gcpProject() string { return py.Env("GCP_PROJECT_ID", "") }

func gcpToken(ctx context.Context, credentials []byte) (context.Context, oauth2.TokenSource, error) {
	c, err := google.JWTConfigFromJSON(credentials, gcpScope)
	if err != nil {
		return ctx, nil, errors.New("invalid GCP credentials") // the cause could quote them
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, httpClient())
	return ctx, c.TokenSource(ctx), nil
}

func newGCP(ctx context.Context) (*gcpClient, error) {
	credentials, err := gcpCredentials()
	if err != nil {
		return nil, err
	}
	ctx, source, err := gcpToken(ctx, []byte(credentials))
	if err != nil {
		return nil, err
	}
	c := oauth2.NewClient(ctx, source)
	c.Timeout = httpClient().Timeout
	return &gcpClient{gcpProject(), c}, nil
}

// call sends a request, and decodes its answer. A refusal is an error.
func (g *gcpClient) call(ctx context.Context, method, link string, query url.Values, body any) (py.Dict, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	if len(query) > 0 {
		link += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, link, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := g.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	v, err := py.Decode(b)
	d := py.AsDict(v)
	if !py.IsResponseOK(res.StatusCode) {
		message := py.AsStr(py.AsDict(d["error"])["message"])
		return nil, &restError{"gcp", res.StatusCode, method + " " + req.URL.Path + ": " + message}
	}
	if len(b) == 0 {
		return nil, nil
	}
	return d, err
}

// each reads all the pages of a list, until f returns false.
func (g *gcpClient) each(ctx context.Context, link string, query url.Values, key string, f func(py.Dict) bool) error {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	for {
		page, err := g.call(ctx, http.MethodGet, link, q, nil)
		if err != nil {
			return err
		}
		for _, x := range py.AsList(page[key]) {
			if d := py.AsDict(x); d != nil && !f(d) {
				return nil
			}
		}
		next := py.AsStr(page["nextPageToken"])
		if next == "" {
			return nil
		}
		q.Set("pageToken", next)
	}
}

// storageURL is the storage API, or its emulator when there's one.
func storageURL(path string) string {
	host := py.EnvOr("STORAGE_EMULATOR_HOST", gcsDefaultHost)
	if !strings.Contains(host, "://") {
		host = "http://" + host
	}
	return strings.TrimSuffix(host, "/") + "/storage/v1/" + path
}

// saName is the id of the service account of a bucket or of a registry: 30 characters at most.
func saName(name string) string {
	const longest = 27
	if len(name) > longest {
		sum := sha256.Sum256([]byte(name))
		name = name[:longest-9] + "-" + hex.EncodeToString(sum[:4])
	}
	return name + "-sa"
}

func (g *gcpClient) saEmail(name string) string {
	return saName(name) + "@" + g.project + ".iam.gserviceaccount.com"
}

// createServiceAccount returns the email and the id of the account.
func (g *gcpClient) createServiceAccount(ctx context.Context, name string) (email, id string, err error) {
	name = saName(name)
	d, err := g.call(ctx, http.MethodPost, iamAPI+"projects/"+g.project+"/serviceAccounts", nil, py.Dict{
		"accountId": name, "serviceAccount": py.Dict{"displayName": name},
	})
	return py.AsStr(d["email"]), py.AsStr(d["uniqueId"]), err
}

func (g *gcpClient) deleteServiceAccount(ctx context.Context, name string) error {
	_, err := g.call(ctx, http.MethodDelete, iamAPI+"projects/"+g.project+"/serviceAccounts/"+g.saEmail(name), nil, nil)
	if isNotFound(err) {
		return nil
	}
	return err
}

const (
	// dockerKeyUser is the login of docker whose password is the key of a service account.
	dockerKeyUser = "_json_key_base64"
	// registryRole reads, writes and deletes the images, without the settings of the repository.
	registryRole       = "roles/artifactregistry.repoAdmin"
	formerRegistryRole = "roles/artifactregistry.admin"
)

// createDockerKey creates a key of the service account, which doesn't expire, unlike its tokens.
func (g *gcpClient) createDockerKey(ctx context.Context, email string) (name string, credentials py.Dict, err error) {
	key, err := g.call(ctx, http.MethodPost, iamAPI+"projects/-/serviceAccounts/"+email+"/keys", nil, py.Dict{})
	if err != nil {
		return "", nil, err
	}
	credentials, err = keys(dockerKeyUser, key["privateKeyData"]) // already in base64
	return py.AsStr(key["name"]), credentials, err
}

func (g *gcpClient) repository(name, region string) string {
	return artifactAPI + "v1/projects/" + g.project + "/locations/" + url.PathEscape(region) + "/repositories/" + url.PathEscape(name)
}

// registryAccess creates the service account of a registry, allows it (and everyone to
// read, when it's public), and returns its key.
func (g *gcpClient) registryAccess(ctx context.Context, name, region, registryType string) (py.Dict, error) {
	email, _, err := g.createServiceAccount(ctx, name)
	if err != nil {
		return nil, err
	}
	bindings := []any{py.Dict{"role": registryRole, "members": []any{"serviceAccount:" + email}}}
	if registryType == "public" {
		bindings = append([]any{py.Dict{"role": "roles/artifactregistry.reader", "members": []any{"allUsers"}}}, bindings...)
	}
	// a new service account isn't known everywhere at once
	if err := eventually(ctx, func() error {
		_, err := g.call(ctx, http.MethodPost, g.repository(name, region)+":setIamPolicy", nil, py.Dict{"policy": py.Dict{"bindings": bindings}})
		return err
	}); err != nil {
		return nil, err
	}
	_, res, err := g.createDockerKey(ctx, email)
	return res, err
}

// renewRegistryKey gives a new key to the service account of a registry, then deletes the
// former ones.
func (g *gcpClient) renewRegistryKey(ctx context.Context, name, region string) (py.Dict, error) {
	email := g.saEmail(name)
	if err := g.limitRegistryRole(ctx, name, region, "serviceAccount:"+email); err != nil {
		return nil, err
	}
	link := iamAPI + "projects/-/serviceAccounts/" + email + "/keys"
	old, err := g.call(ctx, http.MethodGet, link, url.Values{"keyTypes": {"USER_MANAGED"}}, nil)
	if err != nil {
		return nil, err
	}
	created, res, err := g.createDockerKey(ctx, email)
	if err != nil {
		return nil, err
	}
	for _, k := range py.AsList(old["keys"]) {
		key := py.AsStr(py.AsDict(k)["name"])
		if key == "" || key == created {
			continue
		}
		if _, err := g.call(ctx, http.MethodDelete, iamAPI+key, nil, nil); err != nil && !isNotFound(err) {
			logger.Errorf(ctx, "[gcp] a former key of %s can't be deleted: %v", name, err)
		}
	}
	return res, nil
}

// limitRegistryRole replaces the role of the registries whose key was a token of one hour.
func (g *gcpClient) limitRegistryRole(ctx context.Context, name, region, member string) error {
	policy, err := g.call(ctx, http.MethodGet, g.repository(name, region)+":getIamPolicy", nil, nil)
	if err != nil {
		return err
	}
	changed := false
	for _, b := range py.AsList(policy["bindings"]) {
		if d := py.AsDict(b); d["role"] == formerRegistryRole && len(py.AsList(d["members"])) == 1 && py.AsList(d["members"])[0] == member {
			d["role"], changed = registryRole, true
		}
	}
	if !changed {
		return nil
	}
	_, err = g.call(ctx, http.MethodPost, g.repository(name, region)+":setIamPolicy", nil, py.Dict{"policy": policy})
	return err
}

// publicACL adds the read access of everyone to the ACL of a bucket or of an object.
func (g *gcpClient) publicACL(ctx context.Context, path string) error {
	d, err := g.call(ctx, http.MethodGet, storageURL(path+"/acl"), nil, nil)
	if err != nil {
		return err
	}
	acl, public := []any{}, false
	for _, x := range py.AsList(d["items"]) {
		e := py.AsDict(x)
		acl = append(acl, py.Dict{"entity": e["entity"], "role": e["role"]})
		public = public || e["entity"] == "allUsers" && e["role"] == "READER"
	}
	if !public {
		acl = append(acl, py.Dict{"entity": "allUsers", "role": "READER"})
	}
	_, err = g.call(ctx, http.MethodPatch, storageURL(path), url.Values{"projection": {"full"}}, py.Dict{"acl": acl})
	return err
}

// bucketAccess creates the service account of a bucket, gives it the rights on the
// bucket and returns its key.
func (g *gcpClient) bucketAccess(ctx context.Context, name, bucketType string) (key, secret, account any, err error) {
	email, id, err := g.createServiceAccount(ctx, name)
	if err != nil {
		return nil, nil, nil, err
	}
	var bucket py.Dict
	if err := g.each(ctx, storageURL("b"), url.Values{"project": {g.project}, "projection": {"noAcl"}}, "items", func(b py.Dict) bool {
		if strings.HasPrefix(py.AsStr(b["name"]), name) {
			bucket = b
		}
		return bucket == nil
	}); err != nil {
		return nil, nil, nil, err
	}
	if bucket == nil {
		err := fmt.Errorf("Bucket not found : project_id = %s, hashed_bucket_name = %s", g.project, name) //nolint:staticcheck // former message
		logger.Errorf(ctx, "%v", err)
		return nil, nil, nil, err
	}
	public := bucketType == "public-read"
	conf := py.AsDict(bucket["iamConfiguration"])
	if conf == nil {
		conf = py.Dict{}
	}
	conf["publicAccessPrevention"] = "enforced"
	if public {
		conf["publicAccessPrevention"] = "inherited"
	}
	uniform := py.AsDict(conf["uniformBucketLevelAccess"])
	if uniform == nil {
		uniform = py.Dict{}
	}
	uniform["enabled"] = false
	conf["uniformBucketLevelAccess"], bucket["iamConfiguration"] = uniform, conf
	path := "b/" + url.PathEscape(py.AsStr(bucket["name"]))
	if _, err := g.call(ctx, http.MethodPut, storageURL(path), url.Values{"projection": {"full"}}, bucket); err != nil {
		return nil, nil, nil, err
	}
	policy, err := g.call(ctx, http.MethodGet, storageURL(path+"/iam"), url.Values{"optionsRequestedPolicyVersion": {"3"}}, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, err := g.call(ctx, http.MethodPut, storageURL(path+"/iam"), nil, py.Dict{
		"resourceId": "/" + path, "etag": policy["etag"], "version": policy["version"],
		"bindings": append(py.AsList(policy["bindings"]), py.Dict{"role": "roles/storage.admin", "members": []any{"serviceAccount:" + email}}),
	}); err != nil {
		return nil, nil, nil, err
	}
	if public {
		if err := g.publicACL(ctx, path); err != nil {
			return nil, nil, nil, err
		}
		var objects []string
		if err := g.each(ctx, storageURL(path+"/o"), url.Values{"projection": {"noAcl"}}, "items", func(o py.Dict) bool {
			objects = append(objects, py.AsStr(o["name"]))
			return true
		}); err != nil {
			return nil, nil, nil, err
		}
		for _, o := range objects {
			if err := g.publicACL(ctx, path+"/o/"+url.PathEscape(o)); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	key, secret, err = g.createKey(ctx, email)
	return key, secret, id, err
}

func (g *gcpClient) keysURL(id string) string {
	return storageURL("projects/" + g.project + "/hmacKeys" + id)
}

func (g *gcpClient) createKey(ctx context.Context, email string) (key, secret any, err error) {
	d, err := g.call(ctx, http.MethodPost, g.keysURL(""), url.Values{"serviceAccountEmail": {email}}, nil)
	return py.AsDict(d["metadata"])["accessId"], d["secret"], err
}

// renewKey replaces the key of the service account of a bucket, or gives it the first one.
func (g *gcpClient) renewKey(ctx context.Context, name string) (key, secret any, err error) {
	email, old := g.saEmail(name), ""
	if err := g.each(ctx, g.keysURL(""), nil, "items", func(k py.Dict) bool {
		if k["serviceAccountEmail"] == email {
			old = py.AsStr(k["accessId"])
		}
		return true
	}); err != nil {
		return nil, nil, err
	}
	if old == "" {
		if key, secret, err = g.createKey(ctx, email); isNotFound(err) {
			err = errNoOwnKeys(name)
		}
		return key, secret, err
	}
	link := g.keysURL("/" + url.PathEscape(old))
	if _, err := g.call(ctx, http.MethodGet, link, nil, nil); err != nil {
		return nil, nil, err
	}
	// only an inactive key can be deleted
	if _, err := g.call(ctx, http.MethodPut, link, nil, py.Dict{"state": "INACTIVE"}); err != nil {
		return nil, nil, err
	}
	if _, err := g.call(ctx, http.MethodDelete, link, nil, nil); err != nil {
		return nil, nil, err
	}
	return g.createKey(ctx, email)
}

func (g *gcpClient) managedZone(zone string) string {
	return dnsAPI + "projects/" + g.project + "/managedZones/" + url.PathEscape(zone)
}

func (g *gcpClient) instances(zone, path string) string {
	return computeAPI + "projects/" + g.project + "/zones/" + zone + "/instances" + path
}
