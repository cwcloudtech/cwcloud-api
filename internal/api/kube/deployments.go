package kube

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"cwcloud-api/internal/db"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/k8s"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/templates"
	"cwcloud-api/internal/util"
	"cwcloud-api/internal/web"
)

// koMessage is the error of the deployments, whose text is under "message".
func koMessage(c *web.Ctx, status int, message, i18nCode string) web.Response {
	return web.JSON(status, py.Obj{{K: "status", V: "ko"}, {K: "message", V: message}, {K: "i18n_code", V: i18nCode}, {K: "cid", V: c.CID()}})
}

func namespaceOf(d *models.Deployment) string { return d.Name + "-" + d.Hash }

func getAllDeployments(c *web.Ctx) web.Response {
	where, args := "WHERE user_id = $1", []any{c.User.ID}
	if py.Val(c.User.IsAdmin) {
		where, args = "", nil
	}
	deployments, err := db.List[models.Deployment](c.Context(), where, args...)
	if err != nil {
		return web.Fail(err)
	}
	out := []any{}
	for _, d := range deployments {
		o := models.Alchemy(d)
		o["namespace"] = namespaceOf(d)
		out = append(out, o)
	}
	return web.OK(out)
}

// owned finds a deployment which the caller can get or delete.
func owned(c *web.Ctx, action string) (*models.Deployment, *web.Response) {
	refuse := func(r web.Response) (*models.Deployment, *web.Response) { return nil, &r }
	d, err := db.First[models.Deployment](c.Context(), "WHERE id = $1", c.Int("deployment_id"))
	if err != nil {
		return refuse(web.Fail(err))
	}
	if d == nil {
		return refuse(koMessage(c, http.StatusNotFound, "deployment not found", "deployment_not_found"))
	}
	if d.UserID != c.User.ID && !py.Val(c.User.IsAdmin) {
		return refuse(koMessage(c, http.StatusForbidden, "you don't have permission to "+action+" this deployment", "no_premission_for_deployment"))
	}
	return d, nil
}

func getDeploymentById(c *web.Ctx) web.Response {
	ctx := c.Context()
	d, refusal := owned(c, "get")
	if refusal != nil {
		return *refusal
	}
	cluster, err := clusterByID(ctx, d.ClusterID)
	if err != nil {
		return web.Fail(err)
	}
	client, err := connect(ctx, cluster)
	if err != nil {
		return web.Fail(err)
	}
	defer client.Close()
	pods, err := client.List(ctx, k8s.Path("api", "v1", "namespaces", namespaceOf(d), "pods"))
	var unreachable *k8s.ConnectionError
	if errors.As(err, &unreachable) {
		logger.Warnf(ctx, "[kubernetes] %v", err)
		return koMessage(c, http.StatusInternalServerError, "couldn't connect to the cluster", "can_not_connect_to_cluster")
	}
	if err != nil {
		return web.Fail(err)
	}
	project, err := db.First[models.Project](ctx, "WHERE id = $1", d.ProjectID)
	if err != nil {
		return web.Fail(err)
	}
	env, err := db.First[models.Environment](ctx, "WHERE id = $1", d.EnvID)
	if err != nil {
		return web.Fail(err)
	}
	if project == nil || env == nil {
		return web.Fail(errors.New("the project or the environment of the deployment is missing"))
	}
	podsOut, containers := []any{}, []any{}
	for _, pod := range pods {
		name := k8s.Str(pod, "metadata", "name")
		status := k8s.At(pod, "status", "phase")
		specs := k8s.Items(pod, "spec", "containers")
		for i, state := range k8s.Items(pod, "status", "containerStatuses") {
			if i >= len(specs) {
				break
			}
			if waiting := k8s.At(state, "state", "waiting"); waiting != nil {
				status = k8s.At(waiting, "reason")
			}
			in := func(s string) bool { return k8s.At(state, "state", s) != nil }
			containers = append(containers, py.Obj{
				{K: "id", V: k8s.Str(specs[i], "name") + name},
				{K: "name", V: k8s.At(specs[i], "name")},
				{K: "image", V: k8s.At(specs[i], "image")},
				{K: "started", V: k8s.At(state, "started")},
				{K: "restart_count", V: k8s.At(state, "restartCount")},
				{K: "state", V: py.Obj{{K: "running", V: in("running")}, {K: "terminated", V: in("terminated")}, {K: "waiting", V: in("waiting")}}},
			})
		}
		podsOut = append(podsOut, py.Obj{
			{K: "id", V: name + d.Name},
			{K: "name", V: name},
			{K: "status", V: status},
			{K: "ip", V: k8s.At(pod, "status", "podIP")},
			{K: "start_time", V: timestamp(k8s.At(pod, "status", "startTime"))},
		})
	}
	return web.OK(py.Obj{
		{K: "name", V: d.Name},
		{K: "namespace", V: namespaceOf(d)},
		{K: "pods", V: podsOut},
		{K: "containers", V: containers},
		{K: "project", V: py.Obj{{K: "id", V: d.ProjectID}, {K: "name", V: project.Name}}},
		{K: "environment", V: py.Obj{{K: "id", V: d.EnvID}, {K: "name", V: env.Name}}},
	})
}

