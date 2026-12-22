package kube

import (
	"context"
	"errors"
	"net/http"

	"cwcloud-api/internal/gitlab"
	"cwcloud-api/internal/jinja"
	"cwcloud-api/internal/k8s"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/pyyaml"
	"cwcloud-api/internal/templates"
	"cwcloud-api/internal/web"
)

type kindOf struct{ apiVersion, kind string }

// The kinds which are handled by the admin endpoints.
var objectKinds = map[string]kindOf{
	"service":   {"v1", "Service"},
	"ingress":   {"networking.k8s.io/v1", "Ingress"},
	"configmap": {"v1", "ConfigMap"},
	"secret":    {"v1", "Secret"},
}

// The kinds which can be updated: only the API version is imposed.
var updatedVersions = map[string]string{
	"service":           "v1",
	"deployment":        "apps/v1",
	"service-account":   "v1",
	"hpod-autoscaler":   "autoscaling/v1",
	"ingress":           "networking.k8s.io/v1",
	"configmap":         "v1",
	"persistent-volume": "v1",
	"secret":            "v1",
}

// list answers the collection of a cluster, one entry per item.
func list(c *web.Ctx, path string, entry func(item any) any) web.Response {
	ctx := c.Context()
	cluster, err := clusterByID(ctx, c.Int("cluster_id"))
	if err != nil {
		return web.Fail(err)
	}
	client, err := connect(ctx, cluster)
	if err != nil {
		return web.Fail(err)
	}
	defer client.Close()
	items, err := client.List(ctx, path)
	if err != nil {
		return web.Fail(err)
	}
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = entry(item)
	}
	return web.OK(out)
}

func created(item any) any { return timestamp(k8s.At(item, "metadata", "creationTimestamp")) }

func named(item any, more ...py.KV) py.Obj {
	return append(py.Obj{{K: "name", V: k8s.At(item, "metadata", "name")}, {K: "namespace", V: k8s.At(item, "metadata", "namespace")}}, more...)
}

func getServices(c *web.Ctx) web.Response {
	return list(c, "/api/v1/services", func(s any) any {
		targets := []any{}
		for _, p := range k8s.Items(s, "spec", "ports") {
			targets = append(targets, py.Obj{
				{K: "app_protocol", V: k8s.At(p, "appProtocol")},
				{K: "name", V: k8s.At(p, "name")},
				{K: "node_port", V: k8s.At(p, "nodePort")},
				{K: "port", V: k8s.At(p, "port")},
				{K: "protocol", V: k8s.At(p, "protocol")},
				{K: "target_port", V: k8s.At(p, "targetPort")},
			})
		}
		return named(s,
			py.KV{K: "type", V: k8s.At(s, "spec", "type")},
			py.KV{K: "selectors", V: k8s.At(s, "spec", "selector")},
			py.KV{K: "targets", V: targets},
			py.KV{K: "creation_date", V: created(s)})
	})
}

func getGeneralServices(c *web.Ctx) web.Response {
	return list(c, "/api/v1/services", func(s any) any { return named(s) })
}

func getGeneralNamespaces(c *web.Ctx) web.Response {
	return list(c, "/api/v1/namespaces", func(n any) any { return k8s.At(n, "metadata", "name") })
}

func getConfigMaps(c *web.Ctx) web.Response {
	return list(c, "/api/v1/configmaps", func(m any) any {
		keys := []any{}
		data, _ := k8s.At(m, "data").(py.Obj)
		for _, kv := range data {
			keys = append(keys, kv.K)
		}
		return named(m, py.KV{K: "data_type", V: keys}, py.KV{K: "creation_date", V: created(m)})
	})
}

func getIngresses(c *web.Ctx) web.Response {
	return list(c, "/apis/networking.k8s.io/v1/ingresses", func(i any) any {
		targets := []any{}
		for _, rule := range k8s.Items(i, "spec", "rules") {
			first := k8s.At(rule, "http", "paths", 0)
			path := k8s.At(first, "path")
			if first != nil {
				path = orElse(path, "/")
			}
			targets = append(targets, py.Obj{
				{K: "host", V: k8s.At(rule, "host")},
				{K: "target_service", V: k8s.At(first, "backend", "service", "name")},
				{K: "target_service_port", V: k8s.At(first, "backend", "service", "port", "number")},
				{K: "path", V: path},
				{K: "path_type", V: k8s.At(first, "pathType")},
			})
		}
		return named(i,
			py.KV{K: "creation_date", V: created(i)},
			py.KV{K: "ingressClassName", V: orElse(k8s.At(i, "spec", "ingressClassName"), "")},
			py.KV{K: "targets", V: targets})
	})
}

func getSecrets(c *web.Ctx) web.Response {
	return list(c, "/api/v1/secrets", func(s any) any {
		return named(s, py.KV{K: "creation_date", V: created(s)}, py.KV{K: "type", V: k8s.At(s, "type")})
	})
}

