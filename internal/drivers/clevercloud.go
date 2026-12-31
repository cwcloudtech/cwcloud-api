package drivers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

func init() { Register("CleverCloudDriver", func() ProviderDriver { return cleverCloud{} }) }

// cleverCloud only has buckets, in Cellar. There's no Pulumi here: the calls are those of its
// CLI (clever-tools), with an API token.
//
// The keys belong to a Cellar add-on, and open all of its buckets. Each bucket of CWCloud
// therefore has an add-on of its own, named after it. An add-on is only deleted once it has no
// bucket left.
type cleverCloud struct {
	noInstances
	noDNS
	noRegistries
}

const (
	cleverCloudAPI = "https://api.clever-cloud.com"
	cellarProvider = "cellar-addon"
	cellarPlan     = "S" // the only public one, paid by use
)

// cellarWait is how long a new add-on without keys is waited for, between two tries.
var cellarWait = 2 * time.Second

const cellarTries = 5

var errNoCellar = errs.New(http.StatusNotFound, "bucket_not_found", "the Cellar add-on of this bucket doesn't exist")

// clever is the API of Clever Cloud, for the owner of the add-ons.
type clever struct{ address, token, owner string }

func newClever(ctx context.Context) (clever, error) {
	token, err := projectFromEnv("CLEVERCLOUD_API_TOKEN")
	if err != nil {
		return clever{}, err
	}
	c := clever{strings.TrimRight(py.EnvOr("CLEVERCLOUD_API_URL", cleverCloudAPI), "/"), token, py.EnvOr("CLEVERCLOUD_ORGANISATION_ID", "")}
	if c.owner == "" { // the personal space of the user of the token
		self, err := c.call(ctx, http.MethodGet, "/v2/self", nil)
		if err != nil {
			return clever{}, err
		}
		if c.owner = py.AsStr(py.AsDict(self)["id"]); c.owner == "" {
			return clever{}, errors.New("clevercloud didn't return the id of the user of the token")
		}
	}
	return c, nil
}

func (c clever) call(ctx context.Context, method, path string, body any) (any, error) {
	return restValue(ctx, httpClient(), "clevercloud", method, c.address+path, map[string]string{"Authorization": "Bearer " + c.token}, body)
}

func (c clever) addons() string { return "/v2/organisations/" + url.PathEscape(c.owner) + "/addons" }

// cellar is an add-on: it has an id on the platform, and another one in the API of Cellar.
type cellar struct{ id, path string }

func (c clever) cellar(addon py.Dict) (cellar, error) {
	id, realID := py.AsStr(addon["id"]), py.AsStr(addon["realId"])
	if id == "" || realID == "" {
		return cellar{}, errors.New("clevercloud didn't return the ids of the Cellar add-on")
	}
	return cellar{id, "/v4/cellar/organisations/" + url.PathEscape(c.owner) + "/cellar/" + url.PathEscape(realID)}, nil
}

// find is the Cellar add-on which has exactly this name, nil when there's none. With several
// ones, nothing tells which is the one of CWCloud.
func (c clever) find(ctx context.Context, name string) (*cellar, error) {
	res, err := c.call(ctx, http.MethodGet, c.addons(), nil)
	if err != nil {
		return nil, err
	}
	list, ok := res.([]any)
	if !ok {
		return nil, errors.New("clevercloud didn't return the list of the add-ons")
	}
	var found *cellar
	for _, i := range list {
		d := py.AsDict(i)
		if d["name"] != name || at(d, "provider", "id") != cellarProvider {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("clevercloud has several Cellar add-ons named %s", name)
		}
		a, err := c.cellar(d)
		if err != nil {
			return nil, err
		}
		found = &a
	}
	return found, nil
}

