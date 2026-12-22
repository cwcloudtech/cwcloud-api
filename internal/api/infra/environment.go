package infra

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// checkKind refuses the kinds (vm, k8s or all) the user has no access to.
func checkKind(c *web.Ctx, kind string) *web.Response {
	if kind == "vm" || kind == "all" {
		if r := web.CheckFlag(c.Context(), c.User, "daasapi"); r != nil {
			return r
		}
	}
	if kind == "k8s" || kind == "all" {
		return web.CheckFlag(c.Context(), c.User, "k8sapi")
	}
	return nil
}

func environmentGetAllEnvironments(c *web.Ctx) web.Response {
	if r := checkKind(c, c.Str("type")); r != nil {
		return *r
	}
	return listEnvironments(c, py.IsTrue(c.User.IsAdmin))
}

func adminEnvironmentGetAllEnvironments(c *web.Ctx) web.Response { return listEnvironments(c, true) }

func listEnvironments(c *web.Ctx, admin bool) web.Response {
	where, args := "WHERE true", []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(cond, len(args))
	}
	if !admin {
		where += " AND is_private = false"
	}
	if kind := c.Str("type"); kind != "all" {
		add(" AND type = $%d", kind)
	}
	// a page needs both limits: with only one of them, everything is returned
	if start, limit := c.OptInt("start_index"), c.OptInt("max_results"); start != nil && limit != nil && *start >= 0 && *limit >= 0 {
		add(" LIMIT $%d", *limit)
		add(" OFFSET $%d", *start)
	}
	return list[models.Environment](c, where, args...)
}

func environmentGetEnvironmentById(c *web.Ctx) web.Response {
	if py.IsTrue(c.User.IsAdmin) {
		return adminEnvironmentGetEnvironmentById(c)
	}
	id, refused := numericID(c, "environment_id", "Invalid environment id", "invalid_numeric_id")
	if refused != nil {
		return *refused
	}
	env, err := db.First[models.Environment](c.Context(), "WHERE id = $1 AND is_private = false", id)
	if err != nil {
		return web.Fail(err)
	}
	if env == nil {
		return c.KO(404, "environment not found", "environment_not_found")
	}
	if r := checkKind(c, env.Type); r != nil {
		return *r
	}
	return dumpedOne(c, env)
}

// anyEnvironment is the environment of an endpoint of the administrators, of that kind
// if it isn't empty.
func anyEnvironment(c *web.Ctx, kind string) (*models.Environment, *web.Response) {
	id, refused := numericID(c, "environment_id", "Invalid environment id", "")
	if refused != nil {
		return nil, refused
	}
	env, err := db.First[models.Environment](c.Context(), "WHERE id = $1", id)
	if err != nil {
		return nil, failed(c, err)
	}
	if env == nil || kind != "" && env.Type != kind {
		// not c.KO: the clients of these endpoints read the error in that key
		return nil, py.Ptr(web.JSON(404, py.Dict{
			"status": "ko", "message": "environment not found", "i18n_code": "environment_not_found", "cid": c.CID(),
		}))
	}
	return env, nil
}

func adminEnvironmentGetEnvironmentById(c *web.Ctx) web.Response {
	env, refused := anyEnvironment(c, "")
	if refused != nil {
		return *refused
	}
	return dumpedOne(c, env)
}

func getK8sEnvironmentById(c *web.Ctx) web.Response {
	env, refused := anyEnvironment(c, "k8s")
	if refused != nil {
		return *refused
	}
	return dumpedOne(c, env)
}

func deleteEnvironment(c *web.Ctx, env *models.Environment) error {
	_, err := db.Delete[models.Environment](c.Context(), "WHERE id = $1", env.ID)
	return err
}

func deleteEnvironmentById(c *web.Ctx) web.Response {
	env, refused := anyEnvironment(c, "")
	if refused != nil {
		return *refused
	}
	if err := deleteEnvironment(c, env); err != nil {
		return web.Fail(err)
	}
	return done(200, "Environment successfully deleted", "environment_deleted")
}

func deleteK8sEnvironmentById(c *web.Ctx) web.Response {
	env, refused := anyEnvironment(c, "k8s")
	if refused != nil {
		return *refused
	}
	if err := deleteEnvironment(c, env); err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Dict{"status": "ok", "message": "environment deleted"})
}

// optional is a nullable string of a payload.
func optional(v any) *string {
	if s, ok := py.Deref(v).(string); ok {
		return &s
	}
	return nil
}

// environmentArgs is how the names of the arguments are stored: the text of a JSON
// list, in a jsonb column.
func environmentArgs(v any) (models.JSON, error) {
	l := py.AsList(v)
	if l == nil {
		l = []any{}
	}
	s, err := py.Dumps(l)
	return models.JSON{V: s}, err
}

