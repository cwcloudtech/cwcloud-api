// Package provider reads the providers, their instance types and prices, and the DNS
// zones from cloud_environments.yml.
package provider

import (
	"os"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/py"
)

// The errors are errs.Error: provider_not_exist, instance_in_region_not_found... A
// key missing from the file is a plain error, whose text is the quoted key.

// Exists tells whether the provider is configured.
func Exists(name string) (bool, error) {
	c, err := config.Cloud()
	if err != nil {
		return false, err
	}
	providers, err := drivers.Items(c, "providers")
	if err != nil {
		return false, err
	}
	for _, p := range providers {
		n, err := drivers.Get(p, "name")
		if err != nil {
			return false, err
		}
		if n == name {
			return true, nil
		}
	}
	return false, nil
}

// List is the providers section.
func List() ([]any, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	v, err := drivers.Get(c, "providers")
	return py.AsList(v), err
}

// Infos is a key of a provider.
func Infos(provider, key string) (any, error) { return drivers.ProviderInfos(provider, key) }

// Driver is the driver of a provider.
func Driver(provider string) (drivers.ProviderDriver, error) { return drivers.ByProvider(provider) }

// InstancePrice is the price (string) of an instance type, 0 when it isn't set.
func InstancePrice(provider, region, zone, instanceType string) (any, error) {
	prices, err := ZonePricing(provider, region, zone)
	if err != nil {
		return nil, err
	}
	for _, p := range prices {
		p := p.(py.Dict)
		if p["name"] != instanceType {
			continue
		}
		if py.IsEmpty(p["price"]) {
			return int64(0), nil
		}
		return p["price"], nil
	}
	return nil, errTypeNotFound()
}

// AvailableInstances is the regions and zones with an enabled type.
func AvailableInstances(provider string) ([]any, error) {
	return regions(provider, func(zone py.Dict) (any, error) { return zone["name"], nil })
}

// InstancesPricing is the types by region and zone. A zone with an enabled type lists
// all of its types, the disabled ones included.
func InstancesPricing(provider string) ([]any, error) {
	return regions(provider, func(zone py.Dict) (any, error) {
		return py.Dict{"name": zone["name"], "instances": zone["instance_types"]}, nil
	})
}

// regions maps the zones with an enabled type, by region.
func regions(provider string, f func(zone py.Dict) (any, error)) ([]any, error) {
	configs, err := drivers.InstanceConfigs(provider)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, c := range configs {
		region, err := drivers.Get(c, "region")
		if err != nil {
			return nil, err
		}
		zones, err := drivers.Items(c, "zones")
		if err != nil {
			return nil, err
		}
		available := []any{}
		for _, z := range zones {
			name, err := drivers.Get(z, "name")
			if err != nil {
				return nil, err
			}
			// through the lookup by name: the first region or zone of a name wins
			types, err := enabledTypes(configs, region, name)
			if err != nil {
				return nil, err
			}
			if len(types) > 0 {
				v, err := f(z)
				if err != nil {
					return nil, err
				}
				available = append(available, v)
			}
		}
		if len(available) > 0 {
			out = append(out, py.Dict{"region": region, "zones": available})
		}
	}
	return out, nil
}

func errTypeNotFound() error {
	return errs.New(404, "instance_type_in_zone_not_found", "instance type in this zone not found")
}

// enabledTypes is the enabled types of a zone.
func enabledTypes(configs []py.Dict, region, zone any) ([]py.Dict, error) {
	for _, c := range configs {
		if r, err := drivers.Get(c, "region"); err != nil {
			return nil, err
		} else if r != region {
			continue
		}
		zones, err := drivers.Items(c, "zones")
		if err != nil {
			return nil, err
		}
		for _, z := range zones {
			if py.Str(z["name"]) != py.Str(zone) {
				continue
			}
			types, err := drivers.Items(z, "instance_types")
			if err != nil {
				return nil, err
			}
			var out []py.Dict
			for _, t := range types {
				ok, err := enabled(t)
				if err != nil {
					return nil, err
				}
				if ok {
					out = append(out, t)
				}
			}
			return out, nil
		}
		return nil, errTypeNotFound()
	}
	return nil, errs.New(404, "instance_in_region_not_found", "instance in this region not found")
}

