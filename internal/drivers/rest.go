package drivers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

// The state of the machines and the renewal of the keys go through the REST API of the
// providers: their SDK would weigh more than the API itself.

// restError is a refusal of the API of a provider.
type restError struct {
	provider string
	status   int
	body     string
}

func (e *restError) Error() string {
	return fmt.Sprintf("%s answered %d: %s", e.provider, e.status, e.body)
}

func isNotFound(err error) bool {
	var e *restError
	return errors.As(err, &e) && e.status == http.StatusNotFound
}

// errNoOwnKeys is for a bucket or a registry which has no user of its own at its provider:
// the only keys which could open it would also open those of the others.
func errNoOwnKeys(name string) error {
	return errs.New(http.StatusBadRequest, "no_dedicated_credentials", "%s has no user of its own at its provider, so it can't have keys: create a new one, then copy the content to it", name)
}

// rest is a call to the API of a provider. The body is an object, sent as JSON, or a form.
func rest(ctx context.Context, provider, method, address string, header map[string]string, body any) (py.Dict, error) {
	return restWith(ctx, httpClient(), provider, method, address, header, body)
}

func restWith(ctx context.Context, client *http.Client, provider, method, address string, header map[string]string, body any) (py.Dict, error) {
	v, err := restValue(ctx, client, provider, method, address, header, body)
	return py.AsDict(v), err
}

// restValue is restWith for the APIs which also answer lists. An empty answer is an empty object.
func restValue(ctx context.Context, client *http.Client, provider, method, address string, header map[string]string, body any) (any, error) {
	var content io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case url.Values:
		content, contentType = strings.NewReader(b.Encode()), "application/x-www-form-urlencoded"
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		content, contentType = bytes.NewReader(raw), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, address, content) // #nosec G704 -- the hosts of the providers, or the one of the configuration
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req) // #nosec G704
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if !py.IsResponseOK(res.StatusCode) {
		return nil, &restError{provider, res.StatusCode, string(raw[:min(len(raw), 500)])}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return py.Dict{}, nil
	}
	return py.Decode(raw)
}

// at follows the keys of nested objects.
func at(v any, keys ...string) any {
	for _, k := range keys {
		v = py.AsDict(v)[k]
	}
	return v
}

// firstItem is the first object of a list, nil when it's empty.
func firstItem(v any) py.Dict {
	if l := py.AsList(v); len(l) > 0 {
		return py.AsDict(l[0])
	}
	return nil
}

// withKeys is the answer of the creation of a bucket or of a registry, from the outputs
// endpoint, access_key and secret_key of its stack.
func withKeys(out py.Dict, err error) (py.Dict, error) {
	if err != nil {
		return nil, err
	}
	res := py.Dict{"status": "active"}
	for _, k := range []string{"endpoint", "access_key", "secret_key"} {
		if res[k], err = output(out, k); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func keys(access, secret any) (py.Dict, error) {
	if py.IsEmpty(access) || py.IsEmpty(secret) {
		return nil, errors.New("the provider didn't return the new keys")
	}
	return py.Dict{"access_key": access, "secret_key": secret}, nil
}

// bucketName and registryName are the names of the stacks, and of the resources on the provider.
func bucketName(b *models.Bucket) string { return util.Rehash(py.Val(b.Name), b.Hash) }

func registryName(r *models.Registry) string { return util.Rehash(py.Val(r.Name), r.Hash) }

// zoneConfig is a key of the zone of a provider, or its default value.
func zoneConfig(ctx context.Context, provider, key, region, zone, byDefault string) (string, error) {
	v, err := SpecificConfig(ctx, provider, key, region, zone)
	if err != nil {
		return "", err
	}
	if py.IsNotEmpty(v) {
		return py.Str(v), nil
	}
	if byDefault == "" {
		return "", fmt.Errorf("%s isn't configured for the zone %s of %s in %s", key, zone, region, provider)
	}
	return byDefault, nil
}

// size is what a type of machine has: some providers have no such types, they're
// described in the instance_types of the zone only.
type size struct{ cores, ram, disk int } // GB

func machineSize(ctx context.Context, provider, region, zone, instanceType string) (size, error) {
	types, err := SpecificConfig(ctx, provider, "instance_types", region, zone)
	if err != nil {
		return size{}, err
	}
	for _, t := range py.AsList(types) {
		if d := py.AsDict(t); d["type"] == instanceType {
			s := size{leadingInt(d["core"]), leadingInt(d["ram"]), leadingInt(d["disk"])}
			if s.cores < 1 || s.ram < 1 {
				return size{}, fmt.Errorf("the type %s of %s needs its core and its ram in cloud_environments.yml", instanceType, provider)
			}
			return s, nil
		}
	}
	return size{}, fmt.Errorf("the type %s doesn't exist in the zone %s of %s in %s", instanceType, zone, region, provider)
}

// leadingInt is the number at the beginning of "4 GB", 0 when there's none.
func leadingInt(v any) int {
	n, _, _ := strings.Cut(strings.TrimSpace(py.Str(v)), " ")
	i, err := strconv.Atoi(n)
	if err != nil {
		return 0
	}
	return i
}

// base64Of encodes a cloud-init script, for the providers which want it encoded.
func base64Of(script pulumi.StringInput) pulumi.StringOutput {
	return script.ToStringOutput().ApplyT(func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }).(pulumi.StringOutput)
}

func strs(v ...string) pulumi.StringArray { return pulumi.ToStringArray(v) }

// noDNS is embedded by the drivers which don't manage DNS zones: the records of their
// machines are created by the driver of the zone.
type noDNS struct{}

var errNoDNS = errs.New(http.StatusNotImplemented, "dns_not_supported", "this provider doesn't manage DNS zones")

func (noDNS) CreateDNSRecords(context.Context, string, py.Dict, any, string) (any, error) {
	return nil, errNoDNS
}

func (noDNS) ListDNSRecords(context.Context) ([]any, error) { return nil, errNoDNS }

func (noDNS) CreateCustomDNSRecord(context.Context, string, string, string, any, any) (any, error) {
	return nil, errNoDNS
}

func (noDNS) DeleteDNSRecords(context.Context, any, string, string) (any, error) {
	return nil, errNoDNS
}

// noRefresh is embedded by the drivers which have nothing to read again.
type noRefresh struct{}

func (noRefresh) RefreshInstance(context.Context, string, py.Dict, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (noRefresh) RefreshBucket(context.Context, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (noRefresh) RefreshRegistry(context.Context, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

// stackStorage deletes the buckets and the registries whose stack has everything.
type stackStorage struct{}

func (stackStorage) DeleteBucket(ctx context.Context, b *models.Bucket, email string) error {
	return DestroyStack(ctx, bucketName(b), email)
}

func (stackStorage) DeleteRegistry(ctx context.Context, r *models.Registry, email string) error {
	return DestroyStack(ctx, registryName(r), email)
}