func getGeneralIngressClasses(c *web.Ctx) web.Response {
	return list(c, "/apis/networking.k8s.io/v1/ingressclasses", func(i any) any {
		parameters := k8s.At(i, "spec", "parameters")
		if parameters == nil {
			parameters = []any{}
		}
		return py.Obj{
			{K: "name", V: k8s.At(i, "metadata", "name")},
			{K: "controller", V: k8s.At(i, "spec", "controller")},
			{K: "parameters", V: parameters},
			{K: "creation_date", V: created(i)},
		}
	})
}

func getPods(c *web.Ctx) web.Response {
	return list(c, "/api/v1/pods", func(p any) any {
		containers := []any{}
		for _, container := range k8s.Items(p, "spec", "containers") {
			ready := false
			for _, s := range k8s.Items(p, "status", "containerStatuses") {
				ready = ready || (k8s.At(s, "name") == k8s.At(container, "name") && k8s.At(s, "ready") == true)
			}
			containers = append(containers, py.Obj{{K: "name", V: k8s.At(container, "name")}, {K: "image", V: k8s.At(container, "image")}, {K: "ready", V: ready}})
		}
		return named(p,
			py.KV{K: "status", V: k8s.At(p, "status", "phase")},
			py.KV{K: "ip", V: orElse(k8s.At(p, "status", "podIP"), "N/A")},
			py.KV{K: "start_time", V: created(p)},
			py.KV{K: "containers", V: containers})
	})
}

type object struct{ kind, clusterID, name, namespace string }

// jsonField is the object of a form, which is sent in JSON.
func jsonField(c *web.Ctx) (any, *web.Response) {
	raw := py.AsStr(c.Payload()["object"])
	v, err := py.Decode([]byte(raw))
	if err == nil {
		return v, nil
	}
	cause, _ := py.JSONError([]byte(raw))
	r := web.Detail(http.StatusUnprocessableEntity, []any{py.Obj{
		{K: "type", V: "json_invalid"}, {K: "loc", V: []any{"body", "object"}}, {K: "msg", V: "Invalid JSON: " + cause}, {K: "input", V: raw}, {K: "ctx", V: py.Obj{{K: "error", V: cause}}},
	}})
	return nil, &r
}

// objectOf reads an object from a payload: every field is a text, and mandatory.
func objectOf(v any) (o object, err error) {
	d, _ := v.(py.Dict)
	for k, dst := range map[string]*string{"kind": &o.kind, "cluster_id": &o.clusterID, "name": &o.name, "namespace": &o.namespace} {
		s, ok := d[k].(string)
		if !ok {
			return o, errors.New("the object has no valid " + k)
		}
		*dst = s
	}
	return o, nil
}

func dynamicOf(ctx context.Context, clusterID string) (*k8s.Dynamic, error) {
	cluster, err := clusterByText(ctx, clusterID)
	if err != nil {
		return nil, err
	}
	client, err := connect(ctx, cluster)
	if err != nil {
		return nil, err
	}
	return client.NewDynamic(ctx)
}

// refused answers the message of the API server.
func refused(c *web.Ctx, err error) web.Response {
	var e *k8s.APIError
	if !errors.As(err, &e) {
		return web.Fail(err)
	}
	message, err := e.Message()
	if err != nil {
		return web.Fail(err)
	}
	return c.KO(http.StatusBadRequest, message, "error_while_create_object")
}

func done(message string) web.Response {
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "message", V: message}})
}

var shownMetadata = map[string]bool{"name": true, "namespace": true, "labels": true, "annotations": true, "finalizers": true, "uid": true}

func getObjectYaml(c *web.Ctx) web.Response {
	ctx := c.Context()
	kind, ok := objectKinds[c.Str("kind")]
	if !ok {
		return c.KO(http.StatusBadRequest, "object kind is not supported", "project_name_missing")
	}
	if c.Str("name") == "" {
		return c.KO(http.StatusBadRequest, "name is required", "project_name_missing")
	}
	cluster, err := clusterByID(ctx, c.Int("cluster_id"))
	if err != nil {
		return web.Fail(err)
	}
	client, err := connect(ctx, cluster)
	if err != nil {
		return web.Fail(err)
	}
	defer client.Close()
	dynamic, err := client.NewDynamic(ctx)
	if err != nil {
		return web.Fail(err)
	}
	found, err := dynamic.Read(ctx, kind.apiVersion, kind.kind, c.Str("namespace"), c.Str("name"))
	if err != nil {
		return refused(c, err)
	}
	o, _ := found.(py.Obj)
	for i, kv := range o {
		metadata, isObj := kv.V.(py.Obj)
		if kv.K != "metadata" || !isObj {
			continue
		}
		kept := py.Obj{}
		for _, m := range metadata {
			if shownMetadata[m.K] {
				kept = append(kept, m)
			}
		}
		o[i].V = kept
	}
	return web.Bytes(http.StatusOK, "text/plain; charset=utf-8", []byte(pyyaml.Dump(o)))
}