// enabled: a type without the disabled key is always enabled, even without a price;
// with "disabled: false", it needs one.
func enabled(t py.Dict) (bool, error) {
	disabled, ok := t["disabled"]
	if !ok {
		return true, nil
	}
	if truthy(disabled) {
		return false, nil
	}
	v, err := drivers.Get(t, "price_variable")
	return os.Getenv(py.Str(v)) != "", err
}

// truthy is the plain truth value: unlike py.IsTrue, "false" is true.
func truthy(v any) bool {
	if s, ok := v.(string); ok {
		return s != ""
	}
	return py.IsNotEmpty(v)
}

func zoneTypes(provider, region, zone string) ([]py.Dict, error) {
	configs, err := drivers.InstanceConfigs(provider)
	if err != nil {
		return nil, err
	}
	return enabledTypes(configs, region, zone)
}

// AvailableInstancesConfig is the enabled types of a zone, with their settings.
func AvailableInstancesConfig(provider, region, zone string) ([]any, error) {
	types, err := zoneTypes(provider, region, zone)
	out := []any{}
	for _, t := range types {
		out = append(out, t)
	}
	return out, err
}

// AvailableInstanceTypes is the names of the enabled types of a zone.
func AvailableInstanceTypes(provider, region, zone string) ([]any, error) {
	types, err := zoneTypes(provider, region, zone)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, t := range types {
		n, err := drivers.Get(t, "type")
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// ZonePricing is the {name, price} of the types of a zone. The price is the string of
// the environment variable, nil when it isn't set.
func ZonePricing(provider, region, zone string) ([]any, error) {
	types, err := zoneTypes(provider, region, zone)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, t := range types {
		name, err := drivers.Get(t, "type")
		if err != nil {
			return nil, err
		}
		variable, err := drivers.Get(t, "price_variable")
		if err != nil {
			return nil, err
		}
		var price any
		if v, ok := os.LookupEnv(py.Str(variable)); ok {
			price = v
		}
		out = append(out, py.Dict{"name": name, "price": price})
	}
	return out, nil
}

// DNSZones is the names of the zones of a provider.
func DNSZones(provider string) ([]any, error) { return drivers.ProviderDNSZones(provider) }

// DNSDriver is the driver of a provider, or the one of its DNS zones when it only has
// some (Cloudflare). It's nil when there's no such provider.
func DNSDriver(provider string) (drivers.ProviderDriver, error) {
	if ok, err := Exists(provider); err != nil {
		return nil, err
	} else if ok {
		return Driver(provider)
	}
	zones, err := drivers.ProviderDNSZones(provider)
	if err != nil || len(zones) == 0 {
		return nil, err
	}
	return drivers.ByDNSZone(py.Str(zones[0]))
}

// DNSProviders lists the providers which have a zone.
func DNSProviders() ([]any, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	zones, err := drivers.Items(c, "dns_zones")
	if err != nil {
		return nil, err
	}
	out, seen := []any{}, map[string]bool{}
	for _, z := range zones {
		p, err := drivers.ZoneProvider(z)
		if err != nil {
			return nil, err
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// AllDNSZones is the names of all the zones, none without a dns_zones section.
func AllDNSZones() ([]any, error) { return drivers.DNSZoneNames() }

// FirstDNSZone is the default zone.
func FirstDNSZone() (string, error) {
	zones, err := drivers.DNSZoneNames()
	if err != nil {
		return "", err
	}
	if len(zones) > 0 {
		return py.Str(zones[0]), nil
	}
	return "comwork.cloud", nil
}
