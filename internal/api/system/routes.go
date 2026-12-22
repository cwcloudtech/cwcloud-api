package system

import (
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countHealth   = obs.NewCounter("health_api", "Health API counter")
	countPing     = obs.NewCounter("ping_api", "Ping API counter")
	countManifest = obs.NewCounter("manifest_api", "Manifest API counter")
	countError    = obs.NewCounter("error_api", "Error API counter")
)

// Routes are the endpoints of the package. Their parameters and payloads are described
// in internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{
		{Method: "GET", Path: "/health", Span: "health", Counter: countHealth, Handler: alive},

		{Method: "GET", Path: "/ping", Span: "ping", Counter: countPing, Handler: alive},

		{Method: "GET", Path: "/manifest", Span: "manifest", Counter: countManifest, Handler: getManifest},

		{Method: "GET", Path: "/error/400", Span: "error", Counter: countError, Action: "func", Handler: generateFunctionalEx},
		{Method: "GET", Path: "/error/500", Span: "error", Counter: countError, Action: "tech", Handler: generateTechnicalEx},
	}
}
