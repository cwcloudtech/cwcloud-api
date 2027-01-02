package drivers

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/minio/minio-go/v7"
	"golang.org/x/oauth2"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// The images of a registry are read with its own keys through the API of its provider: the
// one of docker doesn't always list the images, and only gives the digests one by one.
// Those of IONOS and of Alibaba Cloud can't list anything: the API reads the registry for
// them, with its own credentials.

// Image is a name in a registry, which has several versions.
type Image struct {
	Name      string     `json:"name"`
	Reference string     `json:"reference"` // what docker calls it, without any tag
	UpdatedAt *time.Time `json:"updated_at"`
}

// Images is a page. Next is the cursor of the following one, nil for the last.
type Images struct {
	Items []Image `json:"items"`
	Next  *string `json:"next"`
}

// ImageVersion is what was pushed once. It has no tag once they were moved to another one.
type ImageVersion struct {
	Digest    string     `json:"digest"`
	Tags      []string   `json:"tags"`
	Reference string     `json:"reference"` // what docker pull needs to have this very version
	Size      *int64     `json:"size"`      // nil when the provider doesn't tell it
	UpdatedAt *time.Time `json:"updated_at"`
}

// ImageVersions is a page of the versions of an image.
type ImageVersions struct {
	Image string         `json:"image"`
	Items []ImageVersion `json:"items"`
	Next  *string        `json:"next"`
}

// registryExplorer is a driver whose registries can be read. The references are filled by
// the caller.
type registryExplorer interface {
	images(ctx context.Context, r *models.Registry, cursor string) ([]Image, string, error)
	versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error)
}

