package support

import (
	"net/http"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/support"
	"cwcloud-api/internal/web"
)

func getAllSupportTickets(c *web.Ctx) web.Response {
	tickets, err := db.List[models.SupportTicket](c.Context(), "")
	return ticketsAnswer(c, tickets, err)
}

func adminSupportAddTicket(c *web.Ctx) web.Response {
	ctx := c.Context()
	email := py.AsStr(c.Payload()["email"])
	user, err := web.UserByEmail(ctx, email)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return c.KO(http.StatusNotFound, "user not found", "user_not_found")
	}
	t := ticketPayload(c.Payload())
	if !isSeverity(*t.Severity) {
		return c.KO(http.StatusBadRequest, "severity needs to be low, medium or high", "invalid_severity")
	}
	t.UserID = &user.ID
	if err := support.Open(ctx, t, email); err != nil {
		return c.Err(err)
	}
	logger.Infof(ctx, "[Support] :ticket: the admin %s opened the support ticket #%d for %s (%s severity, product %s): %s", py.Str(c.User.Email), t.ID, py.Str(user.Email), *t.Severity, *t.SelectedProduct, support.Title(t.Subject))
	return createdTicket(c, t)
}

// adminTicket is the ticket of the path.
func adminTicket(c *web.Ctx, invalid, missing string) (*models.SupportTicket, *web.Response) {
	id, ok := numericID(c.Str("ticket_id"))
	if !ok {
		return nil, py.Ptr(c.KO(http.StatusBadRequest, "Invalid ticket id", invalid))
	}
	t, err := anyTicket(c, id)
	if err != nil {
		return nil, py.Ptr(web.Fail(err))
	}
	if t == nil {
		return nil, py.Ptr(c.KO(http.StatusNotFound, "ticket not found", missing))
	}
	return t, nil
}

func adminSupportGetSupportTicketById(c *web.Ctx) web.Response {
	t, refused := adminTicket(c, "invalid_ticket_id", "ticket_not_found")
	if refused != nil {
		return *refused
	}
	return conversation(c, t)
}

// adminSupportTicketIssue answers the page of the GitLab issue, opened again when missing.
func adminSupportTicketIssue(c *web.Ctx) web.Response {
	t, refused := adminTicket(c, "invalid_ticket_id", "ticket_not_found")
	if refused != nil {
		return *refused
	}
	url, created, err := support.Issue(c.Context(), t)
	if err != nil {
		return c.Err(err)
	}
	return web.OK(py.Dict{"status": "ok", "url": url, "gitlab_issue_id": t.GitlabIssueID, "created": created})
}

func removeSupportTicketById(c *web.Ctx) web.Response {
	ctx := c.Context()
	t, refused := adminTicket(c, "invalid_ticket_id", "")
	if refused != nil {
		return *refused
	}
	if err := gitlab.CloseIssue(ctx, t.GitlabIssueID); err != nil {
		return c.Err(err)
	}
	if _, err := db.Delete[models.SupportTicket](ctx, "WHERE id = $1", t.ID); err != nil {
		return web.Fail(err)
	}
	if _, err := db.Delete[models.SupportTicketLog](ctx, "WHERE ticket_id = $1", t.ID); err != nil {
		return web.Fail(err)
	}
	logger.Infof(ctx, "[Support] :wastebasket: the admin %s deleted the support ticket #%d: %s", py.Str(c.User.Email), t.ID, support.Title(t.Subject))
	return web.OK(py.Dict{"status": "ok", "message": "ticket successfully deleted", "i18n_code": "ticket_deleted_successfully"})
}

// adminSupportReplySupportTicketById changes the status of a ticket, and mails the
// message to the customer when there's one.
func adminSupportReplySupportTicketById(c *web.Ctx) web.Response {
	ctx, admin := c.Context(), py.Str(c.User.Email)
	t, refused := adminTicket(c, "invalid_numeric_id", "")
	if refused != nil {
		return *refused
	}
	status := c.Payload()["status"]
	kept := py.IsEmpty(status)
	if kept {
		// a reply without a status leaves the ticket as it is
		status = py.Deref(t.Status)
	}
	var err error
	switch {
	case kept:
	case status == "closed":
		err = gitlab.CloseIssue(ctx, t.GitlabIssueID)
	case py.Val(t.Status) == "closed":
		err = gitlab.ReopenIssue(ctx, t.GitlabIssueID)
	}
	if err != nil {
		return c.Err(err)
	}
	if err := setTicket(ctx, t.ID, py.Dict{"status": status}); err != nil {
		return web.Fail(err)
	}
	if previous := py.Deref(t.Status); previous != status {
		logger.Infof(ctx, "[Support] :arrows_counterclockwise: the admin %s changed the status of the support ticket #%d (%s -> %s): %s", admin, t.ID, py.Str(previous), py.Str(status), support.Title(t.Subject))
	}
	message := py.AsStr(c.Payload()["message"])
	if py.IsEmpty(message) {
		return web.OK(py.Dict{"status": "ok", "message": "successfully updated ticket status", "i18n_code": "ticket_status_updated_successfully"})
	}

	reply := newReply(c, t, true)
	if err := db.Insert(ctx, reply); err != nil {
		return web.Fail(err)
	}
	if err := gitlab.AddIssueComment(ctx, t.GitlabIssueID, py.Val(c.User.Email), message); err != nil {
		return c.Err(err)
	}
	if t.UserID != nil {
		customer, err := web.UserByID(ctx, *t.UserID)
		if err != nil {
			return web.Fail(err)
		}
		if customer != nil {
			mail.ReplyToCustomer(ctx, py.Val(customer.Email), py.Val(t.Subject), message)
			logger.Infof(ctx, "[Support] :speech_balloon: the admin %s replied to the support ticket #%d of %s: %s", admin, t.ID, py.Str(customer.Email), support.Title(t.Subject))
		}
	}
	d, err := replyView(ctx, reply, map[int64]any{})
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Dict{"reply": d})
}

func adminSupportDeleteReplySupportTicketById(c *web.Ctx) web.Response { return byAdmin.deleteReply(c) }
func adminSupportUpdateReplySupportTicketById(c *web.Ctx) web.Response { return byAdmin.updateReply(c) }
func adminSupportUpdateSupportTicketById(c *web.Ctx) web.Response      { return byAdmin.updateTicket(c) }
