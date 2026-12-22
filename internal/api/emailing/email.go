package emailing

import (
	"net/http"

	"cwcloud-api/internal/adapters/emails"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/tracker"
	"cwcloud-api/internal/web"
)

// sendFor sends the email of the payload, counted on the caller, who is its default
// sender.
func sendFor(c *web.Ctx, name, source string) web.Response {
	ctx := c.Context()
	if emails.Default().IsDisabled(ctx) {
		return web.JSON(http.StatusMethodNotAllowed, py.Obj{{K: "status", V: "ko"}, {K: "i18n_code", V: "disabled_email_service"}, {K: "cid", V: c.CID()}})
	}
	email, sender := c.Payload(), py.Val(c.User.Email)
	if py.IsEmpty(email["from"]) {
		email["from"] = sender
	}
	logger.Infof(ctx, "[%s] from = %s, user = %s", name, py.Str(email), sender)
	tracker.Log(ctx, c.R, name, sender)

	send := emails.Default().Send
	if py.IsTrue(email["templated"]) {
		send = mail.SendTemplated
	}
	return web.OK(mail.SendAndCount(ctx, c.User, email, source, send))
}

func sendAPIEmail(c *web.Ctx) web.Response {
	return sendFor(c, "api_email", mail.SourceEmailAPI)
}

func sendAdminEmail(c *web.Ctx) web.Response {
	return sendFor(c, "api_admin_email", mail.SourceAdminEmailAPI)
}
