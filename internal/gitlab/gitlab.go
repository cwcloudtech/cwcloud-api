// Package gitlab drives the GitLab instances: the projects of the users, the
// repository of the playbooks, the one of the charts and the issues of the support.
package gitlab

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/mail"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
)

// The settings. An answer of the GitLab API is a py.Dict, even for an error: see
// NotFound and FetchError.
var (
	URL               = py.Env("GITLAB_URL", "https://gitlab.changeit.com")
	Username          = py.Env("GIT_USERNAME", "")
	Email             = py.Env("GIT_EMAIL", "")
	Token             = py.Env("GIT_PRIVATE_TOKEN", "")
	HelmChartsRepoID  = py.Env("GIT_HELMCHARTS_REPO_ID", "")
	HelmChartsRepoURL = py.Env("GIT_HELMCHARTS_REPO_URL", "")

	groupID           = py.Env("DYNAMIC_REPO_GROUPID", "")
	playbookProjectID = py.Env("PLAYBOOK_REPO_PROJECTID", "")
)

// File is a file to commit.
type File struct{ Path, Content string }

const maintainer = 40

func findUsers(ctx context.Context, host, token, email string) ([]any, error) {
	v, err := api(ctx, http.MethodGet, host, token, "/users?"+url.Values{"search": {email}}.Encode(), nil)
	return py.AsList(v), err
}

// CreateUser creates the GitLab account of an user.
func CreateUser(ctx context.Context, userEmail string) error {
	if public, err := isPublic(ctx, URL); public || err != nil {
		return err
	}
	if err := checkURL(ctx, URL); err != nil {
		return err
	}
	password := util.RandomBytes(24)
	users, err := findUsers(ctx, URL, Token, userEmail)
	if err != nil || len(users) > 0 {
		return err
	}
	name, _, _ := strings.Cut(userEmail, "@")
	_, err = api(ctx, http.MethodPost, URL, Token, "/users", py.Obj{
		{K: "email", V: userEmail}, {K: "username", V: name}, {K: "name", V: name}, {K: "password", V: password},
	})
	if e, ok := refused(err); ok {
		logger.Warnf(ctx, "[gitlab][create_gitlab_user] The gitlab user already exists: e.code = %d, e.msg = %s", e.status, e.msg)
		return nil
	}
	if err != nil {
		return err
	}
	mail.Send(ctx, userEmail, "New Gitlab account credentials: <ul> <li>user_name: "+name+"<li> password : "+password+"</ul>", "GitLab Credentials")
	return nil
}

// AttachDefaultProject and DetachProject manage the access of an user to a project of
// the default instance.
func AttachDefaultProject(ctx context.Context, projectID any, userEmail string) error {
	if err := checkURL(ctx, URL); err != nil {
		return err
	}
	if py.IsDisabled(Token) {
		return nil
	}
	return attach(ctx, projectID, userEmail, URL, Token)
}

const inherited = "[gitlab][attach_gitlab_project_to_user] Gitlab user %s is already a member of this project due to a greater inherited membership., e = %v"

func attach(ctx context.Context, projectID any, userEmail, host, token string) error {
	path, err := getProject(ctx, host, token, projectID)
	if err != nil {
		return err
	}
	users, err := findUsers(ctx, host, token, userEmail)
	if err != nil {
		return err
	}
	if len(users) == 0 {
		logger.Warnf(ctx, "[gitlab][attach_gitlab_project_to_user] Gitlab user %s not found, creating a new user", userEmail)
		if err = CreateUser(ctx, userEmail); err == nil {
			users, err = findUsers(ctx, host, token, userEmail)
		}
	}
	if err == nil && len(users) == 0 {
		err = errors.New("user not found")
	}
	if err == nil {
		id := py.AsDict(users[0])["id"]
		logger.Infof(ctx, "[gitlab][attach_gitlab_project_to_user] gitlab_user_id = %s", py.Str(id))
		_, err = api(ctx, http.MethodPost, host, token, path+"/members", py.Obj{{K: "user_id", V: id}, {K: "access_level", V: maintainer}})
	}
	if err != nil {
		logger.Warnf(ctx, inherited, userEmail, err)
	}
	return nil
}

