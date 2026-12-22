package infra

import (
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

func getAllDnsZones(c *web.Ctx) web.Response {
	l, err := provider.AllDNSZones()
	return keyed(c, "zones", l, err)
}

func listDnsZones(c *web.Ctx) web.Response {
	ok, err := provider.Exists(c.Str("provider"))
	if err == nil && !ok {
		return c.KO(404, "provider does not exist", "provider_not_exist")
	}
	var l []any
	if err == nil {
		l, err = provider.DNSZones(c.Str("provider"))
	}
	if err != nil {
		logger.Errorf(c.Context(), "[admin_list_dns_zones] unexpected exception: %v", err)
		return exposed(c, err)
	}
	return keyed(c, "dns_zones", l, nil)
}

// withDNS answers what the driver of the provider returns.
func withDNS(c *web.Ctx, call func(d drivers.ProviderDriver) (any, error)) web.Response {
	ok, err := provider.Exists(c.Str("provider"))
	if err != nil {
		return exposed(c, err)
	}
	if !ok {
		return c.KO(404, "provider does not exist", "provider_not_exist")
	}
	d, err := provider.Driver(c.Str("provider"))
	if err != nil {
		return exposed(c, err)
	}
	r, err := call(d)
	if err != nil {
		return exposed(c, err)
	}
	if r == nil {
		return c.KO(405, "Not Implemented", "not_implemented")
	}
	return web.OK(r)
}

func listDnsRecords(c *web.Ctx) web.Response {
	return withDNS(c, func(d drivers.ProviderDriver) (any, error) {
		l, err := d.ListDNSRecords(c.Context())
		if err != nil || l == nil {
			return nil, err
		}
		return l, nil
	})
}

func createDnsRecord(c *web.Ctx) web.Response {
	// the creations are also counted without any action, for the existing dashboards
	countAdmDns.Inc(c.Context(), "POST", "")
	p := c.Payload()
	return withDNS(c, func(d drivers.ProviderDriver) (any, error) {
		return d.CreateCustomDNSRecord(c.Context(), py.AsStr(p["record_name"]), py.AsStr(p["dns_zone"]), py.AsStr(p["type"]), p["ttl"], p["data"])
	})
}

func deleteDnsRecord(c *web.Ctx) web.Response {
	p := c.Payload()
	return withDNS(c, func(d drivers.ProviderDriver) (any, error) {
		return d.DeleteDNSRecords(c.Context(), p["id"], py.AsStr(p["record_name"]), py.AsStr(p["dns_zone"]))
	})
}
