package drivers

import (
	"testing"

	"cwcloud-api/internal/errs"
)

// A new driver has to be added here: it either creates the instances, the buckets and the
// registries, or embeds noInstances, noBuckets and noRegistries.
func TestSupport(t *testing.T) {
	want := map[string][3]bool{ // instances, buckets, registries
		"ScalewayDriver": {true, true, true}, "OvhDriver": {true, true, true}, "AwsDriver": {true, true, true}, "GcpDriver": {true, true, true},
		"AzureDriver": {true, true, true}, "AlibabaDriver": {true, true, true}, "IonosDriver": {true, true, true}, "VoidDriver": {true, true, true},
		"ExoscaleDriver": {true, true, false}, "ProxmoxDriver": {true, false, false}, "CloudflareDriver": {false, false, false},
		"CleverCloudDriver": {false, true, false},
	}
	for name, factory := range registry {
		w, ok := want[name]
		if !ok {
			t.Errorf("%s isn't in the list", name)
			continue
		}
		for i, err := range []error{InstanceSupport(factory()), BucketSupport(factory()), RegistrySupport(factory())} {
			if e, refused := errs.As(err); refused == w[i] || refused && e.Status != 405 {
				t.Errorf("%s, %d: %v", name, i, err)
			}
		}
	}
}
