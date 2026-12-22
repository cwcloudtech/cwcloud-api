package drivers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// The sections of cloud_environments.yml which the drivers need. They're here rather
// than in the provider package, which depends on this one.

// KeyError is a missing key of the configuration. Its text is the quoted key, which
// some routes answer.
func KeyError(key string) error { return fmt.Errorf("'%s'", key) }

// Get is a mandatory key of an object of the configuration.
func Get(d py.Dict, key string) (any, error) {
	v, ok := d[key]
	if !ok {
		return nil, KeyError(key)
	}
	return v, nil
}

// Items is a mandatory list of objects of the configuration.
func Items(d py.Dict, key string) ([]py.Dict, error) {
	v, err := Get(d, key)
	if err != nil {
		return nil, err
	}
	l, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s isn't a list in cloud_environments.yml", key)
	}
	out := make([]py.Dict, len(l))
	for i, x := range l {
		if out[i], ok = x.(py.Dict); !ok {
			return nil, fmt.Errorf("%s has an invalid item in cloud_environments.yml", key)
		}
	}
	return out, nil
}

// ProviderInfos is a key of a provider.
func ProviderInfos(provider, key string) (any, error) {
	p, err := providerConfig(provider)
	if err != nil {
		return nil, err
	}
	return Get(p, key)
}

func providerConfig(name string) (py.Dict, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	providers, err := Items(c, "providers")
	if err != nil {
		return nil, err
	}
	for _, p := range providers {
		if p["name"] == name {
			return p, nil
		}
	}
	return nil, errs.New(404, "provider_not_exist", "provider not found")
}

// InstanceConfigs is the regions of a provider.
func InstanceConfigs(provider string) ([]py.Dict, error) {
	p, err := providerConfig(provider)
	if err != nil {
		return nil, err
	}
	return Items(p, "instance_configs")
}

// SpecificConfig is a key of a zone (sg, subnet...), nil when it isn't set.
func SpecificConfig(ctx context.Context, provider, key, region, zone string) (any, error) {
	regions, err := InstanceConfigs(provider)
	if err != nil {
		return nil, err
	}
	var found any
	for _, r := range regions {
		if r["region"] != region {
			continue
		}
		zones, err := Items(r, "zones")
		if err != nil {
			return nil, err
		}
		for _, z := range zones {
			if z["name"] == zone {
				found = z[key]
				break
			}
		}
	}
	logger.Infof(ctx, "[provider][get_specific_config] provider = %s, key = %s, region = %s, zone = %s = > config = %s", provider, key, region, zone, py.Str(found))
	return found, nil
}

// ZoneProvider is the name of the provider behind the driver of a zone.
func ZoneProvider(zone py.Dict) (string, error) {
	d, err := Get(zone, "driver")
	return strings.ToLower(strings.ReplaceAll(py.Str(d), "Driver", "")), err
}

// ProviderDNSZones is the names of the DNS zones of a provider.
func ProviderDNSZones(provider string) ([]any, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	zones, err := Items(c, "dns_zones")
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, z := range zones {
		p, err := ZoneProvider(z)
		if err != nil {
			return nil, err
		}
		if p == provider {
			out = append(out, z["name"])
		}
	}
	return out, nil
}

// dnsZones is the zones of the configuration, none when there's no such section.
func dnsZones() ([]py.Dict, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	if _, ok := c["dns_zones"]; !ok {
		return nil, nil
	}
	return Items(c, "dns_zones")
}

// DNSZoneNames is the names of all the DNS zones.
func DNSZoneNames() ([]any, error) {
	zones, err := dnsZones()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, z := range zones {
		n, err := Get(z, "name")
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// ByDNSZone is the driver of a DNS zone.
func ByDNSZone(zone string) (ProviderDriver, error) {
	zones, err := dnsZones()
	if err != nil {
		return nil, err
	}
	for _, z := range zones {
		if z["name"] != zone {
			continue
		}
		name := z["driver"]
		if py.IsEmpty(name) {
			if name, err = Get(z, "strategy"); err != nil {
				return nil, err
			}
		}
		return ByName(driverName(name))
	}
	return nil, fmt.Errorf("no driver for the DNS zone %q", zone)
}

// ZoneID is the id of a DNS zone, nil when it isn't set.
func ZoneID(zone string) (any, error) {
	zones, err := dnsZones()
	if err != nil {
		return nil, err
	}
	for _, z := range zones {
		if z["name"] == zone && py.IsNotEmptyKey(z, "zone_id") {
			return z["zone_id"], nil
		}
	}
	return nil, nil
}

// ByProvider is the driver of a provider.
func ByProvider(provider string) (ProviderDriver, error) {
	p, err := providerConfig(provider)
	if err != nil {
		return nil, err
	}
	name, err := Get(p, "driver")
	if err == nil && py.IsEmpty(name) {
		name, err = Get(p, "strategy")
	}
	if err != nil {
		return nil, err
	}
	return ByName(driverName(name))
}

// driverName accepts the former names (ScalewayStrategy).
func driverName(v any) string { return strings.ReplaceAll(py.Str(v), "Strategy", "Driver") }

// firewallTags is the network tags of the GCP machines.
func firewallTags() ([]any, error) {
	c, err := config.Cloud()
	if err != nil {
		return nil, err
	}
	tags, ok := c["firewall_tags"]
	if !ok {
		return []any{}, nil
	}
	l, ok := tags.([]any)
	if !ok && tags != nil {
		return nil, errors.New("firewall_tags isn't a list in cloud_environments.yml")
	}
	return l, nil
}