// DetachProject removes the user from the project.
func DetachProject(ctx context.Context, projectID any, userEmail string) error {
	if err := checkURL(ctx, URL); err != nil {
		return err
	}
	if py.IsDisabled(Token) {
		return nil
	}
	path, err := getProject(ctx, URL, Token, projectID)
	if err != nil {
		return err
	}
	users, err := findUsers(ctx, URL, Token, userEmail)
	if err != nil {
		return err
	}
	if len(users) == 0 {
		logger.Warnf(ctx, "user %s not found", userEmail)
		return nil
	}
	id := py.AsDict(users[0])["id"]
	logger.Infof(ctx, "[gitlab][detach_gitlab_project_to_user] gitlab_user_id = %s", py.Str(id))
	if _, err := api(ctx, http.MethodDelete, URL, Token, path+"/members/"+py.Str(id), nil); err != nil {
		logger.Warnf(ctx, inherited, userEmail, err)
	}
	return nil
}

// UserProjectByURL, UserProjectByName and UserProjectByID find a project of the user,
// nil when there is none.
func UserProjectByURL(ctx context.Context, url string, userID any) (*models.Project, error) {
	return db.First[models.Project](ctx, "WHERE url = $1 AND userid = $2", url, userID)
}

// UserProjectByName is by name.
func UserProjectByName(ctx context.Context, name string, userID any) (*models.Project, error) {
	return db.First[models.Project](ctx, "WHERE name = $1 AND userid = $2", name, userID)
}

// UserProjectByID is by id.
func UserProjectByID(ctx context.Context, id, userID any) (*models.Project, error) {
	n, ok := py.Int(id)
	if !ok {
		return nil, nil
	}
	return db.First[models.Project](ctx, "WHERE id = $1 AND userid = $2", n, userID)
}

func notFound() error { return errs.New(404, "project_not_found_with_gitlab", "project not found") }

// Project reads a project.
func Project(ctx context.Context, id any, host, token string) (py.Dict, error) {
	if py.IsDisabled(host) || py.IsDisabled(token) {
		return py.Dict{"id": id}, nil
	}
	a, err := call(ctx, http.MethodGet, project(host, id, ""), token, nil)
	if err != nil {
		return nil, err
	}
	switch a.status {
	case http.StatusNotFound:
		logger.Warnf(ctx, "[get_gitlab_project] project not found, project id: %s", py.Str(id))
		return nil, notFound()
	case http.StatusUnauthorized:
		logger.Errorf(ctx, "[get_gitlab_project] gitlab token expired, project id: %s", py.Str(id))
		return nil, errs.New(440, "gitlab_token_expired", "gitlab token expired")
	}
	// the answer holds the token of the runners: it isn't logged
	logger.Debugf(ctx, "[get_gitlab_project] found project: id = %s, status = %d", py.Str(id), a.status)
	return a.dict()
}

// NotFound and FetchError classify the answer of Project.
func NotFound(project py.Dict) bool { return py.IsEmptyKey(project, "id") }

// FetchError is true for an error of the API.
func FetchError(project py.Dict) bool {
	code, _ := py.Int(project["http_code"])
	return py.IsNotEmptyKey(project, "http_code") && (code < 200 || code >= 400) &&
		py.IsNotEmptyKey(project, "i18n_code") && py.IsNotEmptyKey(project, "reason")
}

// ProjectQuietly reads the project of an entity, and renews its token when it has to.
func ProjectQuietly(ctx context.Context, p *models.Project) (py.Dict, error) {
	if p == nil || p.ID == 0 {
		return nil, nil
	}
	g, err := Project(ctx, p.ID, py.Val(p.GitlabHost), py.Val(p.AccessToken))
	e, ok := errs.As(err)
	if !ok {
		return g, err
	}
	failure := func(code *errs.Error) py.Dict {
		return py.Dict{"http_code": code.Status, "i18n_code": code.I18n, "reason": e.Message}
	}
	if e.Status != 440 {
		return failure(e), nil
	}
	logger.Warnf(ctx, "[get_project_quietly] this gitlab access token seems expired on %s, retrying with the default one", py.Str(p.GitlabHost))
	g, err = Project(ctx, p.ID, URL, Token)
	if e2, ok := errs.As(err); ok {
		return failure(e2), nil
	}
	if err == nil && !NotFound(g) {
		g["new_credentials"] = py.Dict{
			"access_token": py.Deref(setting("GIT_PRIVATE_TOKEN", Token)), "gitlab_host": URL, "git_username": py.Deref(setting("GIT_USERNAME", Username)),
		}
	}
	return g, err
}

