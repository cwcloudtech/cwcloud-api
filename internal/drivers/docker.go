package drivers

import (
	"context"
	"net/http"
	"strings"
	"time"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// DockerLogin is what docker login needs, with an image that the registry accepts.
type DockerLogin struct {
	Server    string     `json:"server"`
	Username  string     `json:"username"`
	Password  string     `json:"password"`
	Image     string     `json:"image"`
	ExpiresAt *time.Time `json:"expires_at"` // nil when the password is permanent
}

// dockerLogger is a driver whose stored keys aren't always the ones of docker.
type dockerLogger interface {
	DockerLogin(ctx context.Context, r *models.Registry) (DockerLogin, error)
}

var (
	errRenewRegistry    = errs.New(http.StatusConflict, "registry_credentials_to_renew", "this registry has no credentials for docker: renew its credentials to have some")
	errRegistryNotReady = errs.New(http.StatusConflict, "registry_not_ready", "this registry isn't ready")
)

// LoginOf is the docker login of a registry: its access key and its secret key, unless
// the driver knows better.
func LoginOf(ctx context.Context, d ProviderDriver, r *models.Registry) (l DockerLogin, err error) {
	if py.IsEmpty(r.Endpoint) {
		return l, errRegistryNotReady
	}
	if own, ok := d.(dockerLogger); ok {
		l, err = own.DockerLogin(ctx, r)
	} else {
		l, err = storedLogin(r)
	}
	if err != nil {
		return DockerLogin{}, err
	}
	l.Server = registryHost(*r.Endpoint)
	if l.Image == "" {
		l.Image = strings.TrimSuffix(withoutScheme(*r.Endpoint), "/") + "/my-image:latest"
	}
	return l, nil
}

func storedLogin(r *models.Registry) (DockerLogin, error) {
	if py.IsEmpty(r.AccessKey) || py.IsEmpty(r.SecretKey) {
		return DockerLogin{}, errRenewRegistry
	}
	return DockerLogin{Username: *r.AccessKey, Password: *r.SecretKey}, nil
}

func withoutScheme(endpoint string) string {
	if _, after, ok := strings.Cut(endpoint, "://"); ok {
		return after
	}
	return endpoint
}

// registryHost is the host of an endpoint, the only part that docker login reads.
func registryHost(endpoint string) string {
	host, _, _ := strings.Cut(withoutScheme(endpoint), "/")
	return host
}

// retryDelay is a variable for the tests.
var retryDelay = 5 * time.Second

// eventually calls f again while it fails, for one minute: the new accounts and keys take
// some seconds to be known by all the services of a provider.
func eventually(ctx context.Context, f func() error) (err error) {
	for i := range 12 {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(retryDelay):
			}
		}
		if err = f(); err == nil {
			return nil
		}
	}
	return err
}
