// Package ai answers the endpoints of the AI API, which only exists in the enterprise
// edition: the clients shared by the two editions get a 405.
package ai

import (
	"net/http"

	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countAdapter          = obs.NewCounter("ai_adapter_api", "CWAI Model API counter")
	countPrompt           = obs.NewCounter("ai_prompt_api", "CWAI Prompt API counter")
	countAdminAdapter     = obs.NewCounter("admin_ai_adapter_api", "Admin CWAI Adapter API counter")
	countAdminPromptUsage = obs.NewCounter("admin_prompt_usage_api", "Admin Prompt Usage API counter")
)

// the code is spelled this way in the clients
func cwaiNotImplemented(c *web.Ctx) web.Response {
	return c.KO(http.StatusMethodNotAllowed, "Cwai not implemented", "cwai_not_implemened")
}

func notImplemented(c *web.Ctx) web.Response {
	return c.KO(http.StatusMethodNotAllowed, "Not Implemented", "not_implemented")
}

// Routes are the endpoints of the package. Their parameters are described in
// internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{
		{Method: "GET", Path: "/ai/adapters", Guards: []web.Guard{web.Active}, Span: "ai-adapters", Counter: countAdapter, Action: "all", Handler: cwaiNotImplemented},
		{Method: "POST", Path: "/ai/adapters", Guards: []web.Guard{web.Active}, Span: "ai-adapters", Counter: countAdapter, Handler: cwaiNotImplemented},
		{Method: "PUT", Path: "/ai/adapters/{adapter_id}", Guards: []web.Guard{web.Active}, Span: "ai-adapters", Counter: countAdapter, Handler: cwaiNotImplemented},
		{Method: "DELETE", Path: "/ai/adapters/{adapter_id}", Guards: []web.Guard{web.Active}, Span: "ai-adapters", Counter: countAdapter, Handler: cwaiNotImplemented},
		{Method: "GET", Path: "/ai/adapters/external", Guards: []web.Guard{web.Active}, Span: "ai-adapters", Counter: countAdapter, Handler: cwaiNotImplemented},
		{Method: "GET", Path: "/ai/adapters/{adapter_id}", Guards: []web.Guard{web.Active}, Span: "ai-adapters", Counter: countAdapter, Handler: cwaiNotImplemented},

		{Method: "POST", Path: "/ai/prompt", Guards: []web.Guard{web.Active}, Span: "ai-prompt", Counter: countPrompt, Handler: cwaiNotImplemented},

		{Method: "GET", Path: "/admin/ai/adapters", Guards: []web.Guard{web.Admin}, Span: "admin-ai-adapters", Counter: countAdminAdapter, Action: "all", Handler: cwaiNotImplemented},
		{Method: "GET", Path: "/admin/ai/adapters/{adapter_id}", Guards: []web.Guard{web.Admin}, Span: "admin-ai-adapters", Counter: countAdminAdapter, Handler: cwaiNotImplemented},
		{Method: "POST", Path: "/admin/ai/adapters", Guards: []web.Guard{web.Admin}, Span: "admin-ai-adapters", Counter: countAdminAdapter, Handler: cwaiNotImplemented},
		{Method: "PUT", Path: "/admin/ai/adapters/{adapter_id}", Guards: []web.Guard{web.Admin}, Span: "admin-ai-adapters", Counter: countAdminAdapter, Handler: cwaiNotImplemented},
		{Method: "DELETE", Path: "/admin/ai/adapters/{adapter_id}", Guards: []web.Guard{web.Admin}, Span: "admin-ai-adapters", Counter: countAdminAdapter, Handler: cwaiNotImplemented},

		{Method: "GET", Path: "/admin/ai/prompt/usage/all", Guards: []web.Guard{web.Admin}, Span: "admin-prompt-usage", Counter: countAdminPromptUsage, Handler: notImplemented},
		{Method: "GET", Path: "/admin/ai/prompt/usage/user/{user_id}", Guards: []web.Guard{web.Admin}, Span: "admin-prompt-usage", Counter: countAdminPromptUsage, Handler: notImplemented},
		{Method: "GET", Path: "/admin/ai/prompt/usage/summary", Guards: []web.Guard{web.Admin}, Span: "admin-prompt-usage", Counter: countAdminPromptUsage, Handler: notImplemented},
	}
}