// plan is the id of the plan of Cellar, if it's available in the region.
func (c clever) plan(ctx context.Context, region string) (string, error) {
	res, err := c.call(ctx, http.MethodGet, "/v2/products/addonproviders", nil)
	if err != nil {
		return "", err
	}
	for _, i := range py.AsList(res) {
		if d := py.AsDict(i); d["id"] == cellarProvider {
			for _, p := range py.AsList(d["plans"]) {
				if p := py.AsDict(p); p["slug"] == cellarPlan && slices.Contains(py.AsList(p["zones"]), any(region)) {
					return py.AsStr(p["id"]), nil
				}
			}
		}
	}
	return "", fmt.Errorf("clevercloud has no Cellar in the region %s", region)
}

// create makes the add-on, without any bucket.
func (c clever) create(ctx context.Context, name, region string) (cellar, error) {
	if former, err := c.find(ctx, name); err != nil {
		return cellar{}, err
	} else if former != nil {
		return cellar{}, fmt.Errorf("clevercloud already has a Cellar add-on named %s", name)
	}
	plan, err := c.plan(ctx, region)
	if err != nil {
		return cellar{}, err
	}
	addon, err := c.call(ctx, http.MethodPost, c.addons(), py.Dict{
		"name": name, "providerId": cellarProvider, "plan": plan, "region": region, "options": py.Dict{},
	})
	if err != nil {
		return cellar{}, err
	}
	return c.cellar(py.AsDict(addon))
}

// cellarKeys opens all the buckets of an add-on.
type cellarKeys struct{ host, id, secret string }

func (c clever) keys(ctx context.Context, method, path string) (cellarKeys, error) {
	res, err := c.call(ctx, method, path, nil)
	if err != nil {
		return cellarKeys{}, err
	}
	d := py.AsDict(res)
	k := cellarKeys{py.AsStr(d["host"]), py.AsStr(d["keyId"]), py.AsStr(d["keySecret"])}
	if k.host == "" || k.id == "" || k.secret == "" {
		return cellarKeys{}, errors.New("clevercloud didn't return the keys of the Cellar add-on")
	}
	return k, nil
}

// firstKeys waits for the keys of a new add-on: Clever Cloud may still be making it.
func (c clever) firstKeys(ctx context.Context, a cellar) (k cellarKeys, err error) {
	for i := range cellarTries {
		if i > 0 {
			time.Sleep(cellarWait)
		}
		if k, err = c.keys(ctx, http.MethodGet, a.path+"/credentials"); !isNotFound(err) {
			break
		}
	}
	return k, err
}

// buckets is the names of the buckets of an add-on. An unexpected answer is an error, never an
// empty list, as an empty add-on may be deleted.
func (c clever) buckets(ctx context.Context, a cellar) ([]string, error) {
	res, err := c.call(ctx, http.MethodGet, a.path+"/buckets", nil)
	if err != nil {
		return nil, err
	}
	d := py.AsDict(res)
	list, ok := d["buckets"].([]any)
	if total, isInt := py.Int(d["total"]); !ok || !isInt || int(total) != len(list) {
		return nil, errors.New("clevercloud didn't return the list of the buckets")
	}
	names := make([]string, len(list))
	for i, b := range list {
		names[i] = py.AsStr(py.AsDict(b)["name"])
	}
	return names, nil
}

// remove deletes the bucket, then its add-on if it has no other one. A bucket which still has
// objects is refused by Clever Cloud (409), and everything stays.
func (c clever) remove(ctx context.Context, a cellar, bucket string) error {
	names, err := c.buckets(ctx, a)
	if err != nil {
		return err
	}
	if slices.Contains(names, bucket) {
		if _, err := c.call(ctx, http.MethodDelete, a.path+"/buckets/"+url.PathEscape(bucket), nil); err != nil && !isNotFound(err) {
			return err
		}
		if names, err = c.buckets(ctx, a); err != nil {
			return err
		}
	}
	if len(names) > 0 {
		logger.Warnf(ctx, "[CleverCloudDriver] the add-on %s is kept, as it has other buckets: %s", a.id, strings.Join(names, ", "))
		return nil
	}
	if _, err := c.call(ctx, http.MethodDelete, c.addons()+"/"+url.PathEscape(a.id), nil); err != nil && !isNotFound(err) {
		return err
	}
	return nil
}

// cellarBucket is the name of the bucket in Cellar, which refuses the capitals.
func cellarBucket(name string) string { return strings.ToLower(name) }