// RefreshProjectCredentials saves the renewed token.
func RefreshProjectCredentials(ctx context.Context, p *models.Project, project py.Dict) error {
	c := py.AsDict(project["new_credentials"])
	if len(c) == 0 {
		return nil
	}
	p.GitUsername = setting("GIT_USERNAME", py.AsStr(c["git_username"]))
	p.AccessToken = setting("GIT_PRIVATE_TOKEN", py.AsStr(c["access_token"]))
	p.GitlabHost = py.Ptr(py.AsStr(c["gitlab_host"]))
	return db.Save(ctx, p)
}

// setting is the value of a column which comes from a variable: NULL without it.
func setting(name, v string) *string {
	if _, ok := os.LookupEnv(name); v == "" && !ok {
		return nil
	}
	return &v
}

// ProjectPlaybooks lists the playbooks of a project.
func ProjectPlaybooks(ctx context.Context, id any, host, token string) (any, error) {
	names := []any{}
	if py.IsDisabled(host) || py.IsDisabled(token) {
		return names, nil
	}
	a, err := call(ctx, http.MethodGet, project(host, id, "/repository/tree"), token, nil)
	if err != nil || a.status == http.StatusNotFound {
		return names, err
	}
	v, err := a.json()
	if err != nil {
		return nil, err
	}
	for _, f := range py.AsList(v) {
		f := py.AsDict(f)
		if name := py.AsStr(f["name"]); f["type"] == "blob" && strings.Contains(name, "playbook-") {
			name, _, _ = strings.Cut(name, ".yml")
			names = append(names, name)
		}
	}
	return names, nil
}

// createToken creates an access token for the project, valid for a year.
func createToken(ctx context.Context, id any, name, host, token string) (*string, error) {
	if py.IsDisabled(host) {
		return nil, nil
	}
	a, err := call(ctx, http.MethodPost, project(host, id, "/access_tokens"), token, py.Obj{
		{K: "name", V: name + "_token"},
		{K: "scopes", V: []any{"api", "read_api", "read_repository", "write_repository"}},
		{K: "expires_at", V: time.Now().AddDate(0, 0, 365).Format(time.DateOnly)},
	})
	if err != nil {
		return nil, err
	}
	d, err := a.dict()
	if err != nil {
		return nil, err
	}
	logger.Debugf(ctx, "[gitlab][create_project_access_token] access token response: status = %d", a.status)
	if _, ok := d["token"]; !ok {
		return nil, errors.New("GitLab did not answer the access token of the project")
	}
	return py.Ptr(py.Str(d["token"])), nil
}

// verifyHost tells whether a host is given. It has to be healthy.
func verifyHost(ctx context.Context, host string) (bool, error) {
	if py.IsEmpty(host) {
		return false, nil
	}
	a, err := call(ctx, http.MethodGet, host+"/health", "", nil)
	if err == nil && a.status != http.StatusOK {
		err = errs.New(400, "1120", "gitlab host not available")
	}
	return err == nil, err
}

// Scion is the type of the repositories which gitness keeps with scion. The other ones are
// git repositories, as all those of GitLab.
const Scion = "scion"

// IsScion tells whether a project, as its host describes it, has a scion repository.
func IsScion(project py.Dict) bool { return project["repository_type"] == Scion }

// ownStorage is where the scion repository of a new project goes, nil when it's inherited
// from the groups of its host.
func ownStorage(storage py.Dict) py.Obj {
	if t := py.AsStr(storage["type"]); t == "" || t == "inherited" {
		return nil
	}
	o := py.Obj{}
	for _, k := range []string{"type", "endpoint", "region", "bucket", "folder", "path_style", "access_key", "secret_key"} {
		if v := py.AsStr(storage[k]); v != "" {
			o = append(o, py.KV{K: k, V: v})
		}
	}
	return o
}