func deleteDeploymentById(c *web.Ctx) web.Response {
	ctx := c.Context()
	d, refusal := owned(c, "delete")
	if refusal != nil {
		return *refusal
	}
	cluster, err := clusterByID(ctx, d.ClusterID)
	if err != nil {
		return web.Fail(err)
	}
	client, deleted := (*k8s.Client)(nil), false
	if client, err = connect(ctx, cluster); err == nil {
		defer client.Close()
		_, err = client.Do(ctx, http.MethodDelete, k8s.Path("apis", "helm.toolkit.fluxcd.io", "v2beta2", "namespaces", "flux-system", "helmreleases", namespaceOf(d)+"-release"), "", nil)
		deleted = err == nil || k8s.IsNotFound(err)
	}
	if !deleted {
		logger.Errorf(ctx, "[Kubernetes][delete_deployment] Error deleting the release: %v", err)
	}
	if _, err := db.Delete[models.Deployment](context.WithoutCancel(ctx), "WHERE id = $1", d.ID); err != nil {
		return web.Fail(err)
	}
	if !deleted {
		return koMessage(c, http.StatusOK, "couldn't delete deployment from the cluster, but it was deleted from the database", "can_not_delete_deployment_from_cluster")
	}
	if _, err := client.Do(ctx, http.MethodDelete, k8s.Path("api", "v1", "namespaces", namespaceOf(d)), "", nil); err != nil {
		logger.Errorf(ctx, "[Kubernetes][delete_deployment] Error deleting namespace: %v", err)
	}
	return done("deployment deleted")
}

func createDeployment(c *web.Ctx) web.Response {
	ctx := c.Context()
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		EnvID       int64  `json:"env_id"`
		ClusterID   int64  `json:"cluster_id"`
		ProjectID   int64  `json:"project_id"`
	}
	if err := c.Bind(&in); err != nil {
		return web.Fail(err)
	}
	env, err := db.First[models.Environment](ctx, "WHERE id = $1", in.EnvID)
	if err != nil {
		return web.Fail(err)
	}
	if env == nil {
		return koMessage(c, http.StatusNotFound, "environment not found", "environment_not_found")
	}
	project, err := db.First[models.Project](ctx, "WHERE id = $1", in.ProjectID)
	if err != nil {
		return web.Fail(err)
	}
	if project == nil {
		return koMessage(c, http.StatusNotFound, "project not found", "project_not_found")
	}
	other, err := db.First[models.Deployment](ctx, "WHERE project_id = $1", project.ID)
	if err != nil {
		return web.Fail(err)
	}
	if other != nil && other.EnvID != in.EnvID {
		return koMessage(c, http.StatusBadRequest, "can't select a different environment for this project", "can_not_selecte_environment_for_project")
	}
	cluster, err := clusterByID(ctx, in.ClusterID)
	if err != nil {
		return web.Fail(err)
	}
	if cluster == nil {
		return koMessage(c, http.StatusNotFound, "cluster not found", "region_not_exist")
	}

	d := &models.Deployment{
		Name: strings.ToLower(in.Name), Description: &in.Description, Hash: util.RandomBytes(6), CreatedAt: py.NowISO(),
		ClusterID: in.ClusterID, ProjectID: in.ProjectID, EnvID: in.EnvID, UserID: c.User.ID,
	}
	payload, err := py.DecodeOrdered(c.Raw)
	if err != nil {
		return web.Fail(err)
	}
	if err := pushCharts(ctx, project, env, d, k8s.At(payload, "args")); err != nil {
		var template *jinja.Error
		if errors.Is(err, errSettings) || errors.As(err, &template) && strings.HasPrefix(template.Class, "Template") {
			return web.Fail(err)
		}
		// python goes on as well: flux waits for the charts
		logger.Errorf(ctx, "[kubernetes] error pushing charts: %v", err)
	}
	if err := installRelease(ctx, cluster, project, namespaceOf(d)); err != nil {
		return web.Fail(err)
	}
	if err := db.Insert(ctx, d); err != nil {
		return web.Fail(err)
	}
	return web.JSON(http.StatusCreated, models.Alchemy(d))
}

// installRelease asks flux to follow the repository of the project.
func installRelease(ctx context.Context, cluster *models.Cluster, project *models.Project, name string) error {
	if project.GitUsername == nil || project.AccessToken == nil {
		return errors.New("the project has no git credentials")
	}
	client, err := connect(ctx, cluster)
	if err != nil {
		return err
	}
	defer client.Close()
	src, err := templates.Read("kubernetes/fluxgit/fluxgit.yaml.j2")
	if err != nil {
		return err
	}
	encode := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	manifests, err := jinja.Render(src, py.Dict{
		"git_username": encode(*project.GitUsername),
		"git_password": encode(*project.AccessToken),
		"git_url":      project.URL,
		"name":         name,
		"namespace":    name,
	})
	if err != nil {
		return err
	}
	return apply(ctx, client, []byte(manifests))
}
