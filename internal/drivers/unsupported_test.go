package drivers

import (
	"testing"

	"cwcloud-api/internal/errs"
)

// A new driver has to be added here: it either creates the buckets and the registries, or
// embeds noBuckets and noRegistries.
func TestSupport(t *testing.T) {
	want := map[string][2]bool{ // buckets, registries
		"ScalewayDriver": {true, true}, "OvhDriver": {true, true}, "AwsDriver": {true, true}, "GcpDriver": {true, true},
		"AzureDriver": {true, true}, "AlibabaDriver": {true, true}, "IonosDriver": {true, true}, "VoidDriver": {true, true},
		"ExoscaleDriver": {true, false}, "ProxmoxDriver": {false, false}, "CloudflareDriver": {false, false},
	}
	for name, factory := range registry {
		w, ok := want[name]
		if !ok {
			t.Errorf("%s isn't in the list", name)
			continue
		}
		for i, err := range []error{BucketSupport(factory()), RegistrySupport(factory())} {
			if e, refused := errs.As(err); refused == w[i] || refused && e.Status != 405 {
				t.Errorf("%s, %d: %v", name, i, err)
			}
		}
	}
}
