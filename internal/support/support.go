// Package support opens the support tickets, with their GitLab issue.
package support

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/errs"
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
	return openIssue(ctx, t, email)
}

// openIssue opens the GitLab issue of a ticket, and links it to the ticket.
func openIssue(ctx context.Context, t *models.SupportTicket, email string) error {
	issue, err := gitlab.AddIssue(ctx, t.ID, email, py.Val(t.Subject), py.Val(t.Message), py.Val(t.Severity), py.Val(t.SelectedProduct))
	if err != nil || issue == nil {
		return err
	}
	t.GitlabIssueID = issue
	_, err = db.Update[models.SupportTicket](ctx, py.Dict{"gitlab_issue_id": *issue}, "WHERE id = $1", t.ID)
	return err
}

// newIssue opens the GitLab issue of a ticket which lost it, in the name of its user.
func newIssue(ctx context.Context, t *models.SupportTicket) error {
	email := ""
	if t.UserID != nil {
		user, err := web.UserByID(ctx, *t.UserID)
		if err != nil {
			return err
		}
		if user != nil {
			email = py.Val(user.Email)
		}
	}
	former := t.GitlabIssueID
	t.GitlabIssueID = nil
	if err := openIssue(ctx, t, email); err != nil {
		return err
	}
	if t.GitlabIssueID == nil {
		return errs.New(http.StatusBadRequest, "gitlab_issue_unavailable", "the gitlab issue can't be created")
	}
	logger.Infof(ctx, "[Support] the gitlab issue of the support ticket #%d is created again: %s -> %d", t.ID, py.Str(former), *t.GitlabIssueID)
	return nil
}

// Issue is the page of the GitLab issue of a ticket. The issue is opened again, under a new
// number, when the ticket has none or when GitLab doesn't have it anymore.
func Issue(ctx context.Context, t *models.SupportTicket) (url string, created bool, err error) {
	if t.GitlabIssueID != nil {
		if url, err = gitlab.IssueURL(ctx, *t.GitlabIssueID); err != nil || url != "" {
			return url, false, err
		}
	}
	if err := newIssue(ctx, t); err != nil {
		return "", false, err
	}
	if py.Val(t.Status) == "closed" {
		if err := gitlab.CloseIssue(ctx, t.GitlabIssueID); err != nil {
			return "", false, err
		}
	}
	url, err = gitlab.IssueURL(ctx, *t.GitlabIssueID)
	if err == nil && url == "" {
		err = errs.New(http.StatusBadRequest, "gitlab_issue_unavailable", "the gitlab issue can't be read")
	}
	return url, true, err
}

// ReopenIssue opens the issue of a ticket which was closed, or a new one when GitLab
// doesn't have it anymore.
func ReopenIssue(ctx context.Context, t *models.SupportTicket) error {
	err := gitlab.ReopenIssue(ctx, t.GitlabIssueID)
	if errors.Is(err, gitlab.ErrNoIssue) {
		return newIssue(ctx, t)
	}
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
