package drivers

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

func testBucket(endpoint, region string) *models.Bucket {
	key := base64.StdEncoding.EncodeToString([]byte("SECRET"))
	return &models.Bucket{Name: py.Ptr("data"), Hash: py.Ptr("x1"), AccessKey: py.Ptr("account"), SecretKey: &key, Endpoint: &endpoint, Region: &region}
}

// speak answers every request with the same body, and keeps the requests.
func speak(t *testing.T, status int, body string) *[]*http.Request {
	cloudEnv(t)
	var seen []*http.Request
	transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r)
		return &http.Response{StatusCode: status, Header: http.Header{}, ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	return &seen
}

const s3Page = `<?xml version="1.0"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><EncodingType>url</EncodingType><NextContinuationToken>more</NextContinuationToken>
<Contents><Key>my+docs/</Key><LastModified>2027-01-02T03:04:05.000Z</LastModified><Size>0</Size></Contents>
<Contents><Key>my+docs/%C3%A9t%C3%A9.txt</Key><LastModified>2027-01-02T03:04:05.000Z</LastModified><Size>12</Size></Contents>
<CommonPrefixes><Prefix>my+docs/2027/</Prefix></CommonPrefixes></ListBucketResult>`

// The buckets of all the providers are read on the host of their endpoint, in the region of its signature.
func TestBucketAddresses(t *testing.T) {
	for _, c := range []struct {
		d                              ProviderDriver
		endpoint, region, want, signed string
	}{
		{scaleway{}, "https://data-x1.s3.fr-par.scw.cloud", "fr-par", "data-x1.s3.fr-par.scw.cloud/", "fr-par"},
		{amazon{}, "data-x1-abcdef0.s3.eu-west-3.amazonaws.com/", "eu-west-3", "data-x1-abcdef0.s3.eu-west-3.amazonaws.com/", "eu-west-3"},
		{ovhcloud{}, "https://data-x1.s3.gra.io.cloud.ovh.net/", "GRA11", "data-x1.s3.gra.io.cloud.ovh.net/", "gra"},
		{exoscale{}, "https://data-x1.sos-ch-gva-2.exo.io", "ch-gva-2", "data-x1.sos-ch-gva-2.exo.io/", "ch-gva-2"},
		{ionos{}, "https://data-x1.s3.eu-central-3.ionoscloud.com", "eu-central-3", "data-x1.s3.eu-central-3.ionoscloud.com/", "eu-central-3"},
		{cleverCloud{}, "https://data-x1.cellar-c2.services.clever-cloud.com", "par", "data-x1.cellar-c2.services.clever-cloud.com/", "par"},
		{alibaba{}, "data-x1.oss-eu-central-1.aliyuncs.com", "eu-central-1", "data-x1.s3.oss-eu-central-1.aliyuncs.com/", "eu-central-1"},
		{gcp{}, "https://www.googleapis.com/storage/v1/b/data-x1", "europe-west1", "storage.googleapis.com/data-x1/", "europe-west1"},
	} {
		seen := speak(t, 200, s3Page)
		got, err := ListObjects(context.Background(), c.d, testBucket(c.endpoint, c.region), "my docs", "here")
		if err != nil {
			t.Fatalf("%T: %v", c.d, err)
		}
		u := (*seen)[0].URL
		q := u.Query()
		if u.Scheme != "https" || u.Host+u.Path != c.want || !strings.Contains(q.Get("X-Amz-Credential"), "/"+c.signed+"/s3/") {
			t.Errorf("%T: %s%s signed for %s", c.d, u.Host, u.Path, q.Get("X-Amz-Credential"))
		}
		if q.Get("prefix") != "my docs/" || q.Get("continuation-token") != "here" || q.Get("delimiter") != "/" {
			t.Errorf("%T: %v", c.d, q)
		}
		if got.Path != "my docs/" || len(got.Items) != 2 || *got.Next != "more" ||
			got.Items[0].Type != "folder" || got.Items[0].Name != "2027" || got.Items[0].Path != "my docs/2027/" ||
			got.Items[1].Type != "file" || got.Items[1].Name != "été.txt" || got.Items[1].Path != "my docs/été.txt" || *got.Items[1].Size != 12 {
			t.Errorf("%T: %+v", c.d, got)
		}
	}
}