func (k cellarKeys) of(name string) py.Dict {
	return py.Dict{"endpoint": "https://" + cellarBucket(name) + "." + k.host, "access_key": k.id, "secret_key": k.secret, "status": "active"}
}

// setACL goes through S3: the API of Clever Cloud doesn't manage the access to the buckets.
func (k cellarKeys) setACL(ctx context.Context, bucket, acl string) error {
	_, err := s3.New(s3.Options{
		BaseEndpoint: aws.String("https://" + k.host), UsePathStyle: true, HTTPClient: httpClient(),
		Region:      "us-east-1", // ignored by Cellar
		Credentials: credentials.NewStaticCredentialsProvider(k.id, k.secret, ""),
		// Cellar refuses the other ones
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired, ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}).PutBucketAcl(ctx, &s3.PutBucketAclInput{Bucket: &bucket, ACL: s3types.BucketCannedACL(acl)})
	return err
}

func (cleverCloud) CreateBucket(ctx context.Context, _, name, region, bucketType string) (py.Dict, error) {
	c, err := newClever(ctx)
	if err != nil {
		return nil, err
	}
	a, err := c.create(ctx, name, region)
	if err != nil {
		return nil, err
	}
	k, err := c.fill(ctx, a, cellarBucket(name), bucketType)
	if err != nil {
		if e := c.remove(ctx, a, cellarBucket(name)); e != nil {
			logger.Errorf(ctx, "[CleverCloudDriver] the add-on %s of a failed creation can't be deleted: %v", a.id, e)
		}
		return nil, err
	}
	return k.of(name), nil
}

// fill creates the bucket in its new add-on.
func (c clever) fill(ctx context.Context, a cellar, bucket, bucketType string) (cellarKeys, error) {
	k, err := c.firstKeys(ctx, a)
	if err != nil {
		return k, err
	}
	if _, err := c.call(ctx, http.MethodPost, a.path+"/buckets", py.Dict{"name": bucket, "versioning": false}); err != nil {
		return k, err
	}
	if bucketType != "private" {
		err = k.setACL(ctx, bucket, "public-read")
	}
	return k, err
}

// existingCellar is the add-on of a bucket of CWCloud.
func existingCellar(ctx context.Context, name string) (clever, *cellar, error) {
	c, err := newClever(ctx)
	if err != nil {
		return c, nil, err
	}
	a, err := c.find(ctx, name)
	return c, a, err
}

// RefreshBucket reads the keys again: they may have been renewed in the console of Clever Cloud.
func (cleverCloud) RefreshBucket(ctx context.Context, _, name string) (py.Dict, error) {
	c, a, err := existingCellar(ctx, name)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errNoCellar
	}
	k, err := c.keys(ctx, http.MethodGet, a.path+"/credentials")
	if err != nil {
		return nil, err
	}
	return k.of(name), nil
}

// UpdateBucketCredentials only changes the secret: Clever Cloud keeps the id of the key. The
// former secret stops working at once.
func (cleverCloud) UpdateBucketCredentials(ctx context.Context, b *models.Bucket) (py.Dict, error) {
	c, a, err := existingCellar(ctx, bucketName(b))
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errNoCellar
	}
	k, err := c.keys(ctx, http.MethodPost, a.path+"/credentials/renew")
	if err != nil {
		return nil, err
	}
	return keys(k.id, k.secret)
}

func (cleverCloud) DeleteBucket(ctx context.Context, b *models.Bucket, _ string) error {
	name := bucketName(b)
	c, a, err := existingCellar(ctx, name)
	if err != nil {
		return err
	}
	if a == nil {
		logger.Warnf(ctx, "[CleverCloudDriver] there's no Cellar add-on named %s to delete", name)
		return nil
	}
	return c.remove(ctx, *a, cellarBucket(name))
}

func (cleverCloud) RefreshRegistry(context.Context, string, string) (py.Dict, error) {
	return py.Dict{}, nil
}

func (cleverCloud) DeleteRegistry(context.Context, *models.Registry, string) error { return nil }
