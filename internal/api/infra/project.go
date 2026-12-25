package infra

import (
	"context"
	"net/url"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/infra"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/web"
)

func projectGetAllProjects(c *web.Ctx) web.Response {
	kind := c.Str("type")
	if r := checkKind(c, kind); r != nil {
		return *r
	}
	own, err := db.List[models.Project](c.Context(), "WHERE userid = $1 AND ($2::text = 'all' OR type = $2::text)", c.User.ID, kind)
	if err != nil {
		return web.Fail(err)
	}
	others, err := db.List[models.Project](c.Context(), "WHERE id IN (SELECT object_id FROM access WHERE user_id = $1 AND object_type = 'project')", c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	projects := append(own, others...)
	out, err := withInstances(c, projects, "WHERE user_id = $1 AND status != 'deleted'", c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	ids := []int64{}
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	rows, err := db.Rows(c.Context(), "SELECT DISTINCT ON (d.project_id) d.project_id, e.id, e.name FROM k8s_deployment d"+
		" JOIN environment e ON e.id = d.env_id WHERE d.project_id = ANY($1) ORDER BY d.project_id, d.id", ids)
	if err != nil {
		return web.Fail(err)
	}
	environments := map[any]py.Dict{}
	for _, r := range rows {
		environments[r["project_id"]] = py.Dict{"id": r["id"], "name": r["name"]}
	}
	for i, p := range projects {
		d := out[i].(py.Dict)
		d["environment"] = nil
		if env, ok := environments[p.ID]; ok {
			d["environment"] = env
		}
	}
	return web.OK(out)
}

// withInstances dumps the projects, each one with its instances among those of the query.
func withInstances(c *web.Ctx, projects []*models.Project, where string, args ...any) ([]any, error) {
	out, err := db.AlchemyList(c.Context(), projects)
	if err != nil {
		return nil, err
	}
	l, err := db.List[models.Instance](c.Context(), where, args...)
	if err != nil {
		return nil, err
	}
	instances, err := db.AlchemyList(c.Context(), l)
	if err != nil {
		return nil, err
	}
	byProject := map[int64][]any{}
	for i, x := range l {
		if x.ProjectID != nil {
			byProject[*x.ProjectID] = append(byProject[*x.ProjectID], instances[i])
		}
	}
	for i, p := range projects {
		of := byProject[p.ID]
		if of == nil {
			of = []any{}
		}
		out[i].(py.Dict)["instances"] = of
	}
	return out, nil
}

func addNewProject(c *web.Ctx) web.Response {
	p := c.Payload()
	if r := checkKind(c, py.AsStr(p["type"])); r != nil {
		return *r
	}
	if py.IsEmpty(p["name"]) {
		return c.KO(400, "project name is missing", "project_name_missing")
	}
	return createProject(c, p, c.User)
}

func createProject(c *web.Ctx, p py.Dict, owner *models.User) web.Response {
	kind := py.AsStr(p["type"])
	if py.IsEmpty(kind) {
		kind = "vm"
	}
	project, err := gitlab.CreateProject(c.Context(), py.AsStr(p["name"]), owner.ID, py.Val(owner.Email), py.AsStr(p["host"]),
		py.AsStr(p["git_username"]), py.AsStr(p["token"]), p["namespace"], kind, py.AsStr(p["repository_type"]), py.AsDict(p["scion_storage"]))
	if err != nil {
		return c.Err(err)
	}
	r := dumpedOne(c, project)
	if r.Status == 200 {
		r.Status = 201
	}
	return r
}

// scope is what an endpoint may see: the projects of the user, or all of them.
type scope struct{ admin bool }

var (
	mine     = scope{}
	everyone = scope{admin: true}
)

// find looks for the project of the path, by its id, its name or its url.
func (s scope) find(c *web.Ctx, column string, value any) (*models.Project, *web.Response) {
	where, args := "WHERE "+column+" = $1", []any{value}
	if !s.admin {
		where, args = where+" AND userid = $2", append(args, c.User.ID)
	}
	p, err := db.First[models.Project](c.Context(), where, args...)
	if err != nil {
		return nil, failed(c, err)
	}
	if p == nil {
		return nil, noProject(c)
	}
	return p, nil
}

func noProject(c *web.Ctx) *web.Response {
	return refuse(c, 404, "project not found", "project_not_found")
}

func (s scope) projectID(c *web.Ctx, param string) (int64, *web.Response) {
	i18n := "invalid_numeric_id"
	if s.admin {
		i18n = ""
	}
	return numericID(c, param, "Invalid project id", i18n)
}

func (s scope) findByID(c *web.Ctx, param string) (*models.Project, *web.Response) {
	id, refused := s.projectID(c, param)
	if refused != nil {
		return nil, refused
	}
	return s.find(c, "id", id)
}

// allowed refuses the user without access to that kind of project.
func (s scope) allowed(c *web.Ctx, p *models.Project) *web.Response {
	if s.admin {
		return nil
	}
	return checkKind(c, p.Type)
}

// show answers a project with its playbooks and its instances.
func (s scope) show(c *web.Ctx, p *models.Project, more py.Dict) web.Response {
	if r := s.allowed(c, p); r != nil {
		return *r
	}
	playbooks, err := gitlab.ProjectPlaybooks(c.Context(), p.ID, py.Val(p.GitlabHost), py.Val(p.AccessToken))
	if err != nil {
		return c.Err(err)
	}
	out, err := withInstances(c, []*models.Project{p}, "WHERE project_id = $1 AND status != 'deleted'", p.ID)
	if err != nil {
		return web.Fail(err)
	}
	d := out[0].(py.Dict)
	d["playbooks"] = playbooks
	for k, v := range more {
		d[k] = v
	}
	return web.OK(d)
}

// remove deletes a project without instances, on GitLab too.
func (s scope) remove(c *web.Ctx, p *models.Project) web.Response {
	n, err := db.Count[models.Instance](c.Context(), "WHERE project_id = $1 AND status != 'deleted'", p.ID)
	if err != nil {
		return web.Fail(err)
	}
	if n > 0 {
		return c.KO(400, "project still holds active instances", "project_hold_active_instances")
	}
	if r := s.allowed(c, p); r != nil {
		return *r
	}
	if err := gitlab.DeleteProject(c.Context(), p.ID, py.Val(p.GitlabHost), py.Val(p.AccessToken)); err != nil {
		return c.Err(err)
	}
	if _, err := db.Delete[models.Project](c.Context(), "WHERE id = $1", p.ID); err != nil {
		return web.Fail(err)
	}
	return done(200, "project successfully deleted", "project_deleted")
}

// transfer gives the project and all it holds to another user.
func (s scope) transfer(c *web.Ctx) web.Response {
	p, refused := s.findByID(c, "project_id")
	if refused != nil {
		return *refused
	}
	target, err := web.UserByEmail(c.Context(), c.Payload()["email"])
	if err != nil {
		return web.Fail(err)
	}
	if target == nil {
		return c.KO(409, "user not found", "user_not_found")
	}
	if r := s.allowed(c, p); r != nil {
		return *r
	}
	previous, err := infra.Owner(c.Context(), p.Userid)
	if err != nil {
		return web.Fail(err)
	}
	// GitLab first: when it refuses, nothing has changed on our side
	if err := gitlab.AttachDefaultProject(c.Context(), p.ID, py.Val(target.Email)); err != nil {
		return c.Err(err)
	}
	if previous != nil && previous.ID != target.ID {
		if err := gitlab.DetachProject(c.Context(), p.ID, py.Val(previous.Email)); err != nil {
			return c.Err(err)
		}
	}
	err = db.InTx(c.Context(), func(ctx context.Context) error {
		const instances = " IN (SELECT id FROM instance WHERE project_id = $2 AND status != 'deleted')"
		for _, q := range []string{
			"UPDATE project SET userid = $1 WHERE id = $2",
			"UPDATE instance SET user_id = $1 WHERE project_id = $2 AND status != 'deleted'",
			"UPDATE access SET owner_id = $1 WHERE object_type = 'instance' AND object_id" + instances,
			"UPDATE access SET owner_id = $1 WHERE object_type = 'project' AND object_id = $2",
		} {
			if _, err := db.Exec(ctx, q, target.ID, p.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}
	out := py.Dict{"status": "ok", "message": "successfully transfered project"}
	if !s.admin {
		out["i18n_code"], out["cid"] = "project_transfered", c.CID()
	}
	return web.OK(out)
}

func projectGetProjectById(c *web.Ctx) web.Response {
	id, refused := mine.projectID(c, "projectId")
	if refused != nil {
		return *refused
	}
	p, err := db.First[models.Project](c.Context(), "WHERE id = $1 AND (userid = $2 OR EXISTS"+
		" (SELECT 1 FROM access WHERE user_id = $2 AND object_id = $1 AND object_type = 'project'))", id, c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	if p == nil {
		return *noProject(c)
	}
	if p.Type == "vm" {
		return mine.show(c, p, nil)
	}
	if r := mine.allowed(c, p); r != nil {
		return *r
	}
	d, err := db.Alchemy(c.Context(), p)
	if err != nil {
		return web.Fail(err)
	}
	l, err := db.List[models.Deployment](c.Context(), "WHERE project_id = $1", p.ID)
	if err != nil {
		return web.Fail(err)
	}
	if d["deployments"], err = db.AlchemyList(c.Context(), l); err != nil {
		return web.Fail(err)
	}
	return web.OK(d)
}

func adminProjectGetProjectById(c *web.Ctx) web.Response {
	p, refused := everyone.findByID(c, "project_id")
	if refused != nil {
		return *refused
	}
	user, err := infra.Owner(c.Context(), p.Userid)
	if err != nil {
		return web.Fail(err)
	}
	d, err := db.Alchemy(c.Context(), user)
	if err != nil {
		return web.Fail(err)
	}
	return everyone.show(c, p, py.Dict{"user": d})
}

// by answers the project whose column has the value of the path.
func (s scope) by(c *web.Ctx, column, param string, answer func(*web.Ctx, *models.Project) web.Response) web.Response {
	value := c.Str(param)
	if s.admin && column == "url" {
		// encoded twice by the clients of this one, since it's a single segment
		if v, err := url.PathUnescape(value); err == nil {
			value = v
		}
	}
	p, refused := s.find(c, column, value)
	if refused != nil {
		return *refused
	}
	return answer(c, p)
}

func (s scope) shown(c *web.Ctx, p *models.Project) web.Response { return s.show(c, p, nil) }

func (s scope) removeByID(c *web.Ctx, param string) web.Response {
	p, refused := s.findByID(c, param)
	if refused != nil {
		return *refused
	}
	return s.remove(c, p)
}

func projectDeleteProjectById(c *web.Ctx) web.Response { return mine.removeByID(c, "projectId") }

func transferProjectById(c *web.Ctx) web.Response { return mine.transfer(c) }

func getTheProjectByName(c *web.Ctx) web.Response {
	return mine.by(c, "name", "project_name", mine.shown)
}

func deleteTheProjectByName(c *web.Ctx) web.Response {
	return mine.by(c, "name", "project_name", mine.remove)
}

func getTheProjectByUrl(c *web.Ctx) web.Response {
	return mine.by(c, "url", "project_url", mine.shown)
}

func deleteTheProjectByUrl(c *web.Ctx) web.Response {
	return mine.by(c, "url", "project_url", mine.remove)
}

func adminProjectDeleteProjectById(c *web.Ctx) web.Response {
	return everyone.removeByID(c, "project_id")
}

func transferProject(c *web.Ctx) web.Response { return everyone.transfer(c) }

func getProjectByName(c *web.Ctx) web.Response {
	return everyone.by(c, "name", "project_name", everyone.shown)
}

func deleteProjectByName(c *web.Ctx) web.Response {
	return everyone.by(c, "name", "project_name", everyone.remove)
}

func getProjectByUrl(c *web.Ctx) web.Response {
	return everyone.by(c, "url", "project_url", everyone.shown)
}

func deleteProjectByUrl(c *web.Ctx) web.Response {
	return everyone.by(c, "url", "project_url", everyone.remove)
}

func addProject(c *web.Ctx) web.Response {
	p := c.Payload()
	user, err := web.UserByEmail(c.Context(), p["email"])
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return c.KO(404, "user not found", "user_not_found")
	}
	return createProject(c, p, user)
}

func adminProjectGetAllProjects(c *web.Ctx) web.Response {
	l, err := db.List[models.Project](c.Context(), "")
	if err != nil {
		return web.Fail(err)
	}
	out, err := withInstances(c, l, "WHERE status != 'deleted'")
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(out)
}

func getAllUserProjects(c *web.Ctx) web.Response {
	return list[models.Project](c, "WHERE userid = $1", pathUser(c))
}
