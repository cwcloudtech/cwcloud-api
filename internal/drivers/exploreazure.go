package drivers

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cwcloud-api/internal/models"
)

const azureSASVersion = "2022-11-02"

// azureStore is a container of blobs, whose requests are signed by the key of its account.
type azureStore struct {
	endpoint, account, container string
	key                          []byte
}

func (azure) bucketStore(b *models.Bucket) (store, error) {
	key, err := base64.StdEncoding.DecodeString(*b.SecretKey)
	if err != nil {
		return nil, errors.New("invalid key of a storage account")
	}
	endpoint := strings.TrimSuffix(*b.Endpoint, "/")
	return azureStore{endpoint, *b.AccessKey, endpoint[strings.LastIndexByte(endpoint, '/')+1:], key}, nil
}

// sign makes a service SAS: of the container (c), or of a blob (b).
func (s azureStore) sign(resource, rights, blob, disposition string, duration time.Duration) url.Values {
	path := "/blob/" + s.account + "/" + s.container
	if blob != "" {
		path += "/" + blob
	}
	expiry := time.Now().UTC().Add(duration).Format("2006-01-02T15:04:05Z")
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(strings.Join([]string{
		rights, "", expiry, path, "", "", "", azureSASVersion, resource,
		"", "", // the snapshot and the scope of the encryption
		"", disposition, "", "", "", // the headers of the answer
	}, "\n")))
	q := url.Values{"sp": {rights}, "se": {expiry}, "sv": {azureSASVersion}, "sr": {resource}, "sig": {base64.StdEncoding.EncodeToString(mac.Sum(nil))}}
	if disposition != "" {
		q.Set("rscd", disposition)
	}
	return q
}

func (s azureStore) list(_ context.Context, folder, cursor string) (string, error) {
	q := s.sign("c", "rl", "", "", time.Minute)
	for k, v := range map[string]string{"restype": "container", "comp": "list", "delimiter": "/", "prefix": folder, "marker": cursor, "maxresults": strconv.Itoa(explorePage)} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return s.endpoint + "?" + q.Encode(), nil
}

func (s azureStore) object(_ context.Context, _, path, disposition string) (string, error) {
	u := url.URL{Path: "/" + path}
	return s.endpoint + u.EscapedPath() + "?" + s.sign("b", "r", path, disposition, linkDuration).Encode(), nil
}

func (azureStore) read(body []byte) (files []Object, folders []string, next string, err error) {
	var page struct {
		NextMarker string
		Blobs      struct {
			Blob []struct {
				Name       string
				Properties struct {
					Modified string `xml:"Last-Modified"`
					Size     int64  `xml:"Content-Length"`
				}
			}
			BlobPrefix []struct{ Name string }
		}
	}
	if err := xml.Unmarshal(body, &page); err != nil {
		return nil, nil, "", fmt.Errorf("unexpected list of a container: %w", err)
	}
	for _, b := range page.Blobs.Blob {
		o := Object{Path: b.Name, Size: &b.Properties.Size}
		if t, err := http.ParseTime(b.Properties.Modified); err == nil {
			o.UpdatedAt = &t
		}
		files = append(files, o)
	}
	for _, p := range page.Blobs.BlobPrefix {
		folders = append(folders, p.Name)
	}
	return files, folders, page.NextMarker, nil
}
