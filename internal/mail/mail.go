// Package mail composes and sends the emails of the platform, checks the messages of
// the contact forms against spam and counts the emails sent by the users.
package mail

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"cwcloud-api/internal/adapters/cache"
	"cwcloud-api/internal/adapters/emails"
	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

// Every function sending an email returns the answer of the adapter (emails.Adapter),
// an empty Dict when the emails are disabled.

var (
	contactFormTTL = py.EnvInt("TTL_CONTACT_FORM", 30)
	copyrightName  = py.Env("CONTACT_COPYRIGHT_NAME_FOOTER", "CWCloud")
	footerLogo     = py.Env("CONTACT_FOOTER_LOGO", "https://assets.cwcloud.tech/assets/logos/cwcloud-gold.png")
)

// render renders a template of the emails. One which can't be is a packaging error: the
// email isn't sent.
func render(ctx context.Context, name string, vars py.Dict) (string, py.Dict) {
	vars["currentYear"] = time.Now().Year()
	content, err := jinja.RenderFile(name, vars)
	if err != nil {
		logger.Errorf(ctx, "[mail] the template %s can't be rendered: %v", name, err)
		return "", py.Dict{"status": "ko", "i18n_code": "third_part_email_error", "http_code": http.StatusInternalServerError,
			"error": "the email could not be composed", "cid": cid.Get(ctx)}
	}
	return content, nil
}

// platform sends a template from the default expeditor.
func platform(ctx context.Context, to, subject, name string, vars py.Dict) py.Dict {
	if emails.Default().IsDisabled(ctx) {
		return py.Dict{}
	}
	content, failure := render(ctx, name, vars)
	if failure != nil {
		return failure
	}
	link := ""
	if v, ok := vars["activateLink"]; ok {
		label := "content"
		if name == "forget_password_mail.j2" {
			label = "link"
		}
		link = ", " + label + " = " + py.Str(v)
	}
	logger.Infof(ctx, "[send_email] Send from = %s, to = %s%s", emails.Expeditor, to, link)
	return emails.Default().Send(ctx, py.Dict{"from": emails.Expeditor, "to": to, "content": content, "subject": subject})
}

func withFooter(vars py.Dict) py.Dict {
	vars["copyrigth_name_footer"], vars["contact_footer_logo"] = copyrightName, footerLogo
	return vars
}

// Confirmation sends the activation link of an account.
func Confirmation(ctx context.Context, to, link, subject string) py.Dict {
	logger.Infof(ctx, "[send_confirmation_email] activateLink = %s", link)
	return platform(ctx, to, subject, "confirmation_mail.j2", withFooter(py.Dict{"activateLink": link}))
}

// DeviceConfirmation sends the activation link of a device.
func DeviceConfirmation(ctx context.Context, to, link, subject string) py.Dict {
	logger.Infof(ctx, "[send_device_confirmation_email] activateLink = %s", link)
	return platform(ctx, to, subject, "iot/device_confirmation_mail.j2", withFooter(py.Dict{"activateLink": link}))
}

// UserAndDeviceConfirmation also sends the generated password of a new account.
func UserAndDeviceConfirmation(ctx context.Context, to, password, link, subject string) py.Dict {
	logger.Infof(ctx, "[send_user_and_device_confirmation_email] activateLink = %s", link)
	return platform(ctx, to, subject, "iot/user_and_device_confirmation_mail.j2", py.Dict{"email": to, "password": password, "activateLink": link})
}

// ConfirmationWithoutLink sends the generated password of an account.
func ConfirmationWithoutLink(ctx context.Context, to, password, subject string) py.Dict {
	// never the password in the logs
	logger.Infof(ctx, "[send_user_confirmation_email_without_activation_link] to = %s", to)
	return platform(ctx, to, subject, "confirmation_mail_without_activation_link.j2", py.Dict{"password": password})
}

// ForgetPassword sends the link which resets the password.
func ForgetPassword(ctx context.Context, to, link, subject string) py.Dict {
	logger.Infof(ctx, "[send_forget_password_email] activateLink = %s", link)
	return platform(ctx, to, subject, "forget_password_mail.j2", withFooter(py.Dict{"activateLink": link}))
}

// Send sends a text in the layout of the platform.
func Send(ctx context.Context, to, body, subject string) py.Dict {
	return SendTemplated(ctx, py.Dict{"from": emails.Expeditor, "to": to, "content": body, "subject": subject})
}

// SendTemplated puts the content of the email (see emails.Adapter) in the layout.
func SendTemplated(ctx context.Context, email py.Dict) py.Dict {
	if emails.Default().IsDisabled(ctx) {
		return py.Dict{}
	}
	content, failure := render(ctx, "email.j2", py.Dict{"body": email["content"], "title": email["subject"]})
	if failure != nil {
		return failure
	}
	templated := py.Dict{}
	for k, v := range email {
		templated[k] = v
	}
	templated["content"] = content
	return emails.Default().Send(ctx, templated)
}

