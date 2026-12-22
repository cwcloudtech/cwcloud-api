// Package storage keeps the attachments of the support tickets in a S3 bucket.
package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

type bucket struct{ url, name string }

var (
	accessKey = os.Getenv("SCW_ACCESS_KEY")
	secretKey = os.Getenv("SCW_SECRET_KEY")
	region    = os.Getenv("BUCKET_REGION")

	attachments = bucket{py.Env("ATTACHMENT_BUCKET_URL", os.Getenv("BUCKET_URL")), py.Env("ATTACHMENT_BUCKET_NAME", os.Getenv("BUCKET_NAME"))}
)

// Each function answers {status: ok}, or {status: ko, error, i18n_code, http_code,
// cid} like utils/bucket.py. path is the key of the object.

// UploadAttachment stores the local file.
func UploadAttachment(ctx context.Context, path, target string) py.Dict {
	return attachments.upload(ctx, path, target)
}

// DownloadAttachment writes the object in the local target file.
func DownloadAttachment(ctx context.Context, path, target string) py.Dict {
	return attachments.download(ctx, path, target)
}

// DeleteAttachment removes the object.
func DeleteAttachment(ctx context.Context, path string) py.Dict { return attachments.delete(ctx, path) }

func ok() py.Dict { return py.Dict{"status": "ok"} }

func ko(ctx context.Context, code int, i18n, msg string) py.Dict {
	return py.Dict{"status": "ko", "error": msg, "i18n_code": i18n, "http_code": code, "cid": cid.Get(ctx)}
}

// configured is the error of the missing settings, nil when they are there.
func (b bucket) configured(ctx context.Context) py.Dict {
	for _, v := range []string{b.url, accessKey, secretKey, b.name, region} {
		if py.IsEmpty(v) {
			return ko(ctx, 405, "bucket_settings_not_configured", "Bucket settings are not configured")
		}
	}
	return nil
}

func (b bucket) client() (*minio.Client, error) {
	return minio.New(b.url, &minio.Options{Creds: credentials.NewStaticV4(accessKey, secretKey, ""), Secure: true, Region: region})
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func (b bucket) upload(ctx context.Context, path, target string) py.Dict {
	if e := b.configured(ctx); e != nil {
		return e
	}
	if !exists(path) {
		base := filepath.Base(path)
		if !exists(base) {
			logger.Errorf(ctx, "[upload_bucket] file not exists: path_file = %s, basename = %s, target_name = %s", path, base, target)
			return ko(ctx, 404, "file_not_found", "File not exists")
		}
		logger.Debugf(ctx, "[upload_bucket] file not exists, switching path_file = %s with basename = %s", path, base)
		path, target = base, path
	}
	err := func() error {
		c, err := b.client()
		if err != nil {
			return err
		}
		found, err := c.BucketExists(ctx, b.name)
		if err != nil {
			return err
		}
		logger.Debugf(ctx, "[upload_bucket] found = %s", py.Str(found))
		if !found {
			if err := c.MakeBucket(ctx, b.name, minio.MakeBucketOptions{Region: region}); err != nil {
				return err
			}
		}
		_, err = c.FPutObject(ctx, b.name, target, path, minio.PutObjectOptions{ContentType: "application/octet-stream"})
		return err
	}()
	if err != nil {
		logger.Errorf(ctx, "[upload_bucket] unexpected error when uploading path_file = %s into bucket_name = %s e.type = %T, e.msg = %v", path, b.name, err, err)
		return ko(ctx, 500, "bucket_upload_error", "bucket upload error")
	}
	return ok()
}

func (b bucket) download(ctx context.Context, path, target string) py.Dict {
	return b.withBasename(ctx, "download_from_bucket", "File not found: target_name = "+target+", path_file = ", path, func(c *minio.Client, key string) error {
		return c.FGetObject(ctx, b.name, key, target, minio.GetObjectOptions{})
	})
}

func (b bucket) delete(ctx context.Context, path string) py.Dict {
	return b.withBasename(ctx, "delete_from_bucket", "File not found: path_file = ", path, func(c *minio.Client, key string) error {
		return c.RemoveObject(ctx, b.name, key, minio.RemoveObjectOptions{})
	})
}

// withBasename tries the key, then its last part only: the old objects are at the
// root of the bucket.
func (b bucket) withBasename(ctx context.Context, name, failure, path string, do func(c *minio.Client, key string) error) py.Dict {
	if e := b.configured(ctx); e != nil {
		return e
	}
	for {
		c, err := b.client()
		if err == nil {
			err = do(c, path)
		}
		if err == nil {
			return ok()
		}
		logger.Warnf(ctx, "[bucket][%s] %s%s, e.type = %T, e.msg = %v", name, failure, path, err, err)
		base := path[strings.LastIndexByte(path, '/')+1:]
		if base == path {
			return ko(ctx, 404, "file_not_found", failure+path)
		}
		logger.Infof(ctx, "[bucket][%s] switch file_path path_file = %s with basename = %s", name, path, base)
		path = base
	}
}
