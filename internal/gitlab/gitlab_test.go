package gitlab

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"cwcloud-api/internal/cid"
	"cwcloud-api/internal/config"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
)

// fake answers like GitLab and records the requests.
func fake(t *testing.T, answers map[string]string) (string, *[]string) {
	var calls []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		call := r.Method + " " + r.URL.RequestURI()
		calls = append(calls, call+" "+r.Header.Get("PRIVATE-TOKEN")+" "+string(body))
		if r.Header.Get("PRIVATE-TOKEN") == "old" {
			w.WriteHeader(http.StatusUnauthorized)
		} else if a, ok := answers[call]; ok {
			io.WriteString(w, a)
		} else if r.Method != http.MethodHead {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message": "404 Not Found"}`)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL, &calls
}

func TestPushFiles(t *testing.T) {
	host, calls := fake(t, map[string]string{
		"GET /api/v4/projects/g%2Fp":                                     `{"id": 7}`,
		"GET /api/v4/projects/7/repository/files/d%2Fa%20b.yml?ref=main": `{"content": "aGk="}`,
		"POST /api/v4/projects/7/repository/commits":                     `{}`,
	})
	err := PushFiles(cid.Background(), []File{{"/d/a b.yml", "x"}, {"/new", "é"}}, "g/p", "main", "msg", "t", host)
	if err != nil {
		t.Fatal(err)
	}
	want := `POST /api/v4/projects/7/repository/commits t {"branch": "main", "commit_message": "msg", "actions": [` +
		`{"action": "update", "file_path": "/d/a b.yml", "content": "x"}, {"action": "create", "file_path": "/new", "content": "\u00e9"}]}`
	if got := (*calls)[len(*calls)-1]; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestProjectQuietlyRenewsTheToken(t *testing.T) {
	host, _ := fake(t, map[string]string{"GET /api/v4/projects/7": `{"id": 7}`})
	URL, Token = host, "new"
	g, err := ProjectQuietly(cid.Background(), &models.Project{ID: 7, GitlabHost: &host, AccessToken: py.Ptr("old")})
	if err != nil || NotFound(g) || FetchError(g) || py.AsDict(g["new_credentials"])["access_token"] != "new" {
		t.Errorf("%v %v", g, err)
	}
	g, err = ProjectQuietly(cid.Background(), &models.Project{ID: 8, GitlabHost: &host, AccessToken: py.Ptr("old")})
	if err != nil || !FetchError(g) || g["http_code"] != 404 || g["reason"] != "gitlab token expired" {
		t.Errorf("%v %v", g, err)
	}
}

func TestInjectCredentials(t *testing.T) {
	got := []string{InjectCredentials("https://h/g/p.git", "u", "t"), InjectCredentials("nothing", "u", "t")}
	if !slices.Equal(got, []string{"https://u:t@h/g/p.git", "nothing"}) {
		t.Error(got)
	}
}

// A missing issue doesn't prevent a ticket from being closed, unlike a refused token.
func TestCloseIssue(t *testing.T) {
	defer func(url, token, project, root string) {
		URL, Token, issuesProject, config.RootDir = url, token, project, root
	}(URL, Token, issuesProject, config.RootDir)
	config.RootDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(config.RootDir, "cloud_environments.yml"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	host, calls := fake(t, map[string]string{
		"GET /api/v4/projects/9/issues/1": `{"labels": ["support", "todo"]}`, "PUT /api/v4/projects/9/issues/1": `{}`,
	})
	URL, Token, issuesProject = host, "t", "9"
	if err := CloseIssue(cid.Background(), 1); err != nil {
		t.Error(err)
	}
	if got, want := (*calls)[len(*calls)-1], `PUT /api/v4/projects/9/issues/1 t {"state_event": "close", "labels": ["support"]}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if err := CloseIssue(cid.Background(), 404); err != nil {
		t.Error(err)
	}
	if err := ReopenIssue(cid.Background(), 404); !errors.Is(err, ErrNoIssue) {
		t.Errorf("reopen: %v", err)
	}
	Token = "old"
	if err := CloseIssue(cid.Background(), 404); err == nil || errors.Is(err, ErrNoIssue) {
		t.Errorf("refused token: %v", err)
	}
}

// A ticket gets a new issue only when GitLab says that its issue doesn't exist.
func TestIssueURL(t *testing.T) {
	defer func(url, token, project, root string) {
		URL, Token, issuesProject, config.RootDir = url, token, project, root
	}(URL, Token, issuesProject, config.RootDir)
	config.RootDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(config.RootDir, "cloud_environments.yml"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	host, _ := fake(t, map[string]string{
		"GET /api/v4/projects/9/issues/1": `{"iid": 1, "web_url": "https://h/g/p/-/issues/1"}`,
		"GET /api/v4/projects/9/issues/2": `{"iid": 2}`,
	})
	for _, c := range []struct {
		id           int64
		token, proj  string
		want, failed string
	}{
		{1, "t", "9", "https://h/g/p/-/issues/1", ""},
		{404, "t", "9", "", ""},
		{2, "t", "9", "", "gitlab_issue_unavailable"},
		{404, "old", "9", "", "gitlab_issue_unavailable"},
		{1, "t", "", "", "gitlab_issues_disabled"},
	} {
		URL, Token, issuesProject = host, c.token, c.proj
		url, err := IssueURL(cid.Background(), c.id)
		code := ""
		if e, ok := errs.As(err); ok {
			code = e.I18n
		} else if err != nil {
			t.Fatal(err)
		}
		if url != c.want || code != c.failed {
			t.Errorf("%+v: %q %q", c, url, code)
		}
	}
}

// The storage of a scion repository is only sent when it isn't inherited, and its refusal is told as it is.
func TestScionStorage(t *testing.T) {
	if o := ownStorage(nil); o != nil {
		t.Error(o)
	}
	if o := ownStorage(py.Dict{"type": "inherited", "bucket": "b"}); o != nil {
		t.Error(o)
	}
	b, err := py.Dumps(ownStorage(py.Dict{"type": "s3", "bucket": "b", "folder": nil, "access_key": "a", "secret_key": "s"}))
	if want := `{"type": "s3", "bucket": "b", "access_key": "a", "secret_key": "s"}`; err != nil || b != want {
		t.Errorf("got %s %v, want %s", b, err, want)
	}
	for _, c := range []struct {
		status int
		body   string
		asked  bool
		want   string
	}{
		{400, `{"message": "Gitness can't write in this bucket"}`, true, "Gitness can't write in this bucket"},
		{400, `{"error": "secret_key is missing"}`, true, "secret_key is missing"},
		{400, `{"message": {"path": ["has already been taken"]}}`, true, ""},
		{400, `{"message": "The object storage doesn't answer"}`, false, "The object storage doesn't answer"},
		{400, `{"message": "something else"}`, false, ""},
		{403, `{"message": "403 Forbidden - scion_storage: only an owner"}`, true, "403 Forbidden - scion_storage: only an owner"},
		{403, `{"message": "403 Forbidden"}`, true, ""},
		{400, `<html>`, true, ""},
	} {
		if got := storageRefused(answer{status: c.status, body: []byte(c.body)}, c.asked); got != c.want {
			t.Errorf("%d %s: got %q, want %q", c.status, c.body, got, c.want)
		}
	}
	host, _ := fake(t, map[string]string{"GET /api/v4/projects/1/scion_storage": `{"own": true}`, "GET /api/v4/projects/2/scion_storage": `{"own": false}`})
	for id, want := range map[int]bool{1: true, 2: false, 3: false} {
		if got, err := hasOwnStorage(cid.Background(), host, "t", id); err != nil || got != want {
			t.Errorf("%d: %v %v", id, got, err)
		}
	}
}