func TestAzureObjects(t *testing.T) {
	seen := speak(t, 200, `<?xml version="1.0"?><EnumerationResults><Blobs><BlobPrefix><Name>docs/2027/</Name></BlobPrefix><Blob><Name>docs/a.txt</Name><Properties><Last-Modified>Sat, 02 Jan 2027 03:04:05 GMT</Last-Modified><Content-Length>12</Content-Length></Properties></Blob></Blobs><NextMarker/></EnumerationResults>`)
	b := testBucket("https://account.blob.core.windows.net/data-x1", "westeurope")
	got, err := ListObjects(context.Background(), azure{}, b, "docs/", "")
	if err != nil || got.Next != nil || len(got.Items) != 2 || got.Items[0].Path != "docs/2027/" || got.Items[1].Name != "a.txt" || *got.Items[1].Size != 12 || got.Items[1].UpdatedAt.Year() != 2027 {
		t.Fatalf("%+v, %v", got, err)
	}
	if u := (*seen)[0].URL; u.Host+u.Path != "account.blob.core.windows.net/data-x1" || u.Query().Get("sr") != "c" || u.Query().Get("sp") != "rl" {
		t.Errorf("%s", u)
	}
	l, err := DownloadObject(context.Background(), azure{}, b, "docs/a b.txt")
	u, _ := url.Parse(l.URL)
	if err != nil || u.Path != "/data-x1/docs/a b.txt" || u.Query().Get("sp") != "r" || u.Query().Get("sr") != "b" || u.Query().Get("rscd") != `attachment; filename="a b.txt"` {
		t.Errorf("%+v, %v", l, err)
	}
}

func TestDownload(t *testing.T) {
	b := testBucket("https://data-x1.s3.fr-par.scw.cloud", "fr-par")
	seen := speak(t, 200, "hello")
	l, err := DownloadObject(context.Background(), scaleway{}, b, "my docs/été.txt")
	u, _ := url.Parse(l.URL)
	if err != nil || (*seen)[0].Method != http.MethodHead || l.Name != "été.txt" || l.Size != 5 || u.Path != "/my docs/été.txt" || u.Query().Get("X-Amz-Expires") != "900" ||
		u.Query().Get("response-content-disposition") != "attachment; filename*=utf-8''%C3%A9t%C3%A9.txt" {
		t.Errorf("%+v, %v", l, err)
	}
	for status, want := range map[int]error{403: errRefusedKeys, 404: errNoSuchObject} {
		speak(t, status, "")
		if _, err := DownloadObject(context.Background(), scaleway{}, b, "a"); !errors.Is(err, want) {
			t.Errorf("%d: %v", status, err)
		}
	}
	// the address, which opens the file, isn't in the logs
	transport = roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("unreachable") })
	if _, err := DownloadObject(context.Background(), scaleway{}, b, "a"); err == nil || strings.Contains(err.Error(), "X-Amz") {
		t.Errorf("%v", err)
	}
}

func TestExploreWithoutKeys(t *testing.T) {
	seen := speak(t, 200, "")
	b, r := testBucket("https://data-x1.s3.fr-par.scw.cloud", "fr-par"), testRegistry("", "", "rg.fr-par.scw.cloud/img-x1", "fr-par")
	b.SecretKey = nil
	_, list := ListObjects(context.Background(), scaleway{}, b, "", "")
	_, download := DownloadObject(context.Background(), scaleway{}, b, "a")
	_, images := ListImages(context.Background(), scaleway{}, r, "")
	_, versions := ListImageVersions(context.Background(), scaleway{}, r, "web", "")
	for _, err := range []error{list, download, images, versions} {
		if err != errNoKeys || errNoKeys.Status != http.StatusMethodNotAllowed { //nolint:errorlint // this very one
			t.Errorf("%v", err)
		}
	}
	if len(*seen) > 0 {
		t.Errorf("%d requests without any key", len(*seen))
	}
}