func updateObjectYaml(c *web.Ctx) web.Response {
	ctx := c.Context()
	field, invalid := jsonField(c)
	if invalid != nil {
		return *invalid
	}
	o, err := objectOf(field)
	if err != nil {
		return web.Fail(err)
	}
	cluster, err := clusterByText(ctx, o.clusterID)
	if err != nil {
		return web.Fail(err)
	}
	if cluster == nil {
		return web.JSON(http.StatusNotFound, py.Obj{{K: "status", V: "ko"}, {K: "message", V: "Cluster not found"}, {K: "cid", V: c.CID()}})
	}
	upload, err := c.File("yaml_file")
	if err == nil && upload == nil {
		err = errors.New("no yaml_file in the form")
	}
	if err != nil {
		return web.Fail(err)
	}
	manifest, err := pyyaml.LoadJSON(upload.Content)
	if err != nil {
		return web.Fail(err)
	}
	version, ok := updatedVersions[o.kind]
	if !ok || k8s.At(manifest, "metadata", "namespace") == nil {
		return web.Fail(errors.New("the kind isn't supported or the manifest has no namespace"))
	}
	client, err := connect(ctx, cluster)
	if err != nil {
		return web.Fail(err)
	}
	defer client.Close()
	dynamic, err := client.NewDynamic(ctx)
	if err != nil {
		return web.Fail(err)
	}
	if err := dynamic.Replace(ctx, version, k8s.Str(manifest, "kind"), o.namespace, o.name, manifest); err != nil {
		return refused(c, err)
	}
	return done("Successfully updated object")
}

func deleteObjectFromCluster(c *web.Ctx) web.Response {
	ctx := c.Context()
	o, err := objectOf(c.Body)
	if err != nil {
		return web.Fail(err)
	}
	kind, ok := objectKinds[o.kind]
	if !ok {
		return web.Fail(errors.New("object kind is not supported"))
	}
	dynamic, err := dynamicOf(ctx, o.clusterID)
	if err != nil {
		return web.Fail(err)
	}
	defer dynamic.Close()
	if err := dynamic.Remove(ctx, kind.apiVersion, kind.kind, o.namespace, o.name); err != nil {
		return web.Fail(err)
	}
	return done("Successfully deleted object")
}

func addObject(c *web.Ctx) web.Response {
	ctx := c.Context()
	ko := func(status int, message string) web.Response { return c.KO(status, message, "project_name_missing") }
	field, invalid := jsonField(c)
	if invalid != nil {
		return *invalid
	}
	d, _ := field.(py.Dict)
	clusterID, okID := d["cluster_id"].(string)
	kindName, okKind := d["kind"].(string)
	if !okID || !okKind {
		return web.Fail(errors.New("the object needs a cluster_id and a kind"))
	}
	cluster, err := clusterByText(ctx, clusterID)
	if err != nil {
		return web.Fail(err)
	}
	if cluster == nil {
		return ko(http.StatusNotFound, "Cluster doesn't exist")
	}
	file, err := kubeconfigOf(ctx, cluster)
	if err != nil {
		return web.Fail(err)
	}
	if file == nil {
		return ko(http.StatusNotFound, "You don't have any project linked with the mentioned id")
	}
	kind, ok := objectKinds[kindName]
	if !ok {
		return ko(http.StatusBadRequest, "object kind is not supported")
	}
	upload, err := c.File("object_file")
	if err == nil && upload == nil {
		err = errors.New("no object_file in the form")
	}
	if err != nil {
		return web.Fail(err)
	}
	values, err := pyyaml.Load(upload.Content)
	if err != nil {
		return web.Fail(err)
	}
	fields, _ := values.(py.Obj)
	for _, k := range []string{"name", "namespace"} {
		if _, ok := fields.Dict()[k]; !ok {
			return web.Fail(errors.New("the values have no " + k))
		}
	}
	for _, k := range []string{"namespace", "name"} {
		if py.IsEmpty(fields.Get(k)) {
			return ko(http.StatusBadRequest, k+" is required")
		}
		if _, ok := fields.Get(k).(string); !ok {
			return web.Fail(errors.New("the " + k + " must be a text"))
		}
	}
	src, err := templates.Read("kubernetes/cluster_management/" + kindName + ".j2")
	if err != nil {
		return web.Fail(err)
	}
	rendered, err := jinja.RenderOrdered(src, fields)
	if err != nil {
		return web.Fail(err)
	}
	manifest, err := pyyaml.LoadJSON([]byte(rendered))
	if err != nil {
		return web.Fail(err)
	}
	client, err := k8s.New(ctx, file.Content)
	if err != nil {
		return web.Fail(err)
	}
	defer client.Close()
	dynamic, err := client.NewDynamic(ctx)
	if err != nil {
		return web.Fail(err)
	}
	if err := dynamic.Create(ctx, kind.apiVersion, k8s.Str(manifest, "kind"), k8s.Str(manifest, "metadata", "namespace"), manifest); err != nil {
		return refused(c, err)
	}
	return done("Manifest successfully added")
}

func getTemplateValues(c *web.Ctx) web.Response {
	content, err := gitlab.ReadFile(c.Context(), gitlab.HelmChartsRepoID, "objects-management-values/"+c.Str("kind")+".yaml", "main", gitlab.Token, gitlab.Host(gitlab.HelmChartsRepoURL))
	if err != nil {
		return web.Fail(err)
	}
	return web.Bytes(http.StatusOK, "text/plain; charset=utf-8", []byte(content))
}
