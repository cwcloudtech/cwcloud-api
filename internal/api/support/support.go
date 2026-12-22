package support

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/support"
	"cwcloud-api/internal/web"
)

// numericID reads an id of the path. One which is too big for the column is 0, which
// isn't the id of anything.
func numericID(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, py.IsNumeric(s) && !strings.Contains(s, ".")
	}
	if n < 0 {
		return 0, false
	}
	if n > math.MaxInt32 {
		return 0, true
	}
	return n, true
}

// spaced is an error of the support API: some of its keys have always ended with a
// space, and its clients read them.
func spaced(c *web.Ctx, status int, message, code string) web.Response {
	body := py.Obj{{K: "status", V: "ko"}, {K: "error ", V: message}}
	if code != "" {
		body = append(body, py.KV{K: "i18n_code ", V: code})
	}
	return web.JSON(status, append(body, py.KV{K: "cid", V: c.CID()}))
}

func isSeverity(s string) bool { return s == "low" || s == "medium" || s == "high" }

// ticketFailure is the answer of an unexpected error while changing a ticket. The cause
// only goes to the logs.
func ticketFailure(c *web.Ctx, err error, message, code string) web.Response {
	logger.Errorf(c.Context(), "[Support] %s: %v", message, err)
	body := web.KO(c.Context(), message, code)
	return web.JSON(http.StatusInternalServerError, append(body, py.KV{K: "message", V: "Internal server error"}))
}

// userTicket is a ticket of the caller, nil when there's none.
func userTicket(c *web.Ctx, id int64) (*models.SupportTicket, error) {
	return db.First[models.SupportTicket](c.Context(), "WHERE user_id = $1 AND id = $2", c.User.ID, id)
}

func anyTicket(c *web.Ctx, id int64) (*models.SupportTicket, error) {
	return db.First[models.SupportTicket](c.Context(), "WHERE id = $1", id)
}

// person is the author of a ticket or of a reply, without the hash of the password.
func person(ctx context.Context, id *int64) (any, error) {
	if id == nil {
		return nil, nil
	}
	u, err := web.UserByID(ctx, *id)
	if err != nil || u == nil {
		return nil, err
	}
	d, err := db.Alchemy(ctx, u)
	delete(d, "password")
	return d, err
}

// attachmentsOf are the attachments of a ticket with what the conversation needs to
// show each of them as a message: its type (an image is previewed), its date and who
// sent it.
func attachmentsOf(c *web.Ctx, ticketID int64) ([]any, error) {
	ctx := c.Context()
	attachments, err := db.List[models.SupportTicketAttachment](ctx, "WHERE support_ticket_id = $1 ORDER BY id", ticketID)
	if err != nil {
		return nil, err
	}
	uploaders, out := map[int64]any{}, []any{}
	for _, a := range attachments {
		var uploader any
		if a.UserID != nil {
			known := false
			if uploader, known = uploaders[*a.UserID]; !known {
				u, err := web.UserByID(ctx, *a.UserID)
				if err != nil {
					return nil, err
				}
				if u != nil {
					uploader = py.Dict{"id": u.ID, "email": u.Email, "is_admin": py.Val(u.IsAdmin)}
				}
				uploaders[*a.UserID] = uploader
			}
		}
		out = append(out, py.Dict{
			"id": a.ID, "name": a.Name, "mime_type": a.MimeType, "created_at": a.CreatedAt, "user": uploader,
			"has_rights": py.Val(c.User.IsAdmin) || (a.UserID != nil && *a.UserID == c.User.ID),
		})
	}
	return out, nil
}

// replyView is a reply with its author. authors keeps those already read.
func replyView(ctx context.Context, r *models.SupportTicketLog, authors map[int64]any) (py.Dict, error) {
	d, err := db.Alchemy(ctx, r)
	if err != nil {
		return nil, err
	}
	author, known := authors[py.Val(r.UserID)]
	if !known {
		if author, err = person(ctx, r.UserID); err != nil {
			return nil, err
		}
		authors[py.Val(r.UserID)] = author
	}
	d["user"] = author
	return d, nil
}