// storageRefused is what the host says against the storage of a scion repository, if anything.
func storageRefused(a answer, asked bool) string {
	d, err := a.dict()
	if err != nil {
		return ""
	}
	msg := py.AsStr(d["message"])
	if msg == "" {
		msg = py.AsStr(d["error"])
	}
	// a name which is taken comes with its field, in an object
	if asked && a.status == http.StatusBadRequest || strings.Contains(msg, "storage") {
		return msg
	}
	return ""
}

// hasOwnStorage tells whether a new project has the storage which was asked. An older gitness ignores it.
func hasOwnStorage(ctx context.Context, host, token string, id any) (bool, error) {
	a, err := call(ctx, http.MethodGet, project(host, id, "/scion_storage"), token, nil)
	if err != nil || a.status != http.StatusOK {
		return false, err
	}
	d, err := a.dict()
	return d["own"] == true, err
}

// CreateProject creates the repository of a project and its entity. The repository is a
// git one, unless its type is Scion: storage is then where to keep it, inherited by default.
func CreateProject(ctx context.Context, name string, userID any, userEmail, host, gitUsername, token string, namespaceID any, projectType, repositoryType string, storage py.Dict) (*models.Project, error) {
	own := ownStorage(storage)
	if own != nil && repositoryType != Scion {
		return nil, errs.New(400, "scion_storage_without_scion", "only a scion repository has a storage to choose")
	}
	namespace := py.Deref(namespaceID)
	if n, ok := namespace.(int64); namespace == nil || namespace == "" || ok && n == 0 {
		namespace = nil
		if v := setting("DYNAMIC_REPO_GROUPID", groupID); v != nil {
			namespace = *v
		}
	}
	if projectType == "" {
		projectType = "vm"
	}
	p := &models.Project{GitlabHost: &host, GitUsername: &gitUsername, AccessToken: &token, Type: projectType, CreatedAt: py.Ptr(py.NowISO())}
	if token == "" {
		token = Token
		p.AccessToken = setting("GIT_PRIVATE_TOKEN", Token)
	}
	if given, err := verifyHost(ctx, host); err != nil {
		return nil, err
	} else if !given {
		host = URL
	}
	if gitUsername == "" {
		p.GitUsername = setting("GIT_USERNAME", Username)
	}
	if namespace != nil {
		p.NamespaceID = py.Ptr(py.Str(namespace))
	}
	if n, ok := py.Int(userID); ok {
		p.Userid = &n
	}
	if err := checkURL(ctx, host); err != nil {
		return nil, err
	}
	if py.IsDisabled(Token) || py.IsDisabled(groupID) {
		// without GitLab, the project is an entity only
		p.ID, p.Name, p.URL = int64(util.RandomInt(999))+1, &name, py.Ptr(host+"/"+name)
		return p, db.Insert(ctx, p)
	}
	body := py.Obj{{K: "name", V: name}, {K: "path", V: name}, {K: "namespace_id", V: namespace}}
	if repositoryType == Scion {
		body = append(body, py.KV{K: "repository_type", V: Scion})
	}
	if own != nil {
		body = append(body, py.KV{K: "scion_storage", V: own})
	}
	a, err := call(ctx, http.MethodPost, host+"/api/v4/projects", token, body)
	if err != nil {
		return nil, err
	}
	if repositoryType == Scion && a.status >= 400 && a.status < 500 {
		if why := storageRefused(a, own != nil); why != "" {
			return nil, errs.New(400, "scion_storage_refused", "%s", why)
		}
	}
	if a.status == http.StatusBadRequest {
		return nil, errs.New(400, "project_already_exists_gitlab", "project already exists")
	}
	if a.status != http.StatusCreated {
		return nil, errs.New(400, "creation_project_error_with_gitlab", "a problem accured when creating the project, check your access token")
	}
	g, err := a.dict()
	if err != nil {
		return nil, err
	}
	// the repository which has just been made isn't the one asked: it goes
	undo := func() {
		if _, err := call(ctx, http.MethodDelete, project(host, g["id"], ""), token, nil); err != nil {
			logger.Warnf(ctx, "[gitlab][create_gitlab_project] the repository can't be deleted: id = %s, e = %v", py.Str(g["id"]), err)
		}
	}
	if repositoryType == Scion && !IsScion(g) { // GitLab ignores the type
		undo()
		return nil, errs.New(400, "scion_not_supported", "this git host doesn't support the scion repositories")
	}
	if own != nil {
		ok, err := hasOwnStorage(ctx, host, token, g["id"])
		if !ok {
			undo()
			if err != nil {
				return nil, err
			}
			return nil, errs.New(400, "scion_storage_not_supported", "this git host can't choose the storage of a new scion repository: it needs gitness 1.10.2 or later")
		}
	}
	created := py.Str(g["name"])
	if host == URL {
		public, err := isPublic(ctx, host)
		if err != nil {
			return nil, err
		}
		if !public {
			logger.Debugf(ctx, "[gitlab][create_gitlab_project] attach_gitlab_project_to_user : %s", userEmail)
			if err := attach(ctx, g["id"], userEmail, host, token); err != nil {
				return nil, err
			}
			if p.AccessToken, err = createToken(ctx, g["id"], created, host, token); err != nil {
				return nil, err
			}
		}
	}
	p.ID, _ = py.Int(g["id"])
	p.Name, p.URL = &created, py.Ptr(py.Str(g["http_url_to_repo"]))
	return p, db.Insert(ctx, p)
}