var (
	errNoImages    = errs.New(http.StatusMethodNotAllowed, "registry_not_explorable", "the registries of this provider can't be explored")
	errNoSuchImage = errs.New(http.StatusNotFound, "image_not_found", "this image doesn't exist")
	errImageName   = errs.New(http.StatusBadRequest, "invalid_image_name", "invalid name of image")

	imageName = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+|/)[a-z0-9]+)*$`)
)

func explorerOf(d ProviderDriver, r *models.Registry) (registryExplorer, error) {
	if py.IsEmpty(r.Endpoint) {
		return nil, errRegistryNotReady
	}
	if py.IsEmpty(r.AccessKey) || py.IsEmpty(r.SecretKey) {
		return nil, errNoKeys
	}
	e, ok := d.(registryExplorer)
	if !ok {
		return nil, errNoImages
	}
	return e, nil
}

// refusal tells what the provider refuses. missing is the answer of a 404.
func refusal(err, missing error) error {
	status := 0
	var e *restError
	var coded interface{ HTTPStatusCode() int } // the errors of AWS
	switch {
	case errors.As(err, &e):
		status = e.status
	case errors.As(err, &coded):
		status = coded.HTTPStatusCode()
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errRefusedKeys
	case http.StatusNotFound:
		return missing
	}
	return err
}

func pointer(cursor string) *string {
	if cursor == "" {
		return nil
	}
	return &cursor
}

// ListImages is a page of the images of a registry.
func ListImages(ctx context.Context, d ProviderDriver, r *models.Registry, cursor string) (Images, error) {
	e, err := explorerOf(d, r)
	if err != nil {
		return Images{}, err
	}
	l, next, err := e.images(ctx, r, cursor)
	if err != nil {
		return Images{}, refusal(err, errRegistryNotReady)
	}
	out := Images{Items: make([]Image, 0, len(l)), Next: pointer(next)}
	for _, i := range l {
		i.Reference = imageReference(r, i.Name)
		out.Items = append(out.Items, i)
	}
	return out, nil
}

// ListImageVersions is a page of the versions of an image.
func ListImageVersions(ctx context.Context, d ProviderDriver, r *models.Registry, image, cursor string) (ImageVersions, error) {
	e, err := explorerOf(d, r)
	if err != nil {
		return ImageVersions{}, err
	}
	if !imageName.MatchString(image) { // it's a part of the addresses
		return ImageVersions{}, errImageName
	}
	l, next, err := e.versions(ctx, r, image, cursor)
	if err != nil {
		return ImageVersions{}, refusal(err, errNoSuchImage)
	}
	out := ImageVersions{Image: image, Items: make([]ImageVersion, 0, len(l)), Next: pointer(next)}
	for _, v := range l {
		if v.Tags == nil {
			v.Tags = []string{}
		}
		v.Reference = imageReference(r, image) + "@" + v.Digest
		out.Items = append(out.Items, v)
	}
	return out, nil
}

// registryPath is what follows the host in the endpoint of a registry.
func registryPath(r *models.Registry) string {
	_, path, _ := strings.Cut(strings.TrimSuffix(withoutScheme(*r.Endpoint), "/"), "/")
	return path
}

// imageReference: the endpoint of AWS is already an image.
func imageReference(r *models.Registry, image string) string {
	endpoint := strings.TrimSuffix(withoutScheme(*r.Endpoint), "/")
	if registryPath(r) == image {
		return endpoint
	}
	return endpoint + "/" + image
}

func basicAuth(r *models.Registry) map[string]string {
	return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(*r.AccessKey+":"+*r.SecretKey))}
}

// pageOf is the page of a cursor for the APIs which number them, from 1.
func pageOf(cursor string) (int, error) {
	if cursor == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(cursor)
	if err != nil || n < 1 {
		return 0, errCursor
	}
	return n, nil
}

// after is the cursor of the page which follows a full one.
func after(page, count int) string {
	if count < explorePage {
		return ""
	}
	return strconv.Itoa(page + 1)
}

func objectsOf(v any) []py.Dict {
	l := py.AsList(v)
	out := make([]py.Dict, 0, len(l))
	for _, i := range l {
		out = append(out, py.AsDict(i))
	}
	return out
}

func timeOf(v any) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, py.AsStr(v))
	if err != nil || t.IsZero() {
		return nil
	}
	return &t
}

// sizeOf reads a number, which some APIs write in a string.
func sizeOf(v any) *int64 {
	n, err := strconv.ParseInt(py.Str(v), 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// byDigest gathers the tags of a page which are the same version, in their order.
func byDigest(tags []ImageVersion) []ImageVersion {
	var out []ImageVersion
	seen := map[string]int{}
	for _, t := range tags {
		if i, ok := seen[t.Digest]; ok {
			out[i].Tags = append(out[i].Tags, t.Tags...)
			continue
		}
		seen[t.Digest] = len(out)
		out = append(out, t)
	}
	return out
}

// Scaleway: the key of a registry opens its API, where the registry is a namespace.

func scalewayImages(ctx context.Context, r *models.Registry, path string, query url.Values) (py.Dict, error) {
	address := scalewayAPI + "/registry/v1/regions/" + url.PathEscape(py.Val(r.Region)) + path + "?" + query.Encode()
	return rest(ctx, "scaleway", http.MethodGet, address, map[string]string{"X-Auth-Token": *r.SecretKey}, nil)
}

// scalewayFind is a page of the images of the namespace of a registry. image may be empty.
func scalewayFind(ctx context.Context, r *models.Registry, image, cursor string) ([]py.Dict, string, error) {
	page, err := pageOf(cursor)
	if err != nil {
		return nil, "", err
	}
	res, err := scalewayImages(ctx, r, "/namespaces", url.Values{"name": {registryPath(r)}})
	if err != nil {
		return nil, "", err
	}
	namespace := py.AsStr(firstItem(res["namespaces"])["id"])
	if namespace == "" {
		return nil, "", errRegistryNotReady
	}
	query := url.Values{"namespace_id": {namespace}, "order_by": {"name_asc"}, "page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(explorePage)}}
	if image != "" {
		query.Set("name", image)
	}
	res, err = scalewayImages(ctx, r, "/images", query)
	l := objectsOf(res["images"])
	return l, after(page, len(l)), err
}

func (scaleway) images(ctx context.Context, r *models.Registry, cursor string) ([]Image, string, error) {
	l, next, err := scalewayFind(ctx, r, "", cursor)
	out := make([]Image, 0, len(l))
	for _, i := range l {
		out = append(out, Image{Name: py.AsStr(i["name"]), UpdatedAt: timeOf(i["updated_at"])})
	}
	return out, next, err
}

func (scaleway) versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error) {
	page, err := pageOf(cursor)
	if err != nil {
		return nil, "", err
	}
	found, _, err := scalewayFind(ctx, r, image, "")
	if err != nil {
		return nil, "", err
	}
	id := ""
	for _, i := range found {
		if i["name"] == image {
			id = py.AsStr(i["id"])
		}
	}
	if id == "" {
		return nil, "", errNoSuchImage
	}
	res, err := scalewayImages(ctx, r, "/images/"+url.PathEscape(id)+"/tags", url.Values{"order_by": {"created_at_desc"}, "page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(explorePage)}})
	l := objectsOf(res["tags"])
	tags := make([]ImageVersion, 0, len(l))
	for _, t := range l {
		tags = append(tags, ImageVersion{Digest: py.AsStr(t["digest"]), Tags: []string{py.AsStr(t["name"])}, UpdatedAt: timeOf(t["updated_at"])})
	}
	return byDigest(tags), after(page, len(l)), err
}

// AWS: the endpoint is the only image that the key opens.

func (amazon) images(_ context.Context, r *models.Registry, _ string) ([]Image, string, error) {
	return []Image{{Name: registryPath(r)}}, "", nil
}

func (amazon) versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error) {
	if image != registryPath(r) {
		return nil, "", errNoSuchImage
	}
	c, err := awsConfig(ctx, py.Val(r.Region))
	if err != nil {
		return nil, "", err
	}
	c.Credentials, c.HTTPClient = credentials.NewStaticCredentialsProvider(*r.AccessKey, *r.SecretKey, ""), httpClient()
	res, err := ecr.NewFromConfig(c).DescribeImages(ctx, &ecr.DescribeImagesInput{RepositoryName: &image, MaxResults: aws.Int32(explorePage), NextToken: pointer(cursor)})
	if err != nil {
		return nil, "", err
	}
	out := make([]ImageVersion, 0, len(res.ImageDetails))
	for _, i := range res.ImageDetails {
		out = append(out, ImageVersion{Digest: aws.ToString(i.ImageDigest), Tags: i.ImageTags, Size: i.ImageSizeInBytes, UpdatedAt: i.ImagePushedAt})
	}
	return out, aws.ToString(res.NextToken), nil
}

// Google Cloud: the password of docker is the key of a service account, in base64.

func gcpPackages(ctx context.Context, r *models.Registry, path string, query url.Values) (py.Dict, error) {
	key, err := base64.StdEncoding.DecodeString(*r.SecretKey)
	if err != nil {
		return nil, errRenewRegistry
	}
	region, ok := strings.CutSuffix(registryHost(*r.Endpoint), "-docker.pkg.dev")
	project, repository, both := strings.Cut(registryPath(r), "/")
	if !ok || !both {
		return nil, errors.New("unexpected endpoint of a registry of GCP")
	}
	ctx, source, err := gcpToken(ctx, key)
	if err != nil {
		return nil, errRenewRegistry
	}
	c := oauth2.NewClient(ctx, source)
	c.Timeout = httpClient().Timeout
	g := &gcpClient{project, c}
	return g.call(ctx, http.MethodGet, g.repository(repository, region)+"/packages"+path, query, nil)
}

func gcpPage(cursor string) url.Values {
	q := url.Values{"pageSize": {strconv.Itoa(explorePage)}}
	if cursor != "" {
		q.Set("pageToken", cursor)
	}
	return q
}

// lastPart is the end of the name of a resource, whose slashes are escaped.
func lastPart(name any) string {
	s := py.AsStr(name)
	s = s[strings.LastIndexByte(s, '/')+1:]
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func (gcp) images(ctx context.Context, r *models.Registry, cursor string) ([]Image, string, error) {
	res, err := gcpPackages(ctx, r, "", gcpPage(cursor))
	var out []Image
	for _, p := range objectsOf(res["packages"]) {
		out = append(out, Image{Name: lastPart(p["name"]), UpdatedAt: timeOf(p["updateTime"])})
	}
	return out, py.AsStr(res["nextPageToken"]), err
}

func (gcp) versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error) {
	q := gcpPage(cursor)
	q.Set("view", "FULL") // with the tags
	res, err := gcpPackages(ctx, r, "/"+url.PathEscape(image)+"/versions", q)
	var out []ImageVersion
	for _, v := range objectsOf(res["versions"]) {
		i := ImageVersion{Digest: lastPart(v["name"]), Size: sizeOf(at(v, "metadata", "imageSizeBytes")), UpdatedAt: timeOf(v["updateTime"])}
		for _, t := range objectsOf(v["relatedTags"]) {
			i.Tags = append(i.Tags, lastPart(t["name"]))
		}
		out = append(out, i)
	}
	return out, py.AsStr(res["nextPageToken"]), err
}

// OVHcloud: a registry is a Harbor. Without any project in the endpoint, it's the first
// part of the names.

func harborList(ctx context.Context, r *models.Registry, path, cursor string, query url.Values) ([]py.Dict, string, error) {
	page, err := pageOf(cursor)
	if err != nil {
		return nil, "", err
	}
	query.Set("page", strconv.Itoa(page))
	query.Set("page_size", strconv.Itoa(explorePage))
	res, err := restValue(ctx, httpClient(), "harbor", http.MethodGet, "https://"+registryHost(*r.Endpoint)+"/api/v2.0"+path+"?"+query.Encode(), basicAuth(r), nil)
	l := objectsOf(res)
	return l, after(page, len(l)), err
}

func (ovhcloud) images(ctx context.Context, r *models.Registry, cursor string) ([]Image, string, error) {
	project := registryPath(r)
	path, prefix := "/repositories", ""
	if project != "" {
		path, prefix = "/projects/"+url.PathEscape(project)+"/repositories", project+"/"
	}
	l, next, err := harborList(ctx, r, path, cursor, url.Values{})
	out := make([]Image, 0, len(l))
	for _, i := range l {
		out = append(out, Image{Name: strings.TrimPrefix(py.AsStr(i["name"]), prefix), UpdatedAt: timeOf(i["update_time"])})
	}
	return out, next, err
}

func (ovhcloud) versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error) {
	project := registryPath(r)
	if project == "" {
		project, image, _ = strings.Cut(image, "/")
	}
	// Harbor wants the slashes of a name to be escaped twice
	path := "/projects/" + url.PathEscape(project) + "/repositories/" + url.PathEscape(url.PathEscape(image)) + "/artifacts"
	l, next, err := harborList(ctx, r, path, cursor, url.Values{"with_tag": {"true"}, "sort": {"-push_time"}})
	out := make([]ImageVersion, 0, len(l))
	for _, a := range l {
		v := ImageVersion{Digest: py.AsStr(a["digest"]), Size: sizeOf(a["size"]), UpdatedAt: timeOf(a["push_time"])}
		for _, t := range objectsOf(a["tags"]) {
			v.Tags = append(v.Tags, py.AsStr(t["name"]))
		}
		out = append(out, v)
	}
	return out, next, err
}

// Azure: the cursor is the last name of the page before.

func azureImages(ctx context.Context, r *models.Registry, path, cursor string, query url.Values) (py.Dict, error) {
	query.Set("api-version", "2021-07-01")
	query.Set("n", strconv.Itoa(explorePage))
	if cursor != "" {
		query.Set("last", cursor)
	}
	return rest(ctx, "azure", http.MethodGet, "https://"+registryHost(*r.Endpoint)+"/acr/v1/"+path+"?"+query.Encode(), basicAuth(r), nil)
}

func (azure) images(ctx context.Context, r *models.Registry, cursor string) ([]Image, string, error) {
	res, err := azureImages(ctx, r, "_catalog", cursor, url.Values{})
	var out []Image
	for _, name := range py.AsList(res["repositories"]) {
		out = append(out, Image{Name: py.AsStr(name)})
	}
	next := ""
	if len(out) >= explorePage {
		next = out[len(out)-1].Name
	}
	return out, next, err
}

func (azure) versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error) {
	res, err := azureImages(ctx, r, image+"/_manifests", cursor, url.Values{})
	var out []ImageVersion
	for _, m := range objectsOf(res["manifests"]) {
		v := ImageVersion{Digest: py.AsStr(m["digest"]), Size: sizeOf(m["imageSize"]), UpdatedAt: timeOf(m["lastUpdateTime"])}
		for _, t := range py.AsList(m["tags"]) {
			v.Tags = append(v.Tags, py.AsStr(t))
		}
		out = append(out, v)
	}
	next := ""
	if len(out) >= explorePage {
		next = out[len(out)-1].Digest
	}
	return out, next, err
}

// IONOS

func ionosImages(ctx context.Context, r *models.Registry, path, cursor string) ([]py.Dict, string, error) {
	page, err := pageOf(cursor)
	if err != nil {
		return nil, "", err
	}
	name := registryName(r)
	registry, err := ionosNamed(ctx, ionosRegistries+"/registries?limit=100&filter.name="+url.QueryEscape(name), "name", name)
	if err != nil {
		return nil, "", err
	}
	if registry == nil {
		return nil, "", errRegistryNotReady
	}
	res, err := ionosREST(ctx, http.MethodGet, ionosRegistries+"/registries/"+url.PathEscape(py.AsStr(registry["id"]))+"/repositories"+path+
		"?limit="+strconv.Itoa(explorePage)+"&offset="+strconv.Itoa((page-1)*explorePage), nil)
	l := objectsOf(res["items"])
	return l, after(page, len(l)), err
}

func (ionos) images(ctx context.Context, r *models.Registry, cursor string) ([]Image, string, error) {
	l, next, err := ionosImages(ctx, r, "", cursor)
	out := make([]Image, 0, len(l))
	for _, i := range l {
		out = append(out, Image{Name: py.AsStr(at(i, "properties", "name")), UpdatedAt: timeOf(at(i, "metadata", "lastPushedAt"))})
	}
	return out, next, err
}

func (ionos) versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error) {
	l, next, err := ionosImages(ctx, r, "/"+url.PathEscape(image)+"/artifacts", cursor)
	out := make([]ImageVersion, 0, len(l))
	for _, a := range l {
		v := ImageVersion{Digest: py.AsStr(at(a, "properties", "digest")), UpdatedAt: timeOf(at(a, "metadata", "lastPushedAt"))}
		for _, t := range py.AsList(at(a, "properties", "tags")) {
			v.Tags = append(v.Tags, py.AsStr(t))
		}
		out = append(out, v)
	}
	return out, next, err
}

// Alibaba Cloud: a registry is a namespace of the instance of its region.

func alibabaImages(ctx context.Context, r *models.Registry, action, cursor string, query url.Values) (py.Dict, string, error) {
	region := py.Val(r.Region)
	instance, err := alibabaInstance(region)
	if err != nil {
		return nil, "", err
	}
	query.Set("InstanceId", instance)
	query.Set("MaxResults", strconv.Itoa(explorePage))
	if cursor != "" {
		query.Set("NextToken", cursor)
	}
	res, err := alibabaCall(ctx, "cr."+region+".aliyuncs.com", "2018-12-01", action, query)
	return res, py.AsStr(res["NextToken"]), err
}

func milliseconds(v any) *time.Time {
	n := sizeOf(v)
	if n == nil {
		return nil
	}
	t := time.UnixMilli(*n).UTC()
	return &t
}

func (alibaba) images(ctx context.Context, r *models.Registry, cursor string) ([]Image, string, error) {
	res, next, err := alibabaImages(ctx, r, "ListRepository", cursor, url.Values{"RepoNamespaceName": {registryPath(r)}, "RepoStatus": {"NORMAL"}})
	var out []Image
	for _, i := range objectsOf(res["Repositories"]) {
		if i["RepoNamespaceName"] == registryPath(r) { // the instance has the registries of other users
			out = append(out, Image{Name: py.AsStr(i["RepoName"]), UpdatedAt: milliseconds(i["ModifiedTime"])})
		}
	}
	return out, next, err
}

func (alibaba) versions(ctx context.Context, r *models.Registry, image, cursor string) ([]ImageVersion, string, error) {
	res, _, err := alibabaImages(ctx, r, "GetRepository", "", url.Values{"RepoNamespaceName": {registryPath(r)}, "RepoName": {image}})
	if err != nil {
		return nil, "", err
	}
	if py.IsEmpty(res["RepoId"]) || res["RepoNamespaceName"] != registryPath(r) {
		return nil, "", errNoSuchImage
	}
	res, next, err := alibabaImages(ctx, r, "ListRepoTag", cursor, url.Values{"RepoId": {py.AsStr(res["RepoId"])}})
	var tags []ImageVersion
	for _, t := range objectsOf(res["Images"]) {
		digest := py.AsStr(t["Digest"])
		if digest != "" && !strings.Contains(digest, ":") {
			digest = "sha256:" + digest
		}
		tags = append(tags, ImageVersion{Digest: digest, Tags: []string{py.AsStr(t["Tag"])}, Size: sizeOf(t["ImageSize"]), UpdatedAt: milliseconds(t["ImageUpdate"])})
	}
	return byDigest(tags), next, err
}

// bucketStore: S3 has its own host at Alibaba Cloud, and the region is the one of the bucket.
func (alibaba) bucketStore(b *models.Bucket) (store, error) {
	name, host, _ := strings.Cut(registryHost(*b.Endpoint), ".")
	return newS3(b, "s3."+host, name, py.Val(b.Region), true, minio.BucketLookupDNS)
}