// Contact sends a message of the contact page.
func Contact(ctx context.Context, from, to string, body py.Dict, subject string) py.Dict {
	return ContactForm(ctx, emails.Expeditor, from, to, body, subject, copyrightName, footerLogo)
}

// ContactForm sends a message of a contact form, unless it's a spam or too frequent.
// The body has the message and host keys, and optionally name, firstname, phone, form_id
// and form_name.
func ContactForm(ctx context.Context, from, replyTo, to string, body py.Dict, subject, copyright, logo string) py.Dict {
	if emails.Default().IsDisabled(ctx) {
		return py.Dict{"status": "ok", "disabled": true, "response": "Email third part is disabled"}
	}

	host, message := py.Str(body["host"]), py.Str(body["message"])
	key := "cf_" + host
	if py.IsNotEmptyKey(body, "form_id") {
		key = fmt.Sprintf("cf_%s_%s", py.Str(body["form_id"]), host)
	}
	refuse := func(status int, code, reason string) py.Dict {
		return py.Dict{"status": "ko", "i18n_code": code, "http_code": status, "error": reason, "cid": cid.Get(ctx)}
	}
	// a cache which is down doesn't prevent anyone from writing to us
	remember := func() {
		if err := cache.Default().Put(ctx, key, host, time.Duration(contactFormTTL)*time.Second); err != nil {
			logger.Warnf(ctx, "[send_contact_form_request] the rate limit can't be saved: %v", err)
		}
	}
	recent, err := cache.Default().Get(ctx, key)
	if err != nil {
		logger.Warnf(ctx, "[send_contact_form_request] the rate limit can't be read: %v", err)
	}
	if py.IsNotEmpty(recent) {
		logger.Warnf(ctx, "[send_contact_form_request] Sender exceed rate limiting (max = %d seconds): from = %s, host = %s, to = %s, content = %s", contactFormTTL, from, host, to, py.Str(body))
		remember()
		return refuse(http.StatusTooManyRequests, "cf_rate_limiting", fmt.Sprintf("You exceed the rate limiting, retry in %d seconds", contactFormTTL))
	}
	if ok, code := CheckMessage(message); !ok {
		logger.Warnf(ctx, "[send_contact_form_request] Content looks like spam: from = %s, host = %s, to = %s, content = %s", from, host, to, py.Str(body))
		remember()
		return refuse(http.StatusBadRequest, code, "Body is detected as spam")
	}

	var html strings.Builder
	item := func(label, value string) { html.WriteString("<li><b>" + label + ":</b> " + value + "</li>") }
	html.WriteString("This email is from the following expeditor:<ul>")
	item("Email", from)
	for _, o := range [][2]string{{"First name", "firstname"}, {"Name", "name"}, {"Phone", "phone"}} {
		if py.IsNotEmptyKey(body, o[1]) {
			item(o[0], py.Str(body[o[1]]))
		}
	}
	item("Host", host)
	item("Api env", config.APIURL())
	if py.IsNotEmptyKey(body, "form_id") && py.IsNotEmptyKey(body, "form_name") {
		item("Form", py.Str(body["form_id"])+" / "+py.Str(body["form_name"]))
	}
	item("Object", subject)
	html.WriteString("</ul><br /><hr />" + MessageHTML(message))

	content, failure := render(ctx, "email.j2", py.Dict{"body": html.String(), "title": subject, "copyrigth_name_footer": copyright, "contact_footer_logo": logo})
	if failure != nil {
		return failure
	}
	logger.Infof(ctx, "[send_contact_form_request] Send from = %s, to = %s, reply_to = %s, subject = %s, content = %s", from, to, replyTo, subject, py.Str(body))
	remember()
	return emails.Default().Send(ctx, py.Dict{"from": from, "replyto": replyTo, "to": to, "content": content, "subject": "CWCloud's contact form: " + subject})
}

// MessageHTML is the HTML of a message: as it is, or rendered from Markdown.
func MessageHTML(message string) string {
	if isHTML(message) {
		return message
	}
	return MarkdownToHTML(message)
}

// CreateInstance sends the access of a new instance.
func CreateInstance(ctx context.Context, to, repoURL, instance string, environment py.Dict, password, dnsZone string) py.Dict {
	if emails.Default().IsDisabled(ctx) {
		return py.Dict{}
	}
	return Send(ctx, to, fmt.Sprintf("Cloud instance information: <ul><li>Environment: %s</li><li>Instance name: %s</li><li>Instance domain: https://%s.%s.%s</li>"+
		"<li>Access password: %s</li><li>GitLab repository URL: %s</li></ul>",
		py.Str(environment["name"]), instance, instance, py.Str(environment["path"]), dnsZone, password, repoURL), "New Cloud instance access information")
}

// ReplyToCustomer sends the answer to a support ticket.
func ReplyToCustomer(ctx context.Context, to, subject, message string) py.Dict {
	if emails.Default().IsDisabled(ctx) {
		return py.Dict{}
	}
	subject = "Re: " + subject
	return Send(ctx, to, fmt.Sprintf("You have a new reply to your support ticket: <ul><li>Subject: %s</li><li>Message: %s</li></ul>", subject, message), subject)
}
