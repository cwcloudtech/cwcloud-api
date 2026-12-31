package infra

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// The refusal comes before the reading of the types and of the regions, which aren't in this
// configuration, hence before anything is stored: there's no database here.
func TestUnsupportedResources(t *testing.T) {
	dir, former := t.TempDir(), config.RootDir
	t.Cleanup(func() { config.RootDir = former })
	config.RootDir = dir
	conf := "providers:\n"
	for _, d := range []string{"Exoscale", "Proxmox", "Cloudflare", "CleverCloud"} {
		conf += "  - name: " + d + "\n    driver: " + d + "Driver\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "cloud_environments.yml"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		provider, code string
		create         func(*web.Ctx) web.Response
	}{
		{"Proxmox", "bucket_not_supported", createBucket}, {"Cloudflare", "bucket_not_supported", createBucket},
		{"Exoscale", "registry_not_supported", addRegistry}, {"Proxmox", "registry_not_supported", addRegistry},
		{"Cloudflare", "registry_not_supported", addRegistry}, {"CleverCloud", "registry_not_supported", addRegistry},
		{"Cloudflare", "instance_not_supported", addInstance}, {"CleverCloud", "instance_not_supported", addInstance},
		{"CleverCloud", "instance_not_supported", addNewInstance},
	} {
		ctx := web.NewCtx(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil))
		ctx.User = &models.User{IsAdmin: py.Ptr(true)}
		ctx.Params = py.Dict{"provider": c.provider, "region": "r"}
		ctx.Body = py.Dict{"name": "data", "email": "a@b.c", "type": "private"}
		r := c.create(ctx)
		body := map[string]any{}
		if o, ok := r.Body.(py.Obj); ok {
			for _, kv := range o {
				body[kv.K] = kv.V
			}
		}
		if r.Status != 405 || body["i18n_code"] != c.code || body["status"] != "ko" || py.IsEmpty(body["error"]) {
			t.Errorf("%s: %d %v, want 405 %s", c.provider, r.Status, r.Body, c.code)
		}
	}
}