func addEnvironment(c *web.Ctx) web.Response {
	p := c.Payload()
	if r := checkEnvironment(c, p); r != nil {
		return *r
	}
	roles := util.SplitList(p["roles"])
	if len(roles) == 0 {
		return c.KO(400, "environment roles are missing", "environment_roles_missing")
	}
	n, err := db.Count[models.Environment](c.Context(), "WHERE path = $1", p["path"])
	if err != nil {
		return web.Fail(err)
	}
	if n > 0 {
		return c.KO(409, "path already exists", "path_already_exist")
	}
	args, err := environmentArgs(p["args"])
	if err != nil {
		return web.Fail(err)
	}
	private, _ := p["is_private"].(bool)
	return createEnvironment(c, 201, &models.Environment{
		Name: optional(p["name"]), Path: optional(p["path"]), Description: optional(p["description"]), IsPrivate: &private,
		LogoURL: optional(p["logo_url"]), EnvironmentTemplate: optional(p["environment_template"]), DocTemplate: optional(p["doc_template"]),
		Roles: joined(roles), Subdomains: joined(util.SplitList(p["subdomains"])), Args: args, Type: "vm", CreatedAt: py.Ptr(py.NowISO()),
	})
}

func joined(l []any) *string { return py.Ptr(py.Str(util.JoinList(l))) }

func createEnvironment(c *web.Ctx, status int, env *models.Environment) web.Response {
	if err := db.Insert(c.Context(), env); err != nil {
		return web.Fail(err)
	}
	r := dumpedOne(c, env)
	if r.Status == 200 {
		r.Status = status
	}
	return r
}

func checkEnvironment(c *web.Ctx, p py.Dict) *web.Response {
	if py.IsEmpty(p["name"]) {
		return refuse(c, 400, "environment name is missing", "environment_name_missing")
	}
	if py.IsEmpty(p["path"]) {
		return refuse(c, 400, "environment path is missing", "environment_path_missing")
	}
	return nil
}

func updateEnvironmentById(c *web.Ctx) web.Response {
	p := c.Payload()
	if r := checkEnvironment(c, p); r != nil {
		return *r
	}
	id, refused := numericID(c, "environment_id", "Invalid environment id", "")
	if refused != nil {
		return *refused
	}
	args, err := environmentArgs(p["args"])
	if err != nil {
		return web.Fail(err)
	}
	if _, err := db.Update[models.Environment](c.Context(), py.Dict{
		"name": p["name"], "path": p["path"], "description": p["description"], "is_private": p["is_private"], "logo_url": optional(p["logo_url"]),
		"environment_template": p["environment_template"], "doc_template": p["doc_template"],
		"roles": joined(util.SplitList(p["roles"])), "subdomains": joined(util.SplitList(p["subdomains"])), "args": args,
	}, "WHERE id = $1", id); err != nil {
		return web.Fail(err)
	}
	return done(200, "environment successfully updated", "environment_updated")
}

// externalCharts is the text of the list of the charts which aren't in our repository,
// nil without any.
func externalCharts(v any) (*string, error) {
	charts := []any{}
	for _, x := range py.AsList(v) {
		x := py.AsDict(x)
		charts = append(charts, py.Obj{{K: "name", V: x["name"]}, {K: "version", V: x["version"]}, {K: "repository", V: x["repository"]}})
	}
	if len(charts) == 0 {
		return nil, nil
	}
	s, err := py.Dumps(charts)
	return &s, err
}

func createK8sEnvironment(c *web.Ctx) web.Response {
	p := c.Payload()
	charts, err := externalCharts(p["external_charts"])
	if err != nil {
		return web.Fail(err)
	}
	args, err := environmentArgs(p["args"])
	if err != nil {
		return web.Fail(err)
	}
	private, _ := p["is_private"].(bool)
	env := &models.Environment{
		Name: optional(p["name"]), Type: "k8s", Description: optional(p["description"]), Path: optional(p["path"]), LogoURL: optional(p["logo_url"]),
		IsPrivate: &private, ExternalRoles: charts, Roles: optional(p["charts"]), EnvironmentTemplate: optional(p["environment_template"]),
		DocTemplate: optional(p["doc_template"]), Args: args, CreatedAt: py.Ptr(py.NowISO()),
	}
	if err := db.Insert(c.Context(), env); err != nil {
		return web.Fail(err)
	}
	return web.JSON(201, py.Dict{"status": "ok", "message": "Environment created successfully", "id": env.ID})
}

