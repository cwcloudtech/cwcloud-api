package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"cwcloud-api/internal/py"
)

// APIError is an answer of the API server which isn't a success.
type APIError struct {
	Status int
	Reason string
	Header http.Header
	Body   []byte
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("(%d)\nReason: %s\n", e.Status, e.Reason)
	if len(e.Header) > 0 {
		s += "HTTP response headers: HTTPHeaderDict({" + headers(e.Header) + "})\n"
	}
	if len(e.Body) > 0 {
		s += "HTTP response body: " + text(e.Body) + "\n"
	}
	return s
}

// Message is the one of the Status object, or an error when the body has none.
func (e *APIError) Message() (string, error) {
	v, err := py.Decode(e.Body)
	if err != nil {
		return "", e
	}
	m, ok := py.AsDict(v)["message"]
	if !ok {
		return "", e
	}
	return py.Str(m), nil
}

// text replaces every invalid byte.
func text(b []byte) string { return string([]rune(string(b))) }

func headers(h http.Header) string {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	for i, k := range names {
		names[i] = fmt.Sprintf("'%s': '%s'", k, strings.Join(h[k], ", "))
	}
	return strings.Join(names, ", ")
}

// ConnectionError is a cluster which can't be reached.
type ConnectionError struct {
	Host, Path string
	Cause      error
}

func (e *ConnectionError) Error() string {
	return fmt.Sprintf("%s: Max retries exceeded with url: %s (Caused by %v)", e.Host, e.Path, e.Cause)
}

func (e *ConnectionError) Unwrap() error { return e.Cause }

