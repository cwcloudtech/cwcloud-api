package emailing

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"cwcloud-api/internal/adapters/emails"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/tracker"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

var contactReceiver = py.Env("RECEIVER_CONTACTS_EMAIL", emails.Expeditor)

// checkMessage refuses an incomplete message or an invalid sender.
func checkMessage(c *web.Ctx) *web.Response {
	p := c.Payload()
	var r web.Response
	switch {
	case py.IsEmpty(p["email"]) || py.IsEmpty(p["subject"]) || py.IsEmpty(p["message"]):
		r = c.KO(http.StatusBadRequest, "missing informations", "missing_info")
	case !util.IsEmail(p["email"]):
		r = c.KO(http.StatusBadRequest, "Invalid email", "invalid_email")
	default:
		return nil
	}
	return &r
}

func contactAnswer(result py.Dict) web.Response {
	if py.IsTrue(result["status"]) {
		return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "message", V: "successfully sent contact email"}})
	}
	status, ok := py.Int(result["http_code"])
	if !ok {
		status = http.StatusInternalServerError
	}
	return web.JSON(int(status), py.Obj{{K: "status", V: "ko"}, {K: "error", V: result["error"]}, {K: "i18n_code", V: result["i18n_code"]}, {K: "cid", V: result["cid"]}})
}

// contact is the contact page of the platform.
func contact(c *web.Ctx) web.Response {
	if r := checkMessage(c); r != nil {
		return *r
	}
	p := c.Payload()
	return contactAnswer(mail.Contact(c.Context(), py.AsStr(p["email"]), contactReceiver, py.Dict{"message": p["message"], "host": tracker.ClientHost(c.R)}, py.AsStr(p["subject"])))
}

// contactRequest is a message sent through the contact form of an user, by anyone.
func contactRequest(c *web.Ctx) web.Response {
	ctx, p := c.Context(), c.Payload()
	form, err := db.First[models.ContactForm](ctx, "WHERE id = $1", p["id"])
	if err != nil {
		return c.Err(err)
	}
	if form == nil {
		return formNotFound(c)
	}
	if r := checkMessage(c); r != nil {
		return *r
	}
	host := tracker.ClientHost(c.R)
	if slices.Contains(strings.Split(py.Val(form.TrustedIps), ";"), host) && py.IsNotEmpty(form.TrustedIps) {
		trusted := host
		if v := c.R.Header.Values("X-Client-IP"); len(v) > 0 {
			host = v[0]
		}
		logger.Infof(ctx, "[api_contact_request][send_email] contact request sent from a trusted host %s with client %s", trusted, host)
	}
	body := py.Dict{"message": p["message"], "host": host, "name": p["name"], "firstname": p["firstname"], "phone": p["phone"], "form_id": py.Str(form.ID), "form_name": form.Name}

	// counted on the owner of the form, the sender being anonymous
	owner, err := web.UserByID(ctx, form.UserID)
	if err != nil {
		return c.Err(err)
	}
	if owner == nil {
		return formNotFound(c)
	}
	sender, subject := py.AsStr(p["email"]), py.AsStr(p["subject"])
	result := mail.SendAndCount(ctx, owner, py.Dict{"to": form.MailTo}, mail.SourceContactForm, func(ctx context.Context, _ py.Dict) py.Dict {
		return mail.ContactForm(ctx, form.MailFrom, sender, form.MailTo, body, subject, py.Val(form.CopyrightName), py.Val(form.LogoURL))
	})
	// the ticket only once the email is really sent: never for a spam, a rate limited
	// sender, a failed sending or when the emails are disabled
	if form.SupportTicket && mail.IsSent(result) && mail.OpenContactFormTicket != nil {
		mail.OpenContactFormTicket(ctx, form, sender, subject, body)
	}
	return contactAnswer(result)
}

// The contact forms of an user (owner), or of everyone for the administrators (nil).

func formNotFound(c *web.Ctx) web.Response {
	return c.KO(http.StatusNotFound, "Contact form not found", "contact_form_not_found")
}

func listForms(c *web.Ctx, where string, args ...any) web.Response {
	forms, err := db.List[models.ContactForm](c.Context(), where, args...)
	if err != nil {
		return c.Err(err)
	}
	out := make([]any, len(forms))
	for i, f := range forms {
		out[i] = models.Columns(f)
	}
	return web.OK(out)
}

// findForm is nil for an unknown form, or one of somebody else.
func findForm(c *web.Ctx, owner *int64) (*models.ContactForm, error) {
	id := c.Str("contact_form_id")
	if !py.IsUUID(id) {
		return nil, nil
	}
	return db.First[models.ContactForm](c.Context(), "WHERE id = $1 AND (CAST($2 AS int) IS NULL OR user_id = CAST($2 AS int))", id, owner)
}