// conversation is a ticket with its author, its attachments and its replies.
func conversation(c *web.Ctx, t *models.SupportTicket) web.Response {
	ctx := c.Context()
	d, err := db.Alchemy(ctx, t)
	if err != nil {
		return web.Fail(err)
	}
	if d["user"], err = person(ctx, t.UserID); err != nil {
		return web.Fail(err)
	}
	if d["attachments"], err = attachmentsOf(c, t.ID); err != nil {
		return web.Fail(err)
	}
	logs, err := db.List[models.SupportTicketLog](ctx, "WHERE ticket_id = $1 ORDER BY id", t.ID)
	if err != nil {
		return web.Fail(err)
	}
	replies, authors := []any{}, map[int64]any{}
	for _, l := range logs {
		r, err := replyView(ctx, l, authors)
		if err != nil {
			return web.Fail(err)
		}
		replies = append(replies, r)
	}
	d["replies"] = replies
	return web.OK(d)
}

func ticketsAnswer(c *web.Ctx, tickets []*models.SupportTicket, err error) web.Response {
	if err != nil {
		return web.Fail(err)
	}
	l, err := db.AlchemyList(c.Context(), tickets)
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(l)
}

func getTickets(c *web.Ctx) web.Response {
	tickets, err := db.List[models.SupportTicket](c.Context(), "WHERE user_id = $1", c.User.ID)
	return ticketsAnswer(c, tickets, err)
}

func supportGetSupportTicketById(c *web.Ctx) web.Response {
	id, ok := numericID(c.Str("ticket_id"))
	if !ok {
		return spaced(c, http.StatusBadRequest, "Invalid ticket id ", "invalid_ticket_id")
	}
	t, err := userTicket(c, id)
	if err != nil {
		return web.Fail(err)
	}
	if t == nil {
		return spaced(c, http.StatusNotFound, "ticket not found", "")
	}
	return conversation(c, t)
}

// ticketPayload is a ticket as described by the caller.
func ticketPayload(p py.Dict) *models.SupportTicket {
	s := func(k string) *string { return py.Ptr(py.AsStr(p[k])) }
	return &models.SupportTicket{Severity: s("severity"), SelectedProduct: s("product"), Subject: s("subject"), Message: s("message")}
}

func createdTicket(c *web.Ctx, t *models.SupportTicket) web.Response {
	d, err := db.Alchemy(c.Context(), t)
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(http.StatusCreated, d)
}

func supportAddTicket(c *web.Ctx) web.Response {
	t := ticketPayload(c.Payload())
	if !isSeverity(*t.Severity) {
		return spaced(c, http.StatusBadRequest, "severity needs to be low, medium or high ", "")
	}
	t.UserID = &c.User.ID
	if err := support.Open(c.Context(), t, py.Val(c.User.Email)); err != nil {
		return c.Err(err)
	}
	logger.Infof(c.Context(), "[Support] :ticket: %s opened the support ticket #%d (%s severity, product %s): %s", py.Str(c.User.Email), t.ID, *t.Severity, *t.SelectedProduct, support.Title(t.Subject))
	return createdTicket(c, t)
}

func newReply(c *web.Ctx, t *models.SupportTicket, admin bool) *models.SupportTicketLog {
	now, status := py.NowISO(), support.AwaitAgent
	if s, ok := c.Payload()["status"].(string); ok {
		status = s
	}
	return &models.SupportTicketLog{
		Status: &status, IsAdmin: &admin, TicketID: &t.ID, Message: py.Ptr(py.AsStr(c.Payload()["message"])), CreationDate: &now, ChangeDate: &now, UserID: &c.User.ID,
	}
}

func setTicket(ctx context.Context, id int64, set py.Dict) error {
	set["last_update"] = py.NowISO()
	_, err := db.Update[models.SupportTicket](ctx, set, "WHERE id = $1", id)
	return err
}

