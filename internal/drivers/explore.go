package drivers

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// The content of a bucket is read with its own keys, never with those of the API. All the
// requests are signed addresses: the one of a file is given as it is to the clients, so
// that its content doesn't go through the API.

// Object is a file of a bucket, or a folder: what the names before a "/" have in common.
type Object struct {
	Type      string     `json:"type"` // file or folder
	Name      string     `json:"name"`
	Path      string     `json:"path"` // from the root of the bucket, with a "/" at the end for a folder
	Size      *int64     `json:"size"` // nil for a folder
	UpdatedAt *time.Time `json:"updated_at"`
}

// Objects is a page of a folder. Next is the cursor of the following one, nil for the last.
type Objects struct {
	Path  string   `json:"path"`
	Items []Object `json:"items"`
	Next  *string  `json:"next"`
}

// Download is a temporary address, which needs no credentials.
type Download struct {
	URL       string `json:"url"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	ExpiresAt string `json:"expires_at"`
}

const (
	explorePage  = 100
	linkDuration = 15 * time.Minute // to begin the download, which may last longer
)

var (
	errBucketNotReady = errs.New(http.StatusConflict, "bucket_not_ready", "this bucket isn't ready")
	errNoKeys         = errs.New(http.StatusMethodNotAllowed, "no_credentials_to_explore", "there are no access key and secret key to read the content")
	errRefusedKeys    = errs.New(http.StatusConflict, "credentials_refused", "the provider refused the credentials: renew them")
	errNoSuchObject   = errs.New(http.StatusNotFound, "object_not_found", "this file doesn't exist")
	errCursor         = errs.New(http.StatusBadRequest, "invalid_cursor", "invalid cursor")
)

// store signs the requests of a bucket.
type store interface {
	// list is the address of a page of a folder.
	list(ctx context.Context, folder, cursor string) (string, error)
	// object is the address of a file, whose answer has this Content-Disposition.
	object(ctx context.Context, method, path, disposition string) (string, error)
	// read decodes a page.
	read(body []byte) (files []Object, folders []string, next string, err error)
}

// bucketStore is a driver whose buckets don't speak S3, or whose endpoint isn't the one of S3.
type bucketStore interface {
	bucketStore(b *models.Bucket) (store, error)
}

func storeOf(d ProviderDriver, b *models.Bucket) (store, error) {
	if py.IsEmpty(b.Endpoint) {
		return nil, errBucketNotReady
	}
	if py.IsEmpty(b.AccessKey) || py.IsEmpty(b.SecretKey) {
		return nil, errNoKeys
	}
	if own, ok := d.(bucketStore); ok {
		return own.bucketStore(b)
	}
	return s3Of(b)
}

// ListObjects is a page of a folder of a bucket, "" for its root.
func ListObjects(ctx context.Context, d ProviderDriver, b *models.Bucket, folder, cursor string) (Objects, error) {
	s, err := storeOf(d, b)
	if err != nil {
		return Objects{}, err
	}
	if folder != "" && !strings.HasSuffix(folder, "/") {
		folder += "/"
	}
	address, err := s.list(ctx, folder, cursor)
	if err != nil {
		return Objects{}, err
	}
	_, body, err := signed(ctx, http.MethodGet, address)
	if err != nil {
		return Objects{}, err
	}
	files, folders, next, err := s.read(body)
	if err != nil {
		return Objects{}, err
	}
	out := Objects{Path: folder, Items: make([]Object, 0, len(files)+len(folders))}
	for _, f := range folders {
		out.Items = append(out.Items, Object{Type: "folder", Name: strings.TrimSuffix(strings.TrimPrefix(f, folder), "/"), Path: f})
	}
	for _, f := range files {
		if f.Path == folder { // the empty file which some clients create for a folder
			continue
		}
		f.Type, f.Name = "file", strings.TrimPrefix(f.Path, folder)
		out.Items = append(out.Items, f)
	}
	if next != "" {
		out.Next = &next
	}
	return out, nil
}

// DownloadObject is a temporary address to download a file of a bucket.
func DownloadObject(ctx context.Context, d ProviderDriver, b *models.Bucket, path string) (Download, error) {
	s, err := storeOf(d, b)
	if err != nil {
		return Download{}, err
	}
	// a missing file, or keys which don't work anymore, are told here and not by the address
	address, err := s.object(ctx, http.MethodHead, path, "")
	if err != nil {
		return Download{}, err
	}
	size, _, err := signed(ctx, http.MethodHead, address)
	if err != nil {
		return Download{}, err
	}
	name := path[strings.LastIndexByte(path, '/')+1:]
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if disposition == "" {
		disposition = "attachment"
	}
	expires := time.Now().UTC().Add(linkDuration).Truncate(time.Second)
	if address, err = s.object(ctx, http.MethodGet, path, disposition); err != nil {
		return Download{}, err
	}
	return Download{URL: address, Name: name, Size: size, ExpiresAt: expires.UTC().Format(time.RFC3339)}, nil
}

// signed sends a request to a signed address, which must not be in the errors.
func signed(ctx context.Context, method, address string) (size int64, body []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, method, address, nil) // #nosec G704 -- the endpoint was given by the provider
	if err != nil {
		return 0, nil, errors.New("invalid address of a bucket")
	}
	res, err := httpClient().Do(req) // #nosec G704
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return 0, nil, fmt.Errorf("the bucket can't be read on %s: %w", req.URL.Host, err)
	}
	defer res.Body.Close()
	body, err = io.ReadAll(res.Body)
	if err != nil {
		return 0, nil, err
	}
	switch {
	case py.IsResponseOK(res.StatusCode):
		return res.ContentLength, body, nil
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return 0, nil, errRefusedKeys
	case res.StatusCode == http.StatusNotFound && method == http.MethodHead:
		return 0, nil, errNoSuchObject
	}
	return 0, nil, &restError{req.URL.Host, res.StatusCode, string(body[:min(len(body), 500)])}
}

// s3Store is a bucket which speaks S3.
type s3Store struct {
	client *minio.Client
	bucket string
}

// s3Of reads the endpoint of a bucket: https://<bucket>.<host>, or https://<host>/<bucket>.
func s3Of(b *models.Bucket) (store, error) {
	endpoint := *b.Endpoint
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, errors.New("invalid endpoint of a bucket")
	}
	host, bucket, lookup := u.Host, strings.Trim(u.Path, "/"), minio.BucketLookupPath
	if bucket == "" {
		bucket, host, _ = strings.Cut(u.Host, ".")
		lookup = minio.BucketLookupDNS
	}
	region := py.Val(b.Region)
	// s3.<region>.<provider>: the region of OVH is GRA11 for its machines, and gra for its buckets
	if labels := strings.Split(host, "."); len(labels) > 3 && labels[0] == "s3" {
		region = labels[1]
	}
	return newS3(b, host, bucket, region, u.Scheme == "https", lookup)
}

func newS3(b *models.Bucket, host, bucket, region string, secure bool, lookup minio.BucketLookupType) (store, error) {
	if region == "" {
		region = "us-east-1"
	}
	c, err := minio.New(host, &minio.Options{
		Creds: credentials.NewStaticV4(*b.AccessKey, *b.SecretKey, ""), Secure: secure, Region: region, BucketLookup: lookup,
	})
	if err != nil {
		return nil, err
	}
	c.SetS3EnableDualstack(false) // the address of AWS is the one of the endpoint
	return s3Store{c, bucket}, nil
}

func (s s3Store) list(ctx context.Context, folder, cursor string) (string, error) {
	query := url.Values{"list-type": {"2"}, "delimiter": {"/"}, "encoding-type": {"url"}, "prefix": {folder}, "max-keys": {strconv.Itoa(explorePage)}}
	if cursor != "" {
		query.Set("continuation-token", cursor)
	}
	u, err := s.client.Presign(ctx, http.MethodGet, s.bucket, "", time.Minute, query)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (s s3Store) object(ctx context.Context, method, path, disposition string) (string, error) {
	query := url.Values{}
	if disposition != "" {
		query.Set("response-content-disposition", disposition)
	}
	u, err := s.client.Presign(ctx, method, s.bucket, path, linkDuration, query)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (s3Store) read(body []byte) (files []Object, folders []string, next string, err error) {
	var page struct {
		Encoding string `xml:"EncodingType"`
		Next     string `xml:"NextContinuationToken"`
		Contents []struct {
			Key          string
			Size         int64
			LastModified time.Time
		}
		CommonPrefixes []struct{ Prefix string }
	}
	if err := xml.Unmarshal(body, &page); err != nil {
		return nil, nil, "", fmt.Errorf("unexpected list of a bucket: %w", err)
	}
	decode := func(key string) string {
		if page.Encoding == "url" {
			if k, err := url.QueryUnescape(key); err == nil {
				return k
			}
		}
		return key
	}
	for _, c := range page.Contents {
		files = append(files, Object{Path: decode(c.Key), Size: &c.Size, UpdatedAt: &c.LastModified})
	}
	for _, p := range page.CommonPrefixes {
		folders = append(folders, decode(p.Prefix))
	}
	return files, folders, page.Next, nil
}