func optional(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func createForm(c *web.Ctx, owner int64) web.Response {
	p, today := c.Payload(), time.Now().Format("2006-01-02")
	hash, name := util.HashedName(py.AsStr(p["name"]))
	form := &models.ContactForm{
		UserID: owner, Name: name, Hash: &hash, MailFrom: py.AsStr(p["mail_from"]), MailTo: py.AsStr(p["mail_to"]),
		CopyrightName: optional(p["copyright_name"]), LogoURL: optional(p["logo_url"]), TrustedIps: optional(p["trusted_ips"]),
		SupportTicket: p["support_ticket"] == true, CreatedAt: &today, UpdatedAt: &today,
	}
	if err := db.Insert(c.Context(), form); err != nil {
		return c.Err(err)
	}
	return web.JSON(http.StatusCreated, py.Obj{{K: "status", V: "ok"}, {K: "message", V: "Contact form successfully created"}, {K: "id", V: form.ID}, {K: "i18n_code", V: "contact_form_created"}})
}

func formDone(c *web.Ctx, action string) web.Response {
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "message", V: "Contact form successfully " + action}, {K: "id", V: c.Str("contact_form_id")}, {K: "i18n_code", V: "contact_form_" + action}})
}

// updateForm also changes, for an administrator, the owner and the support ticket when
// they're given.
func updateForm(c *web.Ctx, owner *int64) web.Response {
	ctx, p := c.Context(), c.Payload()
	form, err := findForm(c, owner)
	if err != nil {
		return c.Err(err)
	}
	if form == nil {
		return formNotFound(c)
	}
	set := py.Dict{
		"name": py.AsStr(p["name"]) + "-" + py.Str(form.Hash), "mail_from": p["mail_from"], "mail_to": p["mail_to"],
		"copyright_name": p["copyright_name"], "logo_url": p["logo_url"], "trusted_ips": p["trusted_ips"],
	}
	if owner == nil {
		if id, ok := p["user_id"].(int64); ok && id != form.UserID {
			u, err := web.UserByID(ctx, id)
			if err != nil {
				return c.Err(err)
			}
			if u == nil {
				return c.KO(http.StatusNotFound, "user not found", "user_not_found")
			}
			set["user_id"] = id
		}
		if v, ok := p["support_ticket"].(bool); ok {
			set["support_ticket"] = v
		}
	}
	if _, err := db.Update[models.ContactForm](ctx, set, "WHERE id = $1", form.ID); err != nil {
		return c.Err(err)
	}
	return formDone(c, "updated")
}

func deleteForm(c *web.Ctx, owner *int64) web.Response {
	form, err := findForm(c, owner)
	if err != nil {
		return c.Err(err)
	}
	if form == nil {
		return formNotFound(c)
	}
	if _, err := db.Delete[models.ContactForm](c.Context(), "WHERE id = $1", form.ID); err != nil {
		return c.Err(err)
	}
	return formDone(c, "deleted")
}

func getAllContactForms(c *web.Ctx) web.Response {
	return listForms(c, "WHERE user_id = $1", c.User.ID)
}

func getContactForm(c *web.Ctx) web.Response {
	form, err := findForm(c, &c.User.ID)
	if err != nil {
		return c.Err(err)
	}
	if form == nil {
		return formNotFound(c)
	}
	return web.Entity(form)
}

func createContactForm(c *web.Ctx) web.Response { return createForm(c, c.User.ID) }

func updateContactForm(c *web.Ctx) web.Response { return updateForm(c, &c.User.ID) }

func deleteContactForm(c *web.Ctx) web.Response { return deleteForm(c, &c.User.ID) }

func adminGetContactForms(c *web.Ctx) web.Response { return listForms(c, "") }

// adminGetContactForm answers null for an unknown form.
func adminGetContactForm(c *web.Ctx) web.Response {
	form, err := findForm(c, nil)
	if err != nil {
		return c.Err(err)
	}
	if form == nil {
		return web.OK(nil)
	}
	return web.Entity(form)
}

func adminCreateContactForm(c *web.Ctx) web.Response {
	id, _ := c.Payload()["user_id"].(int64)
	u, err := web.UserByID(c.Context(), id)
	if err != nil {
		return c.Err(err)
	}
	if u == nil {
		return c.KO(http.StatusNotFound, "user not found", "user_not_found")
	}
	return createForm(c, id)
}

func adminUpdateContactForm(c *web.Ctx) web.Response { return updateForm(c, nil) }

func adminDeleteContactForm(c *web.Ctx) web.Response { return deleteForm(c, nil) }
