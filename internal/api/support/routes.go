package support

import (
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countSupport    = obs.NewCounter("support_api", "Support API counter")
	countAdmSupport = obs.NewCounter("adm_support_api", "Admin support API counter")
)

// Routes are the endpoints of the package. Their parameters and payloads are described
// in internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{

		{Method: "GET", Path: "/support", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Action: "all", Handler: getTickets},
		{Method: "GET", Path: "/support/{ticket_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: supportGetSupportTicketById},
		{Method: "POST", Path: "/support", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: supportAddTicket},
		{Method: "POST", Path: "/support/{ticket_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, CountMethod: "get", Action: "reply", Handler: supportReplySupportTicketById},
		{Method: "PATCH", Path: "/support/{ticket_id}/reply/{reply_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: supportUpdateReplySupportTicketById},
		{Method: "DELETE", Path: "/support/{ticket_id}/reply/{reply_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: supportDeleteReplySupportTicketById},
		{Method: "PATCH", Path: "/support/{ticket_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: supportUpdateSupportTicketById},
		{Method: "POST", Path: "/support/auto-close", Shadowed: true, Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Action: "autoclose"},
		{Method: "POST", Path: "/support/attach-file/{ticket_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: attachFileToTicket},
		{Method: "GET", Path: "/support/attach-file/{ticket_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: downloadFilesFromTicket},
		{Method: "DELETE", Path: "/support/attach-file/{ticket_id}", Guards: []web.Guard{web.Active}, Span: "support", Counter: countSupport, Handler: deleteFilesFromTicket},

		{Method: "GET", Path: "/admin/support", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Action: "all", Handler: getAllSupportTickets},
		{Method: "GET", Path: "/admin/support/{ticket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Handler: adminSupportGetSupportTicketById},
		{Method: "POST", Path: "/admin/support", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Handler: adminSupportAddTicket},
		{Method: "POST", Path: "/admin/support/{ticket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Action: "reply", Handler: adminSupportReplySupportTicketById},
		{Method: "POST", Path: "/admin/support/{ticket_id}/issue", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Action: "issue", Handler: adminSupportTicketIssue},
		{Method: "DELETE", Path: "/admin/support/{ticket_id}/reply/{reply_id}", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Handler: adminSupportDeleteReplySupportTicketById},
		{Method: "PATCH", Path: "/admin/support/{ticket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Handler: adminSupportUpdateSupportTicketById},
		{Method: "PATCH", Path: "/admin/support/{ticket_id}/reply/{reply_id}", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Handler: adminSupportUpdateReplySupportTicketById},
		{Method: "DELETE", Path: "/admin/support/{ticket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Handler: removeSupportTicketById},
		{Method: "DELETE", Path: "/admin/support/attach-file/{ticket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-support", Counter: countAdmSupport, Handler: unattachFileFromTicket},
	}
}
