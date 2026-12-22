package infra

import (
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// keyed answers {status: ok, <key>: value}.
func keyed(c *web.Ctx, key string, value any, err error) web.Response {
	if err != nil {
		return c.Err(err)
	}
	return web.OK(py.Dict{"status": "ok", key: value})
}

// exposed answers an error with its text, whatever it is: some endpoints of the
// configuration have always told the administrators what's wrong with it.
func exposed(c *web.Ctx, err error) web.Response { return c.KO(500, httpText(err), "") }

// httpText is the text of an error, with its status code for the business ones.
func httpText(err error) string {
	if e, ok := errs.As(err); ok {
		return "HTTP Error " + py.Str(e.Status) + ": " + e.Message
	}
	return err.Error()
}

func getAllProviders(c *web.Ctx) web.Response {
	l, err := provider.List()
	return keyed(c, "providers", l, err)
}

func getAllDnsProviders(c *web.Ctx) web.Response {
	l, err := provider.DNSProviders()
	if err != nil {
		logger.Errorf(c.Context(), "[admin_list_dns_providers] unexpected exception: %v", err)
		return exposed(c, err)
	}
	return keyed(c, "providers", l, nil)
}

func getProviderRegions(c *web.Ctx) web.Response {
	l, err := provider.Infos(c.Str("provider"), "regions")
	return keyed(c, "regions", l, err)
}

func getInstancesByProvider(c *web.Ctx) web.Response {
	l, err := provider.AvailableInstances(c.Str("provider"))
	return keyed(c, "availability", l, err)
}

func getProviderInstancesTypes(c *web.Ctx) web.Response {
	l, err := provider.AvailableInstanceTypes(c.Str("provider"), c.Str("region"), c.Str("zone"))
	if e, ok := errs.As(err); ok {
		// yes, ok: the clients of this endpoint only know that status
		return web.JSON(e.Status, py.Dict{"status": "ok", "error": e.Message, "i18n_code": e.I18n, "cid": c.CID()})
	}
	return keyed(c, "types", l, err)
}

func getProviderInstancesPricing(c *web.Ctx) web.Response {
	l, err := provider.ZonePricing(c.Str("provider"), c.Str("region"), c.Str("zone"))
	return keyed(c, "types", l, err)
}

func getProviderInstancesConfig(c *web.Ctx) web.Response {
	l, err := provider.AvailableInstancesConfig(c.Str("provider"), c.Str("region"), c.Str("zone"))
	return keyed(c, "instances", l, err)
}

func getInstanceTypes(c *web.Ctx) web.Response {
	ok, err := provider.Exists(c.Str("provider"))
	if err != nil {
		return web.Fail(err)
	}
	if !ok {
		return c.KO(404, "provider doesn't exist", "provider_not_exist")
	}
	l, err := provider.Infos(c.Str("provider"), "instance_types")
	return keyed(c, "types", l, err)
}

func pricingGet(c *web.Ctx) web.Response {
	prices, err := provider.InstancesPricing(c.Str("provider"))
	return keyed(c, "prices", prices, err)
}
