package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/py"
)

// TestParity replays the calls of testdata/*.json, the answers of the former
// implementation, on the .yml of the same name. PROVIDER_PARITY_DIR adds a folder.
func TestParity(t *testing.T) {
	for k, v := range map[string]string{"EDGE_PRICE": "0.5", "EDGE_EMPTY": "", "EDGE_ZERO": "0", "PRICE_DEV1_S": "0.024", "PRICE_d2_2": "0.017"} {
		t.Setenv(k, v)
	}
	files, _ := filepath.Glob("testdata/*.json")
	if d := os.Getenv("PROVIDER_PARITY_DIR"); d != "" {
		more, _ := filepath.Glob(d + "/*.json")
		files = append(files, more...)
	}
	root := config.RootDir
	defer func() { config.RootDir = root }()
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			yml, err := os.ReadFile(strings.TrimSuffix(file, ".json") + ".yml")
			if err != nil {
				t.Fatal(err)
			}
			config.RootDir = t.TempDir()
			if err := os.WriteFile(config.Path("cloud_environments.yml"), yml, 0o600); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var calls map[string]any
			if err := json.Unmarshal(b, &calls); err != nil {
				t.Fatal(err)
			}
			for call, want := range calls {
				if got := replay(t, call); !reflect.DeepEqual(got, want) {
					t.Errorf("%s\n got %v\nwant %v", call, got, want)
				}
			}
		})
	}
}

func replay(t *testing.T, call string) any {
	name, rest, _ := strings.Cut(call, "|")
	a := strings.Split(rest, "|")
	var v any
	var err error
	switch name {
	case "List":
		v, err = List()
	case "DNSProviders":
		var l []any
		l, err = DNSProviders()
		slices.SortFunc(l, func(a, b any) int { return strings.Compare(a.(string), b.(string)) }) // a set in python
		v = l
	case "AllDNSZones":
		v, err = AllDNSZones()
	case "FirstDNSZone":
		v, err = FirstDNSZone()
	case "Exists":
		v, err = Exists(a[0])
	case "AvailableInstances":
		v, err = AvailableInstances(a[0])
	case "InstancesPricing":
		v, err = InstancesPricing(a[0])
	case "DNSZones":
		v, err = DNSZones(a[0])
	case "Infos":
		v, err = Infos(a[0], a[1])
	case "AvailableInstancesConfig":
		v, err = AvailableInstancesConfig(a[0], a[1], a[2])
	case "AvailableInstanceTypes":
		v, err = AvailableInstanceTypes(a[0], a[1], a[2])
	case "ZonePricing":
		v, err = ZonePricing(a[0], a[1], a[2])
	case "InstancePrice":
		v, err = InstancePrice(a[0], a[1], a[2], a[3])
	default:
		t.Fatalf("unknown call %s", name)
	}
	if err != nil {
		e := py.Dict{"error": err.Error(), "code": nil, "i18n": nil}
		if b, ok := errs.As(err); ok {
			e["code"], e["i18n"] = b.Status, b.I18n
		}
		v = e
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Cloudflare only has DNS zones: it isn't in the providers.
func TestDNSDriver(t *testing.T) {
	root := config.RootDir
	defer func() { config.RootDir = root }()
	config.RootDir = t.TempDir()
	yml := "providers: [{name: scaleway, driver: ScalewayDriver}]\ndns_zones: [{name: a.io, driver: CloudflareDriver}]\n"
	if err := os.WriteFile(config.Path("cloud_environments.yml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"scaleway": "drivers.scaleway", "cloudflare": "drivers.cloudflare", "aws": "<nil>"} {
		if d, err := DNSDriver(name); err != nil || reflect.TypeOf(d) == nil && want != "<nil>" || reflect.TypeOf(d) != nil && reflect.TypeOf(d).String() != want {
			t.Errorf("%s: %T, %v, want %s", name, d, err, want)
		}
	}
}
