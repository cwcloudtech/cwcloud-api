package emailing

import (
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countEmail            = obs.NewCounter("email_api", "Email API counter")
	countTracker          = obs.NewCounter("tracker_api", "Tracker API counter")
	countContactForm      = obs.NewCounter("contact_form_api", "Contact form API counter")
	countContactRequest   = obs.NewCounter("contact_request", "Contact requests API counter")
	countContact          = obs.NewCounter("contact_api", "Contact API counter")
	countAdminContactForm = obs.NewCounter("admin_contact_form_api", "Admin Contact Form API counter")
	countAdmEmail         = obs.NewCounter("adm_email_api", "Admin email API counter")
)

// Routes are the endpoints of the package. Their parameters and payloads are described
// in internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{
		{Method: "POST", Path: "/email", Guards: []web.Guard{web.Active, web.EmailAPI}, Span: "email", Counter: countEmail, Handler: sendAPIEmail},

		{Method: "GET", Path: "/tracker/{format}/{website}", Span: "tracker", Counter: countTracker, Handler: track},

		{Method: "GET", Path: "/contactform/all", Guards: []web.Guard{web.EmailAPI}, Span: "contact-form", Counter: countContactForm, Handler: getAllContactForms},
		{Method: "GET", Path: "/contactform/{contact_form_id}", Guards: []web.Guard{web.EmailAPI}, Span: "contact-form", Counter: countContactForm, Handler: getContactForm},
		{Method: "POST", Path: "/contactform", Guards: []web.Guard{web.EmailAPI}, Span: "contact-form", Counter: countContactForm, Handler: createContactForm},
		{Method: "PUT", Path: "/contactform/{contact_form_id}", Guards: []web.Guard{web.EmailAPI}, Span: "contact-form", Counter: countContactForm, Handler: updateContactForm},
		{Method: "DELETE", Path: "/contactform/{contact_form_id}", Guards: []web.Guard{web.EmailAPI}, Span: "contact-form", Counter: countContactForm, Handler: deleteContactForm},

		{Method: "POST", Path: "/contactreq", Span: "contact-request", Counter: countContactRequest, Handler: contactRequest},

		{Method: "POST", Path: "/contact", Span: "contact", Counter: countContact, Handler: contact},

		{Method: "GET", Path: "/admin/contactform/all", Guards: []web.Guard{web.Admin}, Span: "admin-contact-form", Counter: countAdminContactForm, Handler: adminGetContactForms},
		{Method: "GET", Path: "/admin/contactform/{contact_form_id}", Guards: []web.Guard{web.Admin}, Span: "admin-contact-form", Counter: countAdminContactForm, Handler: adminGetContactForm},
		{Method: "POST", Path: "/admin/contactform", Guards: []web.Guard{web.Admin}, Span: "admin-contact-form", Counter: countAdminContactForm, Handler: adminCreateContactForm},
		{Method: "PUT", Path: "/admin/contactform/{contact_form_id}", Guards: []web.Guard{web.Admin}, Span: "admin-contact-form", Counter: countAdminContactForm, Handler: adminUpdateContactForm},
		{Method: "DELETE", Path: "/admin/contactform/{contact_form_id}", Guards: []web.Guard{web.Admin}, Span: "admin-contact-form", Counter: countAdminContactForm, Handler: adminDeleteContactForm},

		{Method: "POST", Path: "/admin/email", Guards: []web.Guard{web.Admin}, Span: "adm-email", Counter: countAdmEmail, Handler: sendAdminEmail},
	}
}