func supportReplySupportTicketById(c *web.Ctx) web.Response {
	ctx := c.Context()
	id, ok := numericID(c.Str("ticket_id"))
	if !ok {
		return c.KO(http.StatusBadRequest, "Invalid ticket id", "invalid_numeric_id")
	}
	t, err := userTicket(c, id)
	if err != nil {
		return web.Fail(err)
	}
	if t == nil {
		return spaced(c, http.StatusNotFound, "ticket not found ", "")
	}
	reply := newReply(c, t, false)
	if err := db.Insert(ctx, reply); err != nil {
		return web.Fail(err)
	}
	if err := gitlab.AddIssueComment(ctx, t.GitlabIssueID, py.Val(c.User.Email), *reply.Message); err != nil {
		return c.Err(err)
	}
	if err := setTicket(ctx, t.ID, py.Dict{"status": support.AwaitAgent}); err != nil {
		return web.Fail(err)
	}
	logger.Infof(ctx, "[Support] :speech_balloon: %s replied to the support ticket #%d: %s", py.Str(c.User.Email), t.ID, support.Title(t.Subject))
	d, err := replyView(ctx, reply, map[int64]any{})
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(d)
}

// change is what differs between the users' and the administrators' versions of the
// changes of a ticket.
type change struct {
	find  func(*web.Ctx, int64) (*models.SupportTicket, error)
	admin bool
	// the i18n codes of an invalid id and of a missing ticket
	invalid, noTicket string
}

var (
	byUser  = change{find: userTicket, invalid: "invalid_numeric_id"}
	byAdmin = change{find: anyTicket, admin: true, invalid: "invalid_ticket_reply_id", noTicket: "ticket_not_found"}
)

// reply finds the reply of the path, which must be one of the caller.
func (h change) reply(c *web.Ctx, verb string) (*models.SupportTicket, *models.SupportTicketLog, error) {
	ticketID, ok1 := numericID(c.Str("ticket_id"))
	replyID, ok2 := numericID(c.Str("reply_id"))
	if !ok1 || !ok2 {
		return nil, nil, errs.New(http.StatusBadRequest, h.invalid, "Invalid ticket id or reply id")
	}
	t, err := h.find(c, ticketID)
	if err != nil {
		return nil, nil, err
	}
	if t == nil {
		return nil, nil, errs.New(http.StatusNotFound, h.noTicket, "ticket not found")
	}
	r, err := db.First[models.SupportTicketLog](c.Context(), "WHERE id = $1", replyID)
	if err != nil {
		return nil, nil, err
	}
	if r == nil {
		code := "reply_not_found"
		if verb == "delete" && !h.admin {
			code = ""
		}
		return nil, nil, errs.New(http.StatusNotFound, code, "reply not found")
	}
	if py.Val(r.UserID) != c.User.ID {
		return nil, nil, errs.New(http.StatusForbidden, "user_not_allowed_to_"+verb+"_reply", "You are not allowed to %s this reply", verb)
	}
	return t, r, nil
}

func (h change) updateReply(c *web.Ctx) web.Response {
	ctx, message := c.Context(), py.AsStr(c.Payload()["message"])
	t, r, err := h.reply(c, "update")
	if err == nil {
		_, err = db.Update[models.SupportTicketLog](ctx, py.Dict{"message": message, "change_date": py.NowISO()}, "WHERE id = $1", r.ID)
	}
	if err == nil {
		comment := "_(updated message)_ " + message
		if !h.admin {
			comment = "_(updated message)_ " + py.Str(c.User.Email) + ": " + message
		}
		err = gitlab.AddIssueComment(ctx, t.GitlabIssueID, py.Val(c.User.Email), comment)
	}
	if err != nil {
		if _, ok := errs.As(err); ok {
			return c.Err(err)
		}
		return ticketFailure(c, err, "Failed to update support ticket reply.", "support_ticket_update_failed")
	}
	logger.Infof(ctx, "[Support] User %s has updated support ticket reply #%d", py.Str(c.User.Email), r.ID)
	return web.OK(py.Dict{"status": "ok", "message": "Support ticket reply updated successfully.", "i18n_code": "support_ticket_updated_successfully"})
}