func updateK8sEnvironmentById(c *web.Ctx) web.Response {
	env, refused := anyEnvironment(c, "k8s")
	if refused != nil {
		return *refused
	}
	p := c.Payload()
	charts, err := externalCharts(p["external_charts"])
	if err != nil {
		return web.Fail(err)
	}
	args, err := environmentArgs(p["args"])
	if err != nil {
		return web.Fail(err)
	}
	if _, err := db.Update[models.Environment](c.Context(), py.Dict{
		"name": p["name"], "description": p["description"], "path": p["path"], "logo_url": optional(p["logo_url"]), "is_private": p["is_private"],
		"roles": p["charts"], "environment_template": p["environment_template"], "doc_template": p["doc_template"],
		"external_roles": charts, "args": args,
	}, "WHERE id = $1", env.ID); err != nil {
		return web.Fail(err)
	}
	return done(200, "environment updated", "environment_updated")
}

func exportEnvironmentById(c *web.Ctx) web.Response {
	env, refused := anyEnvironment(c, "")
	if refused != nil {
		return *refused
	}
	dump, err := db.Alchemy(c.Context(), env)
	if err != nil {
		return web.Fail(err)
	}
	s, err := py.Dumps(dump)
	if err != nil {
		return web.Fail(err)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, []byte(s), "", "    "); err != nil {
		return web.Fail(err)
	}
	return web.OK(py.Dict{
		"status": "ok", "file_name": "environment-" + py.Str(env.Name) + ".json", "blob": base64.StdEncoding.EncodeToString(out.Bytes()),
	})
}

// importEnvironment creates an environment from an exported file.
func importEnvironment(c *web.Ctx) web.Response {
	invalid := func() web.Response {
		return c.KO(400, "Invalid environment file", "invalid_environment_file")
	}
	f, err := c.File("env")
	if err != nil {
		return web.Fail(err)
	}
	if f == nil {
		return invalid()
	}
	v, err := py.Decode(f.Content)
	d := py.AsDict(v)
	if err != nil || d == nil {
		return invalid()
	}
	path, ok := d["path"].(string)
	if !ok {
		return invalid()
	}
	n, err := db.Count[models.Environment](c.Context(), "WHERE path = $1", path)
	if err != nil {
		return web.Fail(err)
	}
	if n > 0 {
		return c.KO(409, "path already exists", "path_already_exist")
	}
	kind := py.AsStr(d["type"])
	if kind != "vm" && kind != "k8s" {
		return c.KO(400, "Invalid environment type", "invalid_environment_type")
	}
	env := &models.Environment{Path: &path, Type: kind, Args: models.JSON{V: d["args"]}, CreatedAt: py.Ptr(py.NowISO())}
	for key, field := range map[string]**string{
		"name": &env.Name, "description": &env.Description, "logo_url": &env.LogoURL, "created_at": &env.CreatedAt,
		"environment_template": &env.EnvironmentTemplate, "doc_template": &env.DocTemplate, "roles": &env.Roles,
		"external_roles": &env.ExternalRoles, "subdomains": &env.Subdomains,
	} {
		value, sent := d[key]
		if s := optional(value); s != nil {
			*field = s
		} else if value != nil {
			return invalid()
		} else if sent {
			*field = nil
		}
	}
	switch private := d["is_private"].(type) {
	case nil:
	case bool:
		env.IsPrivate = &private
	default:
		return invalid()
	}
	return createEnvironment(c, 200, env)
}

func getRoles(c *web.Ctx) web.Response {
	l, refused := catalogue(c, gitlab.InfraPlaybookRoles, "can_not_get_roles", "role")
	if refused != nil {
		return *refused
	}
	roles := []any{}
	for _, r := range l {
		if r := py.AsDict(r); py.IsNotEmptyKey(r, "name") {
			roles = append(roles, r["name"])
		}
	}
	return web.OK(py.Dict{"roles": roles})
}

func getAvailableCharts(c *web.Ctx) web.Response {
	l, refused := catalogue(c, gitlab.HelmCharts, "can_not_get_helm_charts", "chart")
	if refused != nil {
		return *refused
	}
	return web.OK(l)
}

// catalogue is a list read from a repository. The errors of these endpoints are in the
// message key.
func catalogue(c *web.Ctx, get func(ctx context.Context) (any, error), unavailable, what string) ([]any, *web.Response) {
	v, err := get(c.Context())
	if e, ok := errs.As(err); ok && e.I18n == unavailable {
		return nil, py.Ptr(web.JSON(e.Status, py.Dict{"status": "ko", "message": e.Message, "i18n_code": e.I18n}))
	}
	if err != nil {
		return nil, failed(c, err)
	}
	l, ok := v.([]any)
	if !ok {
		logger.Debugf(c.Context(), "[catalogue] Unexpected %s format in data: %s", what, py.Str(v))
		return nil, py.Ptr(web.JSON(500, py.Dict{
			"status": "ko", "message": "Unexpected " + what + " format in data", "i18n_code": "unexpected_" + what + "_format", "cid": c.CID(),
		}))
	}
	return l, nil
}