// Each provider has its own API, which gives the same versions here.
func TestImages(t *testing.T) {
	const day = "2027-01-02T03:04:05Z"
	harbor := "GET h.ovh.net/api/v2.0/projects/img-x1/repositories"
	artifacts := []any{py.Dict{"digest": "sha256:aa", "size": 12, "push_time": day, "tags": []any{py.Dict{"name": "1.0"}, py.Dict{"name": "latest"}}}, py.Dict{"digest": "sha256:bb", "size": 12, "push_time": day}}
	gar := "GET artifactregistry.googleapis.com/v1/projects/prj/locations/europe-west1/repositories/img-x1/packages"
	ionosAPI := "GET api.ionos.com/containerregistries/registries"
	const acr = "POST cr.eu-central-1.aliyuncs.com/ "
	scw := "GET api.scaleway.com/registry/v1/regions/fr-par"
	for _, c := range []struct {
		d                        ProviderDriver
		endpoint, region, secret string
		routes                   map[string]any
		pull                     string
		untagged, sized          bool
	}{
		{scaleway{}, "rg.fr-par.scw.cloud/img-x1", "fr-par", "SK", map[string]any{
			scw + "/namespaces": py.Dict{"namespaces": []any{py.Dict{"id": "n1"}}}, scw + "/images": py.Dict{"images": []any{py.Dict{"id": "i1", "name": "team/web", "updated_at": day}}},
			scw + "/images/i1/tags": py.Dict{"tags": []any{py.Dict{"name": "1.0", "digest": "sha256:aa", "updated_at": day}, py.Dict{"name": "latest", "digest": "sha256:aa", "updated_at": day}}},
		}, "rg.fr-par.scw.cloud/img-x1/team/web@sha256:aa", false, false},
		{ovhcloud{}, "h.ovh.net/img-x1", "GRA11", "SK", map[string]any{
			harbor: []any{py.Dict{"name": "img-x1/team/web", "update_time": day}}, harbor + "/team%2Fweb/artifacts": artifacts,
		}, "h.ovh.net/img-x1/team/web@sha256:aa", true, true},
		{ovhcloud{}, "h.ovh.net", "GRA11", "SK", map[string]any{
			"GET h.ovh.net/api/v2.0/repositories": []any{py.Dict{"name": "team/web", "update_time": day}}, "GET h.ovh.net/api/v2.0/projects/team/repositories/web/artifacts": artifacts,
		}, "h.ovh.net/team/web@sha256:aa", true, true},
		{azure{}, "imgx1.azurecr.io", "westeurope", "SK", map[string]any{
			"GET imgx1.azurecr.io/acr/v1/_catalog": py.Dict{"repositories": []any{"team/web"}},
			"GET imgx1.azurecr.io/acr/v1/team/web/_manifests": py.Dict{"manifests": []any{
				py.Dict{"digest": "sha256:aa", "imageSize": 12, "lastUpdateTime": day, "tags": []any{"1.0", "latest"}}, py.Dict{"digest": "sha256:bb", "imageSize": 12, "lastUpdateTime": day}}},
		}, "imgx1.azurecr.io/team/web@sha256:aa", true, true},
		{gcp{}, "europe-west1-docker.pkg.dev/prj/img-x1", "europe-west1", base64.StdEncoding.EncodeToString([]byte(testServiceAccount(t))), map[string]any{
			"POST oauth2.googleapis.com/token": py.Dict{"access_token": "t", "token_type": "Bearer", "expires_in": 3600},
			gar:                                py.Dict{"packages": []any{py.Dict{"name": "projects/prj/locations/europe-west1/repositories/img-x1/packages/team%2Fweb", "updateTime": day}}},
			gar + "/team/web/versions": py.Dict{"versions": []any{
				py.Dict{"name": "x/versions/sha256:aa", "updateTime": day, "metadata": py.Dict{"imageSizeBytes": "12"}, "relatedTags": []any{py.Dict{"name": "x/tags/1.0"}, py.Dict{"name": "x/tags/latest"}}},
				py.Dict{"name": "x/versions/sha256:bb", "updateTime": day, "metadata": py.Dict{"imageSizeBytes": "12"}}}},
		}, "europe-west1-docker.pkg.dev/prj/img-x1/team/web@sha256:aa", true, true},
		{ionos{}, "img-x1.cr.de-fra.ionos.com", "de/fra", "SK", map[string]any{
			ionosAPI:                      py.Dict{"items": []any{py.Dict{"id": "r0", "properties": py.Dict{"name": "img-x10"}}, py.Dict{"id": "r1", "properties": py.Dict{"name": "img-x1"}}}},
			ionosAPI + "/r1/repositories": py.Dict{"items": []any{py.Dict{"properties": py.Dict{"name": "team/web"}, "metadata": py.Dict{"lastPushedAt": day}}}},
			ionosAPI + "/r1/repositories/team/web/artifacts": py.Dict{"items": []any{
				py.Dict{"properties": py.Dict{"digest": "sha256:aa", "tags": []any{"1.0", "latest"}}, "metadata": py.Dict{"lastPushedAt": day}}, py.Dict{"properties": py.Dict{"digest": "sha256:bb"}, "metadata": py.Dict{"lastPushedAt": day}}}},
		}, "img-x1.cr.de-fra.ionos.com/team/web@sha256:aa", true, false},
		{alibaba{}, "cri-1.cr.aliyuncs.com/img-x1", "eu-central-1", "SK", map[string]any{
			acr + "ListRepository": py.Dict{"Repositories": []any{py.Dict{"RepoNamespaceName": "img-x1", "RepoName": "team/web", "ModifiedTime": 1798859045000}, py.Dict{"RepoNamespaceName": "img-x10", "RepoName": "other"}}},
			acr + "GetRepository":  py.Dict{"RepoNamespaceName": "img-x1", "RepoId": "crr-1"},
			acr + "ListRepoTag":    py.Dict{"Images": []any{py.Dict{"Tag": "1.0", "Digest": "aa", "ImageSize": 12, "ImageUpdate": "1798859045000"}, py.Dict{"Tag": "latest", "Digest": "aa", "ImageSize": 12, "ImageUpdate": "1798859045000"}}},
		}, "cri-1.cr.aliyuncs.com/img-x1/team/web@sha256:aa", false, true},
	} {
		cloudEnv(t)
		calls := answer(t, c.routes)
		r := testRegistry("AK", c.secret, c.endpoint, c.region)
		l, err := ListImages(context.Background(), c.d, r, "")
		if err != nil || len(l.Items) != 1 || l.Items[0].Name != "team/web" || l.Items[0].Reference+"@sha256:aa" != c.pull || l.Next != nil {
			t.Errorf("%T: %+v, %v, %q", c.d, l, err, *calls)
			continue
		}
		v, err := ListImageVersions(context.Background(), c.d, r, "team/web", "")
		want := 1
		if c.untagged {
			want = 2
		}
		if err != nil || len(v.Items) != want || v.Items[0].Digest != "sha256:aa" || !slices.Equal(v.Items[0].Tags, []string{"1.0", "latest"}) || v.Items[0].Reference != c.pull ||
			v.Items[0].UpdatedAt == nil || v.Items[0].UpdatedAt.Year() != 2027 || (v.Items[0].Size != nil) != c.sized || c.sized && *v.Items[0].Size != 12 {
			t.Errorf("%T: %+v, %v, %q", c.d, v, err, *calls)
		}
		if c.untagged && (v.Items[1].Tags == nil || len(v.Items[1].Tags) > 0) {
			t.Errorf("%T: an image without any tag: %+v", c.d, v.Items[1])
		}
		delete(c.routes, acr+"GetRepository")
		if _, err := ListImageVersions(context.Background(), c.d, r, "other", ""); err != errNoSuchImage { //nolint:errorlint // this very one
			t.Errorf("%T: a missing image: %v", c.d, err)
		}
		*calls = nil
		for _, bad := range []string{"", "..", "a/../b", "a?b", "/a", "A"} {
			if _, err := ListImageVersions(context.Background(), c.d, r, bad, ""); err != errImageName || len(*calls) > 0 { //nolint:errorlint // this very one
				t.Errorf("%T: %q: %v, %q", c.d, bad, err, *calls)
			}
		}
	}
}