// IsNotFound tells whether the API server answered 404.
func IsNotFound(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// Path joins escaped segments: Path("api", "v1", "namespaces", name).
func Path(segments ...string) string {
	var b strings.Builder
	for _, s := range segments {
		b.WriteString("/" + strings.ReplaceAll(url.PathEscape(s), "+", "%2B"))
	}
	return b.String()
}

func (c *Client) send(ctx context.Context, method, path, contentType string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.host+path, bytes.NewReader(body))
	if err != nil {
		return nil, &ConnectionError{c.host, path, errors.New("invalid URL")}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "cwcloud-api")
	if c.authorization != "" {
		req.Header.Set("Authorization", c.authorization)
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, &ConnectionError{c.host, path, err}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return nil, &APIError{resp.StatusCode, http.StatusText(resp.StatusCode), resp.Header, b}
}

// Do sends a request whose body, if any, is a manifest. The objects of the answer are
// py.Obj, with the keys in their order.
func (c *Client) Do(ctx context.Context, method, path, contentType string, manifest any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	var body []byte
	if manifest != nil {
		var err error
		if body, err = py.JSON(manifest); err != nil {
			return nil, err
		}
	}
	resp, err := c.send(ctx, method, path, contentType, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &ConnectionError{c.host, path, err}
	}
	v, err := py.DecodeOrdered(b)
	if err != nil {
		return nil, fmt.Errorf("the answer of the cluster isn't a JSON document: %w", err)
	}
	return v, nil
}

// Get reads a path.
func (c *Client) Get(ctx context.Context, path string) (any, error) {
	return c.Do(ctx, http.MethodGet, path, "", nil)
}

// List reads the items of a collection.
func (c *Client) List(ctx context.Context, path string) ([]any, error) {
	v, err := c.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	items, ok := At(v, "items").([]any)
	if !ok {
		return nil, errors.New("Invalid value for `items`, must not be `None`")
	}
	return items, nil
}

// Version is the version and the platform of the server.
func (c *Client) Version(ctx context.Context) (version, platform string, err error) {
	v, err := c.Get(ctx, "/version/")
	if err != nil {
		return "", "", err
	}
	for _, k := range [][2]string{{"buildDate", "build_date"}, {"gitVersion", "git_version"}, {"platform", "platform"}} {
		if At(v, k[0]) == nil {
			return "", "", fmt.Errorf("Invalid value for `%s`, must not be `None`", k[1])
		}
	}
	return py.Str(At(v, "gitVersion")), py.Str(At(v, "platform")), nil
}

// Logs follows the logs of a pod: the body ends with the pod or the context.
func (c *Client) Logs(ctx context.Context, namespace, pod, container string, tail int64) (io.ReadCloser, error) {
	q := url.Values{"follow": {"True"}, "tailLines": {fmt.Sprint(tail)}}
	if py.IsNotBlank(container) {
		q.Set("container", container)
	}
	resp, err := c.send(ctx, http.MethodGet, Path("api", "v1", "namespaces", namespace, "pods", pod, "log")+"?"+q.Encode(), "", nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// At follows the keys (string) and the indexes (int) of a document: nil when one of them
// is missing.
func At(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			o, _ := v.(py.Obj)
			v = o.Get(k)
		case int:
			l, _ := v.([]any)
			if k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

// Str is the text at that path, "" when it's missing.
func Str(v any, path ...any) string {
	if x := At(v, path...); x != nil {
		return py.Str(x)
	}
	return ""
}

// Items is the list at that path, an empty one when it's missing.
func Items(v any, path ...any) []any {
	l, _ := At(v, path...).([]any)
	return l
}

type resource struct {
	base       string
	plural     string
	namespaced bool
}

func (r resource) path(namespace, name string) string {
	p := r.base
	if r.namespaced && namespace != "" {
		p += Path("namespaces", namespace)
	}
	p += Path(r.plural)
	if name != "" {
		p += Path(name)
	}
	return p
}

// Dynamic handles any kind of object: the API server is asked for the ones it knows.
type Dynamic struct {
	*Client
	groups []any
	known  map[string][]any
}

// NewDynamic starts the discovery of the resources.
func (c *Client) NewDynamic(ctx context.Context) (*Dynamic, error) {
	v, err := c.Get(ctx, "/apis")
	if err != nil {
		return nil, err
	}
	groups, ok := At(v, "groups").([]any)
	if !ok {
		return nil, errors.New("the cluster doesn't list its API groups")
	}
	return &Dynamic{Client: c, groups: groups, known: map[string][]any{}}, nil
}

// lookup lists the resources of that kind in a group and version.
func (d *Dynamic) lookup(ctx context.Context, base, kind string) ([]resource, error) {
	raw, ok := d.known[base]
	if !ok {
		v, err := d.Get(ctx, base)
		var refused *APIError
		var syntax *json.SyntaxError
		switch {
		case err == nil:
			raw = Items(v, "resources")
		case errors.As(err, &refused) && (refused.Status == http.StatusNotFound || refused.Status == http.StatusServiceUnavailable), errors.As(err, &syntax):
		default:
			return nil, err
		}
		d.known[base] = raw
	}
	out := []resource{}
	for _, r := range raw {
		if name := Str(r, "name"); Str(r, "kind") == kind && !strings.Contains(name, "/") {
			out = append(out, resource{base, name, At(r, "namespaced") == true})
		}
	}
	return out, nil
}

// find looks for the only resource of that kind: "v1" is the core API, or else the
// other groups with such a version.
func (d *Dynamic) find(ctx context.Context, apiVersion, kind string) (resource, error) {
	none := fmt.Errorf("No matches found for {'api_version': '%s', 'kind': '%s'}", apiVersion, kind)
	if apiVersion == "" || kind == "" {
		return resource{}, none
	}
	found := []resource{}
	group, version, grouped := strings.Cut(apiVersion, "/")
	if !grouped {
		version = apiVersion
		core := []resource{}
		if apiVersion == "v1" {
			var err error
			if core, err = d.lookup(ctx, "/api/v1", kind); err != nil {
				return resource{}, err
			}
		}
		if len(core) > 0 {
			return core[0], nil
		}
	}
	for _, g := range d.groups {
		if grouped && Str(g, "name") != group {
			continue
		}
		for _, v := range Items(g, "versions") {
			if Str(v, "version") != version {
				continue
			}
			l, err := d.lookup(ctx, "/apis"+Path(Str(g, "name"), version), kind)
			if err != nil {
				return resource{}, err
			}
			found = append(found, l...)
		}
	}
	switch len(found) {
	case 0:
		return resource{}, none
	case 1:
		return found[0], nil
	}
	return resource{}, fmt.Errorf("Multiple matches found for {'api_version': '%s', 'kind': '%s'}", apiVersion, kind)
}

func (r resource) check(namespace, name string) error {
	if name == "" {
		return errors.New("name is required for " + r.plural)
	}
	if r.namespaced && namespace == "" {
		return errors.New("Namespace is required for " + r.plural)
	}
	return nil
}

// Read is an object of the cluster.
func (d *Dynamic) Read(ctx context.Context, apiVersion, kind, namespace, name string) (any, error) {
	r, err := d.find(ctx, apiVersion, kind)
	if err != nil {
		return nil, err
	}
	return d.Get(ctx, r.path(namespace, name))
}

// Create adds the manifest in the namespace.
func (d *Dynamic) Create(ctx context.Context, apiVersion, kind, namespace string, manifest any) error {
	r, err := d.find(ctx, apiVersion, kind)
	if err != nil {
		return err
	}
	if r.namespaced && namespace == "" {
		return errors.New("Namespace is required for " + r.plural)
	}
	_, err = d.Do(ctx, http.MethodPost, r.path(namespace, ""), "application/json", manifest)
	return err
}

// Replace puts the manifest in place of the object. Without name or namespace, they're
// the ones of the manifest.
func (d *Dynamic) Replace(ctx context.Context, apiVersion, kind, namespace, name string, manifest any) error {
	r, err := d.find(ctx, apiVersion, kind)
	if err != nil {
		return err
	}
	if name == "" {
		name = Str(manifest, "metadata", "name")
	}
	if namespace == "" {
		namespace = Str(manifest, "metadata", "namespace")
	}
	if err := r.check(namespace, name); err != nil {
		return err
	}
	_, err = d.Do(ctx, http.MethodPut, r.path(namespace, name), "application/json", manifest)
	return err
}

// Remove deletes an object.
func (d *Dynamic) Remove(ctx context.Context, apiVersion, kind, namespace, name string) error {
	r, err := d.find(ctx, apiVersion, kind)
	if err != nil {
		return err
	}
	if err := r.check(namespace, name); err != nil {
		return err
	}
	_, err = d.Do(ctx, http.MethodDelete, r.path(namespace, name), "", nil)
	return err
}

// Apply creates the objects, or patches the ones which exist.
func (d *Dynamic) Apply(ctx context.Context, manifests []any) error {
	for _, m := range manifests {
		name, namespace := Str(m, "metadata", "name"), Str(m, "metadata", "namespace")
		kind := Str(m, "kind")
		r, err := d.find(ctx, Str(m, "apiVersion"), kind)
		if err == nil {
			err = r.check(namespace, name)
		}
		if err == nil {
			_, err = d.Get(ctx, r.path(namespace, name))
		}
		if err == nil {
			_, err = d.Do(ctx, http.MethodPatch, r.path(namespace, name), "application/merge-patch+json", m)
		}
		if IsNotFound(err) {
			_, err = d.Do(ctx, http.MethodPost, r.path(namespace, ""), "application/json", m)
		}
		if err != nil {
			return fmt.Errorf("%s %s: %w", kind, name, err)
		}
	}
	return nil
}
