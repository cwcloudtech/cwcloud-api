package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

var issuesProject = py.Env("GITLAB_PROJECTID_ISSUES", "")

// issues calls the API of the project of the support.
func issues(ctx context.Context, method, path string, body any) (answer, error) {
	return call(ctx, method, project(URL, issuesProject, path), Token, body)
}

var supportLabels = []struct{ name, color string }{
	{"support", "#00b140"}, {"s-low", "#eee600"}, {"s-medium", "#ed9121"}, {"s-high", "#ff0000"},
}

func createMissingLabels(ctx context.Context) error {
	if err := checkURL(ctx, URL); err != nil {
		return err
	}
	a, err := issues(ctx, http.MethodGet, "/labels", nil)
	if err != nil {
		return err
	}
	v, err := a.json()
	if err != nil {
		return err
	}
	if d := py.AsDict(v); py.IsNotEmptyKey(d, "error") {
		logger.Warnf(ctx, "[check_create_labels_support] There's an error when fetching the labels: error = %s", py.Str(d["error"]))
		return nil
	} else if len(d) > 0 {
		return fmt.Errorf("unexpected labels: %s", py.Str(v))
	}
	var names []any
	for _, l := range py.AsList(v) {
		names = append(names, py.AsDict(l)["name"])
	}
	for _, l := range supportLabels {
		if slices.Contains(names, any(l.name)) {
			continue
		}
		if err := checkURL(ctx, URL); err != nil {
			return err
		}
		if _, err := issues(ctx, http.MethodPost, "/labels", py.Obj{{K: "name", V: l.name}, {K: "color", V: l.color}}); err != nil {
			return err
		}
	}
	return nil
}

// AddIssue opens the issue of a support ticket and returns its iid, nil without one.
func AddIssue(ctx context.Context, ticketID int64, userEmail, title, description, severity, product string) (*int64, error) {
	if py.IsDisabled(issuesProject) {
		return nil, nil
	}
	if err := checkURL(ctx, URL); err != nil {
		return nil, err
	}
	if err := createMissingLabels(ctx); err != nil {
		return nil, err
	}
	a, err := issues(ctx, http.MethodPost, "/issues", py.Obj{
		{K: "title", V: title},
		{K: "description", V: fmt.Sprintf("* __Ticket:__ [# %d](%s/admin/support/%d) \n\n * __User:__ %s \n\n * __Service:__ %s \n\n * __Description:__ %s",
			ticketID, envStr("DOMAIN"), ticketID, userEmail, product, description)},
		{K: "labels", V: fmt.Sprintf("todo, support, s-%s ", severity)},
	})
	if err != nil {
		return nil, err
	}
	issue, err := a.dict()
	if err != nil {
		return nil, err
	}
	if py.IsNotEmptyKey(issue, "error") {
		logger.Warnf(ctx, "[add_gitlab_issue] There's an error when creating an issue: error = %s", py.Str(issue["error"]))
		return nil, nil
	}
	if py.IsEmptyKey(issue, "iid") {
		logger.Warnf(ctx, "[add_gitlab_issue] No iid found on the issue: issue = %s", py.Str(issue))
		return nil, nil
	}
	id, _ := py.Int(issue["iid"])
	return &id, nil
}

// IssueURL is the page of an issue, empty when the issue doesn't exist. Only a 404 tells
// so: with any other failure, the issue may still be there.
func IssueURL(ctx context.Context, issueID int64) (string, error) {
	if py.IsDisabled(issuesProject) {
		return "", errs.New(http.StatusBadRequest, "gitlab_issues_disabled", "the gitlab issues of the support aren't configured")
	}
	if err := checkURL(ctx, URL); err != nil {
		return "", err
	}
	a, err := issues(ctx, http.MethodGet, "/issues/"+py.Str(issueID), nil)
	if err != nil {
		return "", err
	}
	if a.status == http.StatusNotFound {
		return "", nil
	}
	if a.status == http.StatusOK {
		issue, err := a.dict()
		if err != nil {
			return "", err
		}
		if url := py.AsStr(issue["web_url"]); url != "" {
			return url, nil
		}
	}
	logger.Warnf(ctx, "[gitlab_issue_url] the issue #%d can't be read: status = %d", issueID, a.status)
	return "", errs.New(http.StatusBadRequest, "gitlab_issue_unavailable", "the gitlab issue can't be read")
}

// AddIssueComment, CloseIssue and ReopenIssue follow the ticket.
func AddIssueComment(ctx context.Context, issueID any, userEmail, message string) error {
	if py.IsDisabled(issuesProject) {
		return nil
	}
	if err := createMissingLabels(ctx); err != nil {
		return err
	}
	if err := checkURL(ctx, URL); err != nil {
		return err
	}
	_, err := issues(ctx, http.MethodPost, "/issues/"+py.Str(issueID)+"/notes", py.Dict{"body": fmt.Sprintf("* __User:__ %s \n\n * __Message:__ %s", userEmail, message)})
	return err
}

// ErrNoIssue is the error of ReopenIssue when GitLab doesn't have the issue anymore.
var ErrNoIssue = errors.New("the gitlab issue doesn't exist")

// CloseIssue closes the issue. There's nothing to close when it doesn't exist anymore.
func CloseIssue(ctx context.Context, issueID any) error {
	if err := checkURL(ctx, URL); err != nil {
		return err
	}
	if py.IsDisabled(issuesProject) || py.IsEmpty(issueID) {
		return nil
	}
	err := changeIssue(ctx, "close_gitlab_issue", issueID, "close")
	if errors.Is(err, ErrNoIssue) {
		logger.Warnf(ctx, "[close_gitlab_issue] the issue #%s doesn't exist", py.Str(issueID))
		return nil
	}
	return err
}

// ReopenIssue opens it again.
func ReopenIssue(ctx context.Context, issueID any) error {
	if py.IsDisabled(issuesProject) || py.IsEmpty(issueID) {
		return nil
	}
	if err := checkURL(ctx, URL); err != nil {
		return err
	}
	return changeIssue(ctx, "reopen_gitlab_issue", issueID, "reopen", "todo")
}

// changeIssue replaces the labels which tell the progress.
func changeIssue(ctx context.Context, name string, issueID any, event string, labels ...any) error {
	path := "/issues/" + py.Str(issueID)
	a, err := issues(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if a.status == http.StatusNotFound {
		return ErrNoIssue
	}
	issue, err := a.dict()
	if err != nil {
		return err
	}
	if py.IsNotEmptyKey(issue, "error") {
		logger.Warnf(ctx, "[%s] There's an error when fetching the issue: error = %s", name, py.Str(issue["error"]))
		return nil
	}
	if _, ok := issue["labels"]; !ok {
		return errors.New("the issue has no labels")
	}
	kept := []any{}
	for _, l := range py.AsList(issue["labels"]) {
		if l != "doing" && l != "todo" && l != "review" {
			kept = append(kept, l)
		}
	}
	_, err = issues(ctx, http.MethodPut, path, py.Obj{{K: "state_event", V: event}, {K: "labels", V: append(kept, labels...)}})
	return err
}
