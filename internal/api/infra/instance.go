package infra

import (
	"context"
	"strings"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/drivers"
	"cwcloud-api/internal/errs"
	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/infra"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/openapi"
	"cwcloud-api/internal/provider"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// A machine which isn't described in the payload is of the first type of the default
// provider, in the first DNS zone. Both come from cloud_environments.yml.
func init() {
	openapi.Defaults["DEV1-S"], openapi.Defaults["comwork.cloud"] = defaultType, defaultZone
	web.Before("InstanceProvisionSchema", func(v any) any {
		return withDefaults(v, map[string]func() any{"type": defaultType, "root_dns_zone": defaultZone})
	})
	web.Before("InstanceAttachSchema", func(v any) any {
		return withDefaults(v, map[string]func() any{"type": defaultType})
	})
}

func withDefaults(v any, defaults map[string]func() any) any {
	d, ok := v.(py.Dict)
	if !ok {
		return v
	}
	out := py.Dict{}
	for k, x := range d {
		out[k] = x
	}
	for k, f := range defaults {
		if _, sent := out[k]; !sent {
			out[k] = f()
		}
	}
	return out
}

// defaultType is "" when the configuration has none: the first one of the zone is used.
func defaultType() any {
	types, err := provider.Infos(py.Env("DEFAULT_PROVIDER", "scaleway"), "instance_types")
	if l := py.AsList(types); err == nil && len(l) > 0 {
		return py.Str(l[0])
	}
	return ""
}

func defaultZone() any {
	zone, err := provider.FirstDNSZone()
	if err != nil {
		return ""
	}
	return zone
}

// ownInstance is the instance of the path if it belongs to the user, nil otherwise.
func ownInstance(c *web.Ctx, invalid string) (i *models.Instance, id int64, refused *web.Response) {
	if r := checkProvider(c); r != nil {
		return nil, 0, r
	}
	id, refused = numericID(c, "instance_id", "Invalid instance id", invalid)
	if refused != nil {
		return nil, 0, refused
	}
	i, err := db.First[models.Instance](c.Context(), inRegion+" AND id = $3 AND user_id = $4", c.Str("provider"), c.Str("region"), id, c.User.ID)
	if err != nil {
		return nil, 0, failed(c, err)
	}
	return i, id, nil
}

// anyInstance is the instance of an endpoint of the administrators.
func anyInstance(c *web.Ctx) (*models.Instance, *web.Response) {
	id, refused := numericID(c, "instance_id", "Invalid instance id", "")
	if refused != nil {
		return nil, refused
	}
	i, err := infra.InstanceByID(c.Context(), id)
	if err != nil {
		return nil, failed(c, err)
	}
	if i == nil {
		return nil, noInstance(c)
	}
	return i, nil
}

func noInstance(c *web.Ctx) *web.Response {
	return refuse(c, 404, "Instance not found", "instance_not_found")
}

// linked is an entity of an instance, nil when there's none.
func linked[T db.Entity](ctx context.Context, id *int64) (*T, error) {
	if id == nil {
		return nil, nil
	}
	return db.First[T](ctx, "WHERE id = $1", *id)
}

// describe is an instance with its environment and its project. What's missing has the
// value of unknown.
func describe(c *web.Ctx, i *models.Instance, unknown, unknownProject any) web.Response {
	d, err := db.Alchemy(c.Context(), i)
	if err != nil {
		return web.Fail(err)
	}
	env, err := linked[models.Environment](c.Context(), i.EnvironmentID)
	if err != nil {
		return web.Fail(err)
	}
	d["environment"], d["path"], d["project"] = unknown, unknown, unknownProject
	if env != nil {
		if py.IsNotEmpty(env.Name) || unknown == nil {
			d["environment"] = env.Name
		}
		if py.IsNotEmpty(env.Path) || unknown == nil {
			d["path"] = env.Path
		}
	}
	project, err := linked[models.Project](c.Context(), i.ProjectID)
	if err != nil {
		return web.Fail(err)
	}
	if project != nil {
		if d["project"], err = db.Alchemy(c.Context(), project); err != nil {
			return web.Fail(err)
		}
	}
	return web.OK(d)
}

func instanceGetInstanceById(c *web.Ctx) web.Response {
	i, id, refused := ownInstance(c, "invalid_instance_id")
	if refused != nil {
		return *refused
	}
	if i == nil {
		access, err := shared(c, "instance", id)
		if err == nil && access != nil {
			i, err = db.First[models.Instance](c.Context(), inRegion+" AND id = $3", c.Str("provider"), c.Str("region"), id)
		}
		if err != nil {
			return web.Fail(err)
		}
		if i == nil {
			return *noInstance(c)
		}
	}
	return describe(c, i, nil, nil)
}

func adminInstanceGetInstanceById(c *web.Ctx) web.Response {
	i, refused := anyInstance(c)
	if refused != nil {
		return *refused
	}
	return describe(c, i, "unknown", py.Dict{"name": "unknown"})
}

func instanceGetAllInstances(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	own, err := db.List[models.Instance](c.Context(), inRegion+" AND user_id = $3", c.Str("provider"), c.Str("region"), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	others, err := db.List[models.Instance](c.Context(), inRegion+
		" AND id IN (SELECT object_id FROM access WHERE user_id = $3 AND object_type = 'instance')", c.Str("provider"), c.Str("region"), c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	l := append(own, others...)
	out, err := db.AlchemyList(c.Context(), l)
	if err != nil {
		return web.Fail(err)
	}
	ids := []int64{}
	for _, i := range l {
		if i.EnvironmentID != nil {
			ids = append(ids, *i.EnvironmentID)
		}
	}
	envs, err := db.List[models.Environment](c.Context(), "WHERE id = ANY($1)", ids)
	if err != nil {
		return web.Fail(err)
	}
	byID := map[int64]*models.Environment{}
	for _, e := range envs {
		byID[e.ID] = e
	}
	for n, i := range l {
		d := out[n].(py.Dict)
		d["environment"], d["path"] = nil, nil
		if e := byID[py.Val(i.EnvironmentID)]; e != nil {
			d["environment"], d["path"] = e.Name, e.Path
		}
	}
	return web.OK(out)
}

func adminInstanceGetAllInstances(c *web.Ctx) web.Response {
	return list[models.Instance](c, inRegion, c.Str("provider"), c.Str("region"))
}

func getUserInstances(c *web.Ctx) web.Response {
	if r := checkProvider(c); r != nil {
		return *r
	}
	return list[models.Instance](c, inRegion+" AND user_id = $3", c.Str("provider"), c.Str("region"), pathUser(c))
}

func deleteInstance(c *web.Ctx) web.Response {
	i, _, refused := ownInstance(c, "invalid_numeric_id")
	if refused != nil {
		return *refused
	}
	if i == nil {
		return *noInstance(c)
	}
	return removeInstance(c, i)
}

func deleteInstanceById(c *web.Ctx) web.Response {
	i, refused := anyInstance(c)
	if refused != nil {
		return *refused
	}
	return removeInstance(c, i)
}

func removeInstance(c *web.Ctx, i *models.Instance) web.Response {
	if i.IsProtected {
		return c.KO(400, "You can't remove a protected instance", "can_not_remove_protected_instance")
	}
	if err := infra.RemoveInstance(c.Context(), i); err != nil {
		return c.Err(err)
	}
	return web.OK("instance state successfully deleted")
}

// impossible are the refusals of an action, by the state of the machine.
var impossible = map[string]map[string][2]string{
	"poweroff": {
		"stopped":   {"Instance already stopped", "instance_stopped"},
		"rebooting": {"You can't stop the Instance while rebooting", "can_not_stop_instance_while_reboot"},
		"starting":  {"You can't stop the Instance while starting", "can_not_stop_instance_while_start"},
		"stopping":  {"Instance already stopping", "instance_stopping"},
	},
	"poweron": {
		"running":   {"Instance already running", "instance_running"},
		"rebooting": {"You can't start the Instance while rebooting", "can_not_start_instance_while_reboot"},
		"starting":  {"Instance already starting", "instance_starting"},
		"stopping":  {"You can't start the Instance while stopping", "can_not_start_instance_while_stop"},
	},
	"reboot": {
		"stopped":   {"You can't reboot the Instance when it is stopped", "can_not_reboot_instance_while_stop"},
		"rebooting": {"Instance already rebooting", "instance_rebooting"},
		"starting":  {"You can't reboot the Instance while starting", "can_not_reboot_instance_while_start"},
		"stopping":  {"You can't reboot the Instance while stopping", "can_not_reboot_instance_while_stop"},
	},
}

func instanceUpdateInstanceById(c *web.Ctx) web.Response {
	i, _, refused := ownInstance(c, "invalid_instance_id")
	if refused != nil {
		return *refused
	}
	if i == nil {
		return *noInstance(c)
	}
	return changeInstance(c, i, infra.HashedName(i), false)
}

func adminInstanceUpdateInstanceById(c *web.Ctx) web.Response {
	i, refused := anyInstance(c)
	if refused != nil {
		return *refused
	}
	return changeInstance(c, i, fullName(i), true)
}

// fullName is the name of the machine for the administrators, whatever
// DISABLE_DYNAMIC_NAMES is.
func fullName(i *models.Instance) string { return py.Str(i.Name) + "-" + py.Str(i.Hash) }

func changeInstance(c *web.Ctx, i *models.Instance, hashedName string, admin bool) web.Response {
	unknownAction, updated := "action_not_exist", "101"
	if admin {
		unknownAction, updated = "active_not_exist", "instance_updated"
	}
	server, err := infra.VirtualMachine(c.Context(), i, hashedName)
	if err != nil {
		return c.Err(err)
	}
	if len(server) == 0 {
		return *noInstance(c)
	}
	p := c.Payload()
	if action := py.AsStr(p["status"]); py.IsNotEmpty(action) {
		refusals, ok := impossible[action]
		if !ok {
			return c.KO(400, "action doesnt exist", unknownAction)
		}
		state, err := infra.ServerState(i, server)
		if err != nil {
			return c.Err(err)
		}
		if r, ok := refusals[state]; ok {
			return c.KO(400, r[0], r[1])
		}
		if action == "reboot" && i.IsProtected && !admin {
			return c.KO(400, "You can't reboot a protected instance", "can_not_reboot_protected_instance")
		}
		if err := infra.UpdateStatus(c.Context(), i, server["id"], action); err != nil {
			return c.Err(err)
		}
	}
	if protected, ok := p["is_protected"].(bool); ok {
		if _, err := db.Update[models.Instance](c.Context(), py.Dict{"is_protected": protected}, "WHERE id = $1", i.ID); err != nil {
			return web.Fail(err)
		}
	}
	return done(200, "Instance successfully updated", updated)
}

func refreshInstance(c *web.Ctx) web.Response {
	i, refused := anyInstance(c)
	if refused != nil {
		return *refused
	}
	server, err := infra.VirtualMachine(c.Context(), i, fullName(i))
	if err != nil {
		return c.Err(err)
	}
	if len(server) == 0 {
		return *noInstance(c)
	}
	if err := infra.RefreshInstance(c.Context(), i, fullName(i)); err != nil {
		return c.Err(err)
	}
	return web.OK(py.Dict{"status": "ok", "message": "done"})
}

// updateInstanceTypeById only changes the database: it records a change already made on
// the side of the provider, for the display.
func updateInstanceTypeById(c *web.Ctx) web.Response {
	i, refused := anyInstance(c)
	if refused != nil {
		return *refused
	}
	asked := strings.TrimSpace(py.AsStr(c.Payload()["type"]))
	types, err := provider.AvailableInstanceTypes(py.Str(i.Provider), py.Str(i.Region), py.Str(i.Zone))
	if err != nil {
		return c.Err(err)
	}
	found, names := "", []string{}
	for _, t := range types {
		names = append(names, py.Str(t))
		if found == "" && strings.EqualFold(py.Str(t), asked) {
			found = py.Str(t)
		}
	}
	if found == "" {
		return c.KO(400, "Instance type "+asked+" isn't available in "+py.Str(i.Provider)+" "+py.Str(i.Region)+"-"+py.Str(i.Zone)+
			"; available types: "+strings.Join(names, ", "), "instance_type_not_available")
	}
	if _, err := db.Update[models.Instance](c.Context(), py.Dict{"type": found, "modification_date": py.NowISO()}, "WHERE id = $1", i.ID); err != nil {
		return web.Fail(err)
	}
	logger.Infof(c.Context(), "[admin_update_instance_type] instance #%d (%s) type %s -> %s by %s", i.ID, py.Str(i.Name), py.Str(i.Type), found, py.Val(c.User.Email))
	return web.OK(py.Dict{
		"status": "ok", "message": "instance type successfully updated", "i18n_code": "instance_type_updated",
		"id": i.ID, "name": i.Name, "old_type": i.Type, "type": found,
	})
}

// forceInstanceActive only changes the database: it unlocks an instance which stays
// "starting" because its machine never reported the end of its first boot.
func forceInstanceActive(c *web.Ctx) web.Response {
	i, refused := anyInstance(c)
	if refused != nil {
		return *refused
	}
	changed, err := db.Update[models.Instance](c.Context(), py.Dict{"status": "active", "modification_date": py.NowISO()}, "WHERE id = $1 AND status = 'starting'", i.ID)
	if err != nil {
		return web.Fail(err)
	}
	if changed == 0 {
		return c.KO(400, "The instance isn't starting", "instance_not_starting")
	}
	logger.Infof(c.Context(), "[admin_force_instance_active] instance #%d (%s) starting -> active by %s", i.ID, py.Str(i.Name), py.Val(c.User.Email))
	return web.OK(py.Dict{
		"status": "ok", "message": "instance successfully activated", "i18n_code": "instance_activated",
		"id": i.ID, "name": i.Name, "instance_status": "active",
	})
}

// checkType returns the type of the machine: the first one of the zone by default.
func checkType(c *web.Ctx, asked string) (string, *web.Response) {
	types, err := provider.AvailableInstanceTypes(c.Str("provider"), c.Str("region"), c.Str("zone"))
	if err != nil {
		return "", failed(c, err)
	}
	if py.IsEmpty(asked) && len(types) > 0 {
		return py.Str(types[0]), nil
	}
	if !contains(types, asked) {
		return "", refuse(c, 400, "Instance type does not exist", "instance_type_not_exist")
	}
	return asked, nil
}

func checkZone(c *web.Ctx) *web.Response {
	regions, err := provider.Infos(c.Str("provider"), "regions")
	if err != nil {
		return failed(c, err)
	}
	for _, r := range py.AsList(regions) {
		r := py.AsDict(r)
		if r["name"] != c.Str("region") {
			continue
		}
		for _, z := range py.AsList(r["zones"]) {
			if py.Str(z) == c.Str("zone") {
				return nil
			}
		}
		return refuse(c, 400, "zone does not exist", "zone_not_exist")
	}
	return refuse(c, 400, "region does not exist", "region_not_exist")
}

// checkRootZone returns the DNS zone of the instance and whether its DNS records are to
// be generated, which needs a configured zone.
func checkRootZone(c *web.Ctx, asked, where string) (zone, generate string, refused *web.Response) {
	zones, err := provider.AllDNSZones()
	if err != nil {
		return "", "", failed(c, err)
	}
	if len(zones) == 0 {
		return asked, "false", nil
	}
	if py.IsEmpty(asked) {
		zone = py.Str(zones[0])
		logger.Infof(c.Context(), "[%s] root_dns_zone is empty, taking the default one %s", where, zone)
		return zone, "true", nil
	}
	if !contains(zones, asked) {
		logger.Errorf(c.Context(), "[%s] the root dns zone is not valid: %s", where, asked)
		return "", "", refuse(c, 400, "please provide a valid root dns zone", "provide_valid_root_dns_zone")
	}
	return asked, "true", nil
}

// projectOf finds the project of the payload: the last given of its id, name and url.
func projectOf(c *web.Ctx, p py.Dict, userID int64, missingURL string) (project *models.Project, refused *web.Response) {
	find := func(i18n string, get func() (*models.Project, error)) *web.Response {
		found, err := get()
		if e, ok := errs.As(err); ok && e.Status == 404 {
			found, err = nil, nil
		}
		if err != nil {
			return failed(c, err)
		}
		if found == nil {
			return refuse(c, 404, "project not found", i18n)
		}
		project = found
		return nil
	}
	if id := p["project_id"]; py.IsNotEmpty(id) {
		if r := find("project_not_found", func() (*models.Project, error) { return gitlab.UserProjectByID(c.Context(), id, userID) }); r != nil {
			return nil, r
		}
	}
	if name := py.AsStr(p["project_name"]); py.IsNotEmpty(name) {
		if r := find("project_not_found", func() (*models.Project, error) { return gitlab.UserProjectByName(c.Context(), name, userID) }); r != nil {
			return nil, r
		}
	}
	if url := py.AsStr(p["project_url"]); py.IsNotEmpty(url) {
		if r := find(missingURL, func() (*models.Project, error) { return gitlab.UserProjectByURL(c.Context(), url, userID) }); r != nil {
			return nil, r
		}
	}
	return project, nil
}

// onGitlab reads the project on GitLab. Its token is renewed when it's expired.
func onGitlab(c *web.Ctx, p *models.Project) (py.Dict, *web.Response) {
	g, err := gitlab.ProjectQuietly(c.Context(), p)
	if err != nil {
		return nil, failed(c, err)
	}
	if gitlab.FetchError(g) {
		status, _ := py.Int(g["http_code"])
		return nil, refuse(c, int(status), py.Str(g["reason"]), py.Str(g["i18n_code"]))
	}
	if gitlab.NotFound(g) {
		return nil, refuse(c, 404, "project not found with gitlab", "project_not_found_with_gitlab")
	}
	if err := gitlab.RefreshProjectCredentials(c.Context(), p, g); err != nil {
		return nil, failed(c, err)
	}
	return g, nil
}

// playbooksOf are the names of the instances which have a playbook in the project.
func playbooksOf(c *web.Ctx, p *models.Project) ([]string, error) {
	v, err := gitlab.ProjectPlaybooks(c.Context(), p.ID, py.Val(p.GitlabHost), py.Val(p.AccessToken))
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, x := range py.AsList(v) {
		parts := strings.Split(py.Str(x), "playbook-")
		names = append(names, parts[min(1, len(parts)-1)])
	}
	return names, nil
}

func has(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// broken is an unexpected error while creating something. Unlike web.Fail, the answer
// has the shape of the other errors.
func broken(c *web.Ctx, where string, err error) web.Response {
	if _, ok := errs.As(err); ok {
		return c.Err(err)
	}
	logger.Errorf(c.Context(), "[%s] unexpected error: %v", where, err)
	return c.KO(500, "Internal server error", "")
}

// arguments are the values of the arguments of the environment, in the order of the
// payload: the templates may loop on them.
func arguments(c *web.Ctx) any {
	body, err := py.DecodeOrdered(c.Raw)
	if err != nil {
		return nil
	}
	o, _ := body.(py.Obj)
	for _, kv := range o {
		if kv.K == "args" {
			return kv.V
		}
	}
	return nil
}

// created answers the instance whose machine is being created.
func created(c *web.Ctx, i *models.Instance, p *infra.Provision, more py.Dict) web.Response {
	d, err := db.Alchemy(c.Context(), i)
	if err != nil {
		return web.Fail(err)
	}
	d["environment"], d["path"], d["gitlab_project"] = p.Environment.Name, p.Environment.Path, p.Project.URL
	for k, v := range more {
		d[k] = v
	}
	return web.OK(d)
}

func addNewInstance(c *web.Ctx) web.Response {
	const where = "instance][provision_instance"
	p := c.Payload()
	name := py.AsStr(p["name"])
	if !infra.IsSubdomain(name) {
		return c.KO(400, "The instance name is not valid", "instance_name_invalid")
	}
	if r := checkProvider(c); r != nil {
		return *r
	}
	if r := checkSupport(c, drivers.InstanceSupport); r != nil {
		return *r
	}
	zone, generate, r := checkRootZone(c, py.AsStr(p["root_dns_zone"]), "api_instance")
	if r != nil {
		return *r
	}
	if py.IsEmpty(p["project_id"]) && py.IsEmpty(p["project_name"]) && py.IsEmpty(p["project_url"]) {
		return c.KO(400, "please provide a project id or a project name or a project url", "provide_project_id_or_name_or_url")
	}
	project, r := projectOf(c, p, c.User.ID, "project_not_found_with_gitlab")
	if r != nil {
		return *r
	}
	if r := checkZone(c); r != nil {
		return *r
	}
	kind, r := checkType(c, py.AsStr(p["type"]))
	if r != nil {
		return *r
	}
	env, r := environmentByPath(c)
	if r != nil {
		return *r
	}
	return provision(c, where, &infra.Provision{
		Name: name, Email: py.Val(c.User.Email), Environment: env, Project: project, GenerateDNS: generate, Debug: p["debug"],
	}, c.User.ID, kind, zone, nil)
}

func environmentByPath(c *web.Ctx) (*models.Environment, *web.Response) {
	env, err := db.First[models.Environment](c.Context(), "WHERE path = $1", c.Str("environment"))
	if err != nil {
		return nil, failed(c, err)
	}
	if env == nil {
		return nil, refuse(c, 404, "environment not found", "environment_not_found")
	}
	return env, nil
}

func addInstance(c *web.Ctx) web.Response {
	const where = "admin_instance][admin_add_instance"
	p := c.Payload()
	name, email := py.AsStr(p["name"]), py.AsStr(p["email"])
	if !infra.IsSubdomain(name) {
		return c.KO(400, "instance name is not valid", "instance_name_invalid")
	}
	if r := checkProvider(c); r != nil {
		return *r
	}
	if r := checkSupport(c, drivers.InstanceSupport); r != nil {
		return *r
	}
	if py.IsEmpty(email) {
		return c.KO(400, "please provide an email", "provide_email")
	}
	if py.IsEmpty(p["project_id"]) && py.IsEmpty(p["project_name"]) && py.IsEmpty(p["project_url"]) {
		return c.KO(400, "please provide a project id or a project name or a project url", "provide_project_id_or_name_or_url")
	}
	zone, generate, r := checkRootZone(c, py.AsStr(p["root_dns_zone"]), "api_admin_instance")
	if r != nil {
		return *r
	}
	kind, r := checkType(c, py.AsStr(p["type"]))
	if r != nil {
		return *r
	}
	if r := checkZone(c); r != nil {
		return *r
	}
	env, r := environmentByPath(c)
	if r != nil {
		return *r
	}
	user := c.User
	if email != py.Val(user.Email) {
		var err error
		if user, err = web.UserByEmail(c.Context(), email); err != nil {
			return broken(c, where, err)
		}
		if user == nil {
			return c.KO(404, "user not found", "user_not_found")
		}
	}
	project, r := projectOf(c, p, user.ID, "project_not_found")
	if r != nil {
		return *r
	}
	return provision(c, where, &infra.Provision{
		Name: name, Email: py.Val(user.Email), Environment: env, Project: project, GenerateDNS: generate, Debug: p["debug"],
	}, user.ID, kind, zone, py.Dict{"status": "ok"})
}

// provision registers the instance, then creates its machine in the background.
func provision(c *web.Ctx, where string, p *infra.Provision, userID int64, kind, zone string, more py.Dict) web.Response {
	g, r := onGitlab(c, p.Project)
	if r != nil {
		return *r
	}
	p.Gitlab, p.Centralized, p.Args = g, infra.CINone, arguments(c)
	playbooks, err := playbooksOf(c, p.Project)
	if err == nil {
		err = infra.CheckName(p.Name)
	}
	if err == nil {
		err = infra.CheckNewInstance(c.Context(), userID, p.Name)
	}
	if err != nil {
		return broken(c, where, err)
	}
	if len(playbooks) > 0 {
		p.Centralized = infra.CIMerge
		if has(playbooks, p.Name) {
			return c.KO(404, "playbook already exists", "playbook_exists")
		}
	}
	if p.Image, err = infra.OSImage(c.Str("region"), c.Str("zone")); err != nil {
		return broken(c, where, err)
	}
	hash, hashedName := util.HashedName(p.Name)
	logger.Debugf(c.Context(), "[%s] hash = %s, hashed_instance_name = %s", where, hash, hashedName)
	p.HashedName = hashedName
	now := py.NowISO()
	p.Instance = &models.Instance{
		Hash: &hash, Name: py.Ptr(strings.ToLower(p.Name)), Type: &kind, Region: py.Ptr(c.Str("region")), Zone: py.Ptr(c.Str("zone")),
		Provider: py.Ptr(c.Str("provider")), RootDNSZone: &zone, UserID: &userID, EnvironmentID: &p.Environment.ID, ProjectID: &p.Project.ID,
		Status: py.Ptr("starting"), IPAddress: py.Ptr("Null"), CreatedAt: &now, ModificationDate: &now,
	}
	if err := db.Insert(c.Context(), p.Instance); err != nil {
		return broken(c, where, err)
	}
	answer := created(c, p.Instance, p, more)
	p.Start(c.Context())
	return answer
}

// lastInstance is the last one of that name, which must have been deleted.
func lastInstance(c *web.Ctx, userID int64, name string) (*models.Instance, *web.Response) {
	i, err := db.First[models.Instance](c.Context(), "WHERE user_id = $1 AND name = $2 ORDER BY id DESC", userID, name)
	if err != nil {
		return nil, failed(c, err)
	}
	if i == nil {
		return nil, noInstance(c)
	}
	if py.Val(i.Status) != "deleted" {
		return nil, refuse(c, 404, "Instance already running with this playbook", "instance_running_with_playbook")
	}
	return i, nil
}

// checkPlaybook refuses the instances which have no playbook in the project.
func checkPlaybook(c *web.Ctx, p *models.Project, name string) *web.Response {
	playbooks, err := playbooksOf(c, p)
	if err != nil {
		return failed(c, err)
	}
	if len(playbooks) == 0 {
		return refuse(c, 400, "Project has no playbooks", "project_has_no_playbooks")
	}
	if !has(playbooks, name) {
		return refuse(c, 404, "playbook not found", "playbook_not_found")
	}
	return nil
}

func attachNewInstance(c *web.Ctx) web.Response {
	p := c.Payload()
	name := py.AsStr(p["name"])
	if !infra.IsSubdomain(name) {
		return c.KO(400, "The instance name is not valid", "instance_name_invalid")
	}
	i, r := lastInstance(c, c.User.ID, name)
	if r != nil {
		return *r
	}
	if r := checkProvider(c); r != nil {
		return *r
	}
	if r := checkSupport(c, drivers.InstanceSupport); r != nil {
		return *r
	}
	id, _ := infra.ParseID(c.Str("project_id"))
	project, err := db.First[models.Project](c.Context(), "WHERE id = $1 AND userid = $2", id, c.User.ID)
	if err != nil {
		return web.Fail(err)
	}
	if project == nil {
		return c.KO(404, "Project not found", "project_not_found")
	}
	if _, r := onGitlab(c, project); r != nil {
		return *r
	}
	if r := checkPlaybook(c, project, name); r != nil {
		return *r
	}
	kind, r := checkType(c, py.AsStr(p["type"]))
	if r != nil {
		return *r
	}
	if r := checkZone(c); r != nil {
		return *r
	}
	return attach(c, "instance][attach_instance", i, project, py.Val(c.User.Email), name, kind)
}

func attachInstance(c *web.Ctx) web.Response {
	p := c.Payload()
	name := py.AsStr(p["name"])
	id, _ := infra.ParseID(c.Str("project_id"))
	project, err := db.First[models.Project](c.Context(), "WHERE id = $1", id)
	if err != nil {
		return web.Fail(err)
	}
	if project == nil {
		return c.KO(404, "Project not found", "project_not_found")
	}
	user, err := infra.Owner(c.Context(), project.Userid)
	if err != nil {
		return web.Fail(err)
	}
	if user == nil {
		return c.KO(404, "user not found", "user_not_found")
	}
	i, r := lastInstance(c, user.ID, name)
	if r != nil {
		return *r
	}
	if r := checkProvider(c); r != nil {
		return *r
	}
	if r := checkSupport(c, drivers.InstanceSupport); r != nil {
		return *r
	}
	if r := checkPlaybook(c, project, name); r != nil {
		return *r
	}
	kind, r := checkType(c, py.AsStr(p["type"]))
	if r != nil {
		return *r
	}
	if r := checkZone(c); r != nil {
		return *r
	}
	return attach(c, "admin_instance][attach_instance", i, project, py.Val(user.Email), name, kind)
}

// attach creates a new machine for a deleted instance, with the playbook it has left in
// the project.
func attach(c *web.Ctx, where string, i *models.Instance, project *models.Project, email, name, kind string) web.Response {
	zones, err := provider.AllDNSZones()
	if err != nil {
		return web.Fail(err)
	}
	generate := "false"
	if i.RootDNSZone != nil && contains(zones, *i.RootDNSZone) {
		generate = "true"
	}
	env, err := linked[models.Environment](c.Context(), i.EnvironmentID)
	if err != nil {
		return web.Fail(err)
	}
	if env == nil {
		return c.KO(404, "environment not found", "environment_not_found")
	}
	g, err := gitlab.Project(c.Context(), project.ID, py.Val(project.GitlabHost), py.Val(project.AccessToken))
	if err != nil {
		return broken(c, where, err)
	}
	image, err := infra.OSImage(c.Str("region"), c.Str("zone"))
	if err != nil {
		return broken(c, where, err)
	}
	if _, err := db.Update[models.Instance](c.Context(), py.Dict{
		"modification_date": py.NowISO(), "provider": c.Str("provider"), "region": c.Str("region"), "zone": c.Str("zone"), "type": kind,
		"status": "starting", "ip_address": "Null", "project_id": project.ID,
	}, "WHERE id = $1", i.ID); err != nil {
		return broken(c, where, err)
	}
	if i, err = infra.InstanceByID(c.Context(), i.ID); err != nil || i == nil {
		return broken(c, where, err)
	}
	p := &infra.Provision{
		Instance: i, Email: email, Name: name, HashedName: util.Rehash(name, i.Hash), Image: image, Environment: env, Project: project,
		Gitlab: g, GenerateDNS: generate, Debug: c.Payload()["debug"], Centralized: infra.CIKeep,
	}
	answer := created(c, i, p, nil)
	p.Start(c.Context())
	return answer
}
