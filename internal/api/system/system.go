// Package system holds the health checks and the tests of the errors.
package system

import (
	"errors"
	"net/http"
	"os"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

var manifestFile = py.EnvOr("MANIFEST_FILE_PATH", "manifest.json")

func alive(*web.Ctx) web.Response {
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "alive", V: true}})
}

func getManifest(c *web.Ctx) web.Response {
	b, err := os.ReadFile(manifestFile) // #nosec G304 -- set by the operator
	if err != nil {
		logger.Errorf(c.Context(), "[manifest] %v", err)
		return c.KO(http.StatusInternalServerError, "the manifest is not available", "")
	}
	m, err := py.DecodeOrdered(b)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(m)
}

func generateFunctionalEx(*web.Ctx) web.Response {
	return web.Raise(http.StatusBadRequest, py.Obj{{K: "error", V: "functional error test"}, {K: "i18n_code", V: "functional_error"}})
}

func generateTechnicalEx(*web.Ctx) web.Response { return web.Fail(errors.New("technical error test")) }