// DeleteProject deletes the repository.
func DeleteProject(ctx context.Context, id any, host, token string) error {
	if err := checkURL(ctx, host); err != nil {
		return err
	}
	if py.IsDisabled(token) || py.IsDisabled(Token) {
		return nil
	}
	if err := deleteRunners(ctx, id, host, token); err != nil {
		if _, ok := errs.As(err); !ok {
			return err
		}
		logger.Warnf(ctx, "[delete_gitlab_project] something went wrong when deleting project's runners: he = %v", err)
	}
	if host == URL {
		token = Token
	}
	a, err := call(ctx, http.MethodDelete, project(host, id, ""), token, nil)
	if err == nil && a.status != http.StatusAccepted {
		logger.Warnf(ctx, "[delete_gitlab_project] something went wrong when deleting project: status = %d", a.status)
	}
	return err
}

func deleteRunners(ctx context.Context, id any, host, token string) error {
	if err := checkURL(ctx, host); err != nil {
		return err
	}
	runners, err := ProjectRunners(ctx, id, host, token)
	if err != nil {
		return err
	}
	for _, r := range runners {
		if r := py.AsDict(r); py.IsNotEmptyKey(r, "id") {
			if err := DeleteRunner(ctx, r["id"], host, token); err != nil {
				return err
			}
		}
	}
	return nil
}

// ProjectRunners and DeleteRunner manage the runners.
func ProjectRunners(ctx context.Context, id any, host, token string) ([]any, error) {
	if err := checkURL(ctx, host); err != nil {
		return nil, err
	}
	if py.IsDisabled(host) || py.IsDisabled(token) {
		return nil, nil
	}
	a, err := call(ctx, http.MethodGet, project(host, id, "/runners"), token, nil)
	if err != nil {
		return nil, err
	}
	if a.status == http.StatusNotFound {
		return nil, notFound()
	}
	v, err := a.json()
	return py.AsList(v), err
}

// DeleteRunner removes a runner.
func DeleteRunner(ctx context.Context, runnerID any, host, token string) error {
	if err := checkURL(ctx, host); err != nil {
		return err
	}
	if py.IsDisabled(host) || py.IsDisabled(token) {
		return nil
	}
	a, err := call(ctx, http.MethodDelete, host+"/api/v4/runners/"+py.Str(runnerID), token, nil)
	if err == nil && a.status == http.StatusNotFound {
		err = errs.New(400, "runner_not_found", "runner not found")
	}
	return err
}

// folder lists a folder of a repository of the catalogue. unavailable is the error
// when it can't be read.
func folder(ctx context.Context, name, host, id, path string, unavailable error) (any, error) {
	a, err := call(ctx, http.MethodGet, project(host, id, "/repository/tree?path="+path+"&per_page=200&ref=main"), Token, nil)
	if err != nil {
		return nil, err
	}
	if a.status < 200 || a.status >= 400 {
		logger.Debugf(ctx, "[%s] can not get %s from gitlab with url = %s, status = %d", name, path, host, a.status)
		return nil, unavailable
	}
	v, err := a.json()
	if err != nil {
		logger.Debugf(ctx, "[%s] can not get %s from gitlab with error = %v", name, path, err)
		return nil, unavailable
	}
	return v, nil
}

