// Package support opens the support tickets, with their GitLab issue.
package support

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

const (
	titleMaxLength = 200
	contactProduct = "contact form"
	// AwaitAgent is the status of a ticket which waits for an answer of the support.
	AwaitAgent = "await agent"
)

var mention = regexp.MustCompile(`@(everyone|here)`)

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// text is a value which may be missing.
func text(v any) string {
	if v = py.Deref(v); v == nil {
		return ""
	}
	return py.Str(v)
}

// Title is the title of a ticket made safe for a chat notification: one line, capped,
// and without any working mention.
func Title(subject any) string {
	s := mention.ReplaceAllString(strings.Join(strings.Fields(text(subject)), " "), "@\u200b$1")
	if c := cut(s, titleMaxLength); c != s {
		s = strings.TrimRightFunc(c, unicode.IsSpace) + "..."
	}
	return `"` + s + `"`
}

// Open saves the ticket, then opens its GitLab issue in the name of that email.
func Open(ctx context.Context, t *models.SupportTicket, email string) error {
	now := py.NowISO()
	t.Status, t.CreatedAt, t.LastUpdate = py.Ptr(AwaitAgent), &now, &now
	if err := db.Insert(ctx, t); err != nil {
		return err
	}
	issue, err := gitlab.AddIssue(ctx, t.ID, email, py.Val(t.Subject), py.Val(t.Message), py.Val(t.Severity), py.Val(t.SelectedProduct))
	if err != nil || issue == nil {
		return err
	}
	t.GitlabIssueID = issue
	_, err = db.Update[models.SupportTicket](ctx, py.Dict{"gitlab_issue_id": *issue}, "WHERE id = $1", t.ID)
	return err
}

// OpenContactFormTicket opens a ticket for a request sent through a contact form the
// administrators switched to the support tickets, and returns its id. The ticket belongs
// to the owner of the form, never to the account of the email typed by the sender
// (anyone can type any address): the sender is in the message and the issue. The request
// itself (the email) doesn't fail when the ticket can't be opened: the id is nil.
func OpenContactFormTicket(ctx context.Context, form *models.ContactForm, sender string, subject any, body py.Dict) *int64 {
	id, err := openContactFormTicket(ctx, form, sender, subject, body)
	if err != nil {
		logger.Errorf(ctx, "[Support] the support ticket of the contact form %s couldn't be opened: %v", form.ID, err)
	}
	return id
}

func openContactFormTicket(ctx context.Context, form *models.ContactForm, sender string, subject any, body py.Dict) (*int64, error) {
	owner, err := web.UserByID(ctx, form.UserID)
	if err != nil {
		return nil, err
	}
	if owner == nil {
		logger.Warnf(ctx, "[Support] no user to open the ticket of the contact form %s on", form.ID)
		return nil, nil
	}
	message := strings.Join([]string{
		"From: " + sender,
		strings.TrimSpace(fmt.Sprintf("Name: %s %s", text(body["firstname"]), text(body["name"]))),
		"Phone: " + text(body["phone"]),
		"IP: " + text(body["host"]),
		fmt.Sprintf("Contact form: %s (%s)", form.Name, form.ID),
		"",
		mail.ToMarkdown(text(body["message"])),
	}, "\n")
	t := &models.SupportTicket{
		Severity: py.Ptr("low"), SelectedProduct: py.Ptr(contactProduct), Subject: py.Ptr(cut(text(subject), 200)), Message: &message, UserID: &owner.ID,
	}
	if err := Open(ctx, t, sender); err != nil {
		return nil, err
	}
	logger.Infof(ctx, "[Support] :ticket: %s opened the support ticket #%d through the contact form %s: %s", sender, t.ID, form.Name, Title(subject))
	return &t.ID, nil
}
