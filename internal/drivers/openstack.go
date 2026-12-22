package drivers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"cwcloud-api/internal/py"
)

// openstack is a session on a region of OpenStack (the public cloud of OVH).
type openstack struct {
	token    string
	services map[string]string // endpoints by type: compute, network
}

// newOpenstack signs in with the password of the OS_* variables.
func newOpenstack(ctx context.Context, region string) (*openstack, error) {
	base := strings.TrimSuffix(os.Getenv("OS_AUTH_URL"), "/")
	if base == "" {
		return nil, errors.New("OS_AUTH_URL isn't configured")
	}
	if !strings.HasSuffix(base, "/v3") {
		base += "/v3"
	}
	domain := py.Dict{"name": os.Getenv("OS_DOMAIN_NAME")}
	o := &openstack{services: map[string]string{}}
	header, body, err := o.call(ctx, http.MethodPost, base+"/auth/tokens", py.Dict{"auth": py.Dict{
		"identity": py.Dict{"methods": []string{"password"}, "password": py.Dict{"user": py.Dict{
			"name": os.Getenv("OS_USERNAME"), "password": os.Getenv("OS_PASSWORD"), "domain": domain,
		}}},
		"scope": py.Dict{"project": py.Dict{"name": os.Getenv("OS_TENANT_NAME"), "domain": domain}},
	}})
	if err != nil {
		return nil, err
	}
	o.token = header.Get("X-Subject-Token")
	for _, s := range py.AsList(py.AsDict(body["token"])["catalog"]) {
		s := py.AsDict(s)
		for _, e := range py.AsList(s["endpoints"]) {
			e := py.AsDict(e)
			if e["interface"] == "public" && (e["region"] == region || e["region_id"] == region) {
				o.services[py.AsStr(s["type"])] = strings.TrimSuffix(py.AsStr(e["url"]), "/")
				break
			}
		}
	}
	return o, nil
}

type openstackError struct {
	status  int
	message string
}

func (e openstackError) Error() string { return e.message }

func (o *openstack) call(ctx context.Context, method, link string, body any) (http.Header, py.Dict, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, link, r) // #nosec G704 -- the endpoints of the catalog of the provider
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if o.token != "" {
		req.Header.Set("X-Auth-Token", o.token)
	}
	res, err := httpClient().Do(req) // #nosec G704
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, nil, err
	}
	if !py.IsResponseOK(res.StatusCode) {
		return nil, nil, openstackError{res.StatusCode, fmt.Sprintf("openstack: %d %s %s: %.500s", res.StatusCode, method, req.URL.Path, b)}
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return res.Header, nil, nil
	}
	v, err := py.Decode(b)
	return res.Header, py.AsDict(v), err
}

func (o *openstack) service(name string) (string, error) {
	if u := o.services[name]; u != "" {
		return u, nil
	}
	return "", fmt.Errorf("openstack: no %s service in this region", name)
}

// network is the network of that name.
func (o *openstack) network(ctx context.Context, name string) (py.Dict, error) {
	base, err := o.service("network")
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(base, "/v2.0") {
		base += "/v2.0"
	}
	_, d, err := o.call(ctx, http.MethodGet, base+"/networks?name="+url.QueryEscape(name), nil)
	if err != nil {
		return nil, err
	}
	return one(py.AsList(d["networks"]), name)
}

// one is the only object of that name.
func one(l []any, name string) (py.Dict, error) {
	var found py.Dict
	for _, x := range l {
		d := py.AsDict(x)
		if d["name"] != name && d["id"] != name {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("openstack: several resources are named %s", name)
		}
		found = d
	}
	if found == nil {
		return nil, fmt.Errorf("openstack: %w: %s", errNotFound, name)
	}
	return found, nil
}

var errNotFound = errors.New("resource not found")

// server is the machine of that name or id, nil when there's none.
func (o *openstack) server(ctx context.Context, name string) (py.Dict, error) {
	base, err := o.service("compute")
	if err != nil {
		return nil, err
	}
	get := func(id string) (py.Dict, error) {
		_, d, err := o.call(ctx, http.MethodGet, base+"/servers/"+url.PathEscape(id), nil)
		return py.AsDict(d["server"]), err
	}
	s, err := get(name)
	var refused openstackError
	if err == nil || !errors.As(err, &refused) || (refused.status != http.StatusNotFound && refused.status != http.StatusBadRequest) {
		return s, err
	}
	var all []any // the filter is a regular expression: other names may match
	for next := base + "/servers/detail?name=" + url.QueryEscape(name); next != ""; {
		_, d, err := o.call(ctx, http.MethodGet, next, nil)
		if err != nil {
			return nil, err
		}
		all, next = append(all, py.AsList(d["servers"])...), ""
		for _, l := range py.AsList(d["servers_links"]) {
			if l := py.AsDict(l); l["rel"] == "next" {
				next = py.AsStr(l["href"])
			}
		}
	}
	found, err := one(all, name)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return get(py.Str(found["id"]))
}

func (o *openstack) action(ctx context.Context, id string, action py.Dict) error {
	base, err := o.service("compute")
	if err != nil {
		return err
	}
	_, _, err = o.call(ctx, http.MethodPost, base+"/servers/"+url.PathEscape(id)+"/action", action)
	return err
}