// InfraPlaybookRoles and HelmCharts are the catalogue of the environments.
func InfraPlaybookRoles(ctx context.Context) (any, error) {
	if err := checkURL(ctx, URL); err != nil {
		return nil, err
	}
	unavailable := errs.New(400, "can_not_get_roles", "can not get roles from gitlab")
	if py.IsDisabled(playbookProjectID) || py.IsDisabled(Token) {
		return nil, unavailable
	}
	return folder(ctx, "get_infra_playbook_roles", URL, playbookProjectID, "roles", unavailable)
}

// HelmCharts lists the charts.
func HelmCharts(ctx context.Context) (any, error) {
	if err := checkURL(ctx, URL); err != nil {
		return nil, err
	}
	unavailable := errs.New(400, "can_not_get_helm_charts", "can not get helm charts from gitlab")
	if py.IsDisabled(HelmChartsRepoID) || py.IsDisabled(Token) {
		logger.Debugf(ctx, "[get_helm_charts] helm charts repo id (%s) or gitlab token is disabled", HelmChartsRepoID)
		return nil, unavailable
	}
	return folder(ctx, "get_helm_charts", Host(HelmChartsRepoURL), HelmChartsRepoID, "charts", unavailable)
}

// Host is the scheme and the host of an URL.
func Host(remote string) string {
	u, err := url.Parse(remote)
	if err != nil {
		return "://"
	}
	return u.Scheme + "://" + u.Host
}

// InjectCredentials and InjectDefaultCredentials put a login in a remote URL.
func InjectCredentials(remote, username, token string) string {
	scheme, rest, ok := strings.Cut(remote, "//")
	if !ok {
		return remote
	}
	rest, _, _ = strings.Cut(rest, "//")
	return scheme + "//" + username + ":" + token + "@" + rest
}

// InjectDefaultCredentials uses GIT_USERNAME and GIT_PRIVATE_TOKEN.
func InjectDefaultCredentials(remote string) string {
	return InjectCredentials(remote, envStr("GIT_USERNAME"), envStr("GIT_PRIVATE_TOKEN"))
}

// ReadFile and PushFiles access a repository.
func ReadFile(ctx context.Context, projectID any, path, branch, token, host string) (string, error) {
	base, err := getProject(ctx, host, token, projectID)
	if err != nil {
		return "", err
	}
	v, err := api(ctx, http.MethodGet, host, token, filePath(base, path, branch), nil)
	if err != nil {
		return "", err
	}
	b, err := base64.StdEncoding.DecodeString(py.AsStr(py.AsDict(v)["content"]))
	return string(b), err
}

func filePath(base, path, branch string) string {
	return base + "/repository/files/" + escape(path) + "?" + url.Values{"ref": {branch}}.Encode()
}

// PushFiles commits the files at once. Their path starts with a slash. A commit refused
// by GitLab is logged only.
func PushFiles(ctx context.Context, files []File, repoID any, branch, message, token, host string) error {
	base, err := getProject(ctx, host, token, repoID)
	if err != nil {
		return err
	}
	actions := []any{}
	for _, f := range files {
		action := "update"
		if _, err := api(ctx, http.MethodGet, host, token, filePath(base, strings.TrimPrefix(f.Path, "/"), branch), nil); err != nil {
			if _, ok := refused(err); !ok {
				return err
			}
			action = "create"
		}
		actions = append(actions, py.Obj{{K: "action", V: action}, {K: "file_path", V: f.Path}, {K: "content", V: f.Content}})
	}
	_, err = api(ctx, http.MethodPost, host, token, base+"/repository/commits", py.Obj{
		{K: "branch", V: branch}, {K: "commit_message", V: message}, {K: "actions", V: actions},
	})
	if e, ok := refused(err); ok {
		logger.Warnf(ctx, "[push_to_gitlab] error = %v", e)
		return nil
	}
	return err
}
