package account

import (
	"errors"
	"net/http"

	"github.com/skip2/go-qrcode"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

// configKey is the API key of the path, or the answer when it can't be used.
func configKey(c *web.Ctx) (*models.ApiKeys, *web.Response) {
	key, err := ownKey(c.Context(), c.User.ID, c.Str("key_id"))
	var r web.Response
	switch {
	case err != nil:
		r = web.Fail(err)
	case key == nil:
		r = web.JSON(http.StatusNotFound, py.Obj{{K: "error", V: "api key not found"}, {K: "i18n_code", V: "api_key_not_found"}})
	default:
		return key, nil
	}
	return nil, &r
}

// getQrCode is the QR code read by the mobile application: "<url>=<secret key>".
func getQrCode(c *web.Ctx) web.Response {
	key, refused := configKey(c)
	if refused != nil {
		return *refused
	}
	png, err := qrcode.Encode(config.APIURL()+"="+py.Str(key.SecretKey), qrcode.Medium, 410)
	if err != nil {
		return web.Fail(err)
	}
	return web.Bytes(http.StatusOK, "image/png", png)
}

// downloadConfigFile is the configuration file of the cwc command line.
func downloadConfigFile(c *web.Ctx) web.Response {
	key, refused := configKey(c)
	if refused != nil {
		return *refused
	}
	name, region, err := firstRegion()
	if err != nil {
		return c.Err(err)
	}
	content, err := jinja.RenderFile("config_file.j2", py.Dict{
		"endpoint": config.APIURL(), "provider": name, "region": region, "format": "pretty",
		"access_key": py.Deref(key.AccessKey), "secret_key": py.Deref(key.SecretKey),
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.Bytes(http.StatusOK, "text/plain; charset=utf-8", []byte(content)).With("Content-Disposition", "attachment;filename=config")
}

// firstRegion is the default provider and its default region.
func firstRegion() (name, region string, err error) {
	providers, err := provider.List()
	if err != nil {
		return "", "", err
	}
	if len(providers) == 0 {
		return "", "", errors.New("no provider is configured")
	}
	name = py.AsStr(py.AsDict(providers[0])["name"])
	infos, err := provider.Infos(name, "regions")
	if err != nil {
		return "", "", err
	}
	regions := py.AsList(infos)
	if len(regions) == 0 {
		return "", "", errors.New("the provider " + name + " has no region")
	}
	return name, py.AsStr(py.AsDict(regions[0])["name"]), nil
}