func TestAWSImages(t *testing.T) {
	seen := speak(t, 200, `{"imageDetails":[{"imageDigest":"sha256:aa","imageTags":["1.0","latest"],"imageSizeInBytes":12,"imagePushedAt":1798859045},{"imageDigest":"sha256:bb"}],"nextToken":"more"}`)
	r := testRegistry("REGISTRYKEY", "s", "1.dkr.ecr.eu-west-1.amazonaws.com/img-x1-0123abc", "eu-west-1")
	l, err := ListImages(context.Background(), amazon{}, r, "")
	if err != nil || len(l.Items) != 1 || l.Items[0].Name != "img-x1-0123abc" || l.Items[0].Reference != *r.Endpoint {
		t.Errorf("%+v, %v", l, err)
	}
	v, err := ListImageVersions(context.Background(), amazon{}, r, "img-x1-0123abc", "")
	if err != nil || len(v.Items) != 2 || *v.Next != "more" || v.Items[0].Reference != *r.Endpoint+"@sha256:aa" || !slices.Equal(v.Items[0].Tags, []string{"1.0", "latest"}) || *v.Items[0].Size != 12 {
		t.Errorf("%+v, %v", v, err)
	}
	if a := (*seen)[0].Header.Get("Authorization"); !strings.Contains(a, "Credential=REGISTRYKEY/") {
		t.Errorf("the key of the API was used: %s", a)
	}
	if _, err := ListImageVersions(context.Background(), amazon{}, r, "other", ""); err != errNoSuchImage { //nolint:errorlint // this very one
		t.Errorf("%v", err)
	}
}