func (h change) deleteReply(c *web.Ctx) web.Response {
	ctx := c.Context()
	t, r, err := h.reply(c, "delete")
	if err == nil {
		err = gitlab.AddIssueComment(ctx, t.GitlabIssueID, py.Val(c.User.Email), "\n__User:___"+py.Str(c.User.Email)+"\n__Deleted message:__\n"+py.Str(r.Message))
	}
	if err == nil {
		_, err = db.Delete[models.SupportTicketLog](ctx, "WHERE id = $1", r.ID)
	}
	if err != nil {
		if _, ok := errs.As(err); ok {
			return c.Err(err)
		}
		return ticketFailure(c, err, "Failed to delete support ticket reply.", "support_ticket_reply_delete_failed")
	}
	logger.Infof(ctx, "[Support] User %s has deleted support ticket reply #%d", py.Str(c.User.Email), r.ID)
	return web.OK(py.Dict{"status": "ok", "message": "Support ticket reply deleted successfully.", "i18n_code": "support_ticket_reply_deleted_successfully"})
}

// ticketChanges tells what an update changes, for the notification: "severity low ->
// high, subject" (the texts aren't repeated).
func ticketChanges(t, p *models.SupportTicket) string {
	changes := []string{}
	differs := func(before, after *string) bool { return before == nil || *before != *after }
	if differs(t.Severity, p.Severity) {
		changes = append(changes, "severity "+py.Str(t.Severity)+" -> "+*p.Severity)
	}
	if differs(t.SelectedProduct, p.SelectedProduct) {
		changes = append(changes, "product "+py.Str(t.SelectedProduct)+" -> "+*p.SelectedProduct)
	}
	if differs(t.Subject, p.Subject) {
		changes = append(changes, "subject")
	}
	if differs(t.Message, p.Message) {
		changes = append(changes, "description")
	}
	if len(changes) == 0 {
		return "no change"
	}
	return strings.Join(changes, ", ")
}

func (h change) updateTicket(c *web.Ctx) web.Response {
	ctx, code, who := c.Context(), "invalid_numeric_id", ""
	if h.admin {
		code, who = "invalid_ticket_id", "the admin "
	}
	id, ok := numericID(c.Str("ticket_id"))
	if !ok {
		return c.KO(http.StatusBadRequest, "Invalid ticket id", code)
	}
	failed := func(err error) web.Response {
		return ticketFailure(c, err, "Failed to update support ticket.", "support_ticket_update_failed")
	}
	t, err := h.find(c, id)
	if err != nil {
		return failed(err)
	}
	if t == nil {
		return spaced(c, http.StatusNotFound, "ticket not found ", "")
	}
	p := ticketPayload(c.Payload())
	if !isSeverity(*p.Severity) {
		return spaced(c, http.StatusBadRequest, "severity needs to be low, medium or high ", "")
	}
	if err := setTicket(ctx, t.ID, py.Dict{"severity": *p.Severity, "selected_product": *p.SelectedProduct, "subject": *p.Subject, "message": *p.Message}); err != nil {
		return failed(err)
	}
	if err := gitlab.AddIssueComment(ctx, t.GitlabIssueID, py.Val(c.User.Email), "_(updated description)_ "+py.Str(c.User.Email)+": "+*p.Message); err != nil {
		return failed(err)
	}
	logger.Infof(ctx, "[Support] :pencil2: %s%s updated the support ticket #%d (%s): %s", who, py.Str(c.User.Email), t.ID, ticketChanges(t, p), support.Title(p.Subject))
	return web.OK(py.Dict{"status": "ok", "message": "Support ticket updated successfully.", "i18n_code": "support_ticket_updated_successfully"})
}

func supportUpdateReplySupportTicketById(c *web.Ctx) web.Response { return byUser.updateReply(c) }
func supportDeleteReplySupportTicketById(c *web.Ctx) web.Response { return byUser.deleteReply(c) }
func supportUpdateSupportTicketById(c *web.Ctx) web.Response      { return byUser.updateTicket(c) }
