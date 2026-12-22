package kube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"cwcloud-api/internal/config"
	"cwcloud-api/internal/db"
	"cwcloud-api/internal/k8s"
	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/models"
	"cwcloud-api/internal/py"
	"cwcloud-api/internal/pyyaml"
	"cwcloud-api/internal/web"
)

const fluxURL = "https://github.com/fluxcd/flux2/releases/latest/download/install.yaml"

var errNoCluster = errors.New("cluster not found")

func clusterByID(ctx context.Context, id int64) (*models.Cluster, error) {
	return db.First[models.Cluster](ctx, "WHERE id = $1", id)
}

// clusterByText reads an id which comes from a payload.
func clusterByText(ctx context.Context, id string) (*models.Cluster, error) {
	return db.First[models.Cluster](ctx, "WHERE id = $1::text::integer", id)
}

func kubeconfigOf(ctx context.Context, cluster *models.Cluster) (*models.KubeConfigFile, error) {
	return db.First[models.KubeConfigFile](ctx, "WHERE id = $1", cluster.KubeconfigFileID)
}

// connect is the client of a cluster which must exist.
func connect(ctx context.Context, cluster *models.Cluster) (*k8s.Client, error) {
	if cluster == nil {
		return nil, errNoCluster
	}
	file, err := kubeconfigOf(ctx, cluster)
	if err != nil {
		return nil, err
	}
	if file == nil {
		return nil, errors.New("kubeconfig file not found")
	}
	return k8s.New(ctx, file.Content)
}

// timestamp is a date of kubernetes, nil when there's none.
func timestamp(v any) any {
	t, err := time.Parse(time.RFC3339Nano, py.AsStr(v))
	if err != nil {
		return nil
	}
	return t.Format("2006-01-02T15:04:05.000000")
}

func orElse(v any, def string) any {
	if py.AsStr(v) == "" {
		return def
	}
	return v
}

func clusterGetClusters(c *web.Ctx) web.Response {
	clusters, err := db.List[models.Cluster](c.Context(), "")
	if err != nil {
		return web.Fail(err)
	}
	out := []any{}
	for _, cluster := range clusters {
		out = append(out, py.Obj{{K: "id", V: cluster.ID}, {K: "name", V: cluster.Name}})
	}
	return web.OK(out)
}

func adminClusterGetClusters(c *web.Ctx) web.Response {
	clusters, err := db.List[models.Cluster](c.Context(), "WHERE kubeconfig_file_id IN (SELECT id FROM k8s_kubeconfig_files)")
	if err != nil {
		return web.Fail(err)
	}
	return web.OK(models.AlchemyList(clusters))
}

func getClustersByKubeconfig(c *web.Ctx) web.Response {
	clusters, err := db.List[models.Cluster](c.Context(), "WHERE kubeconfig_file_id = $1", c.Int("kube_id"))
	if err != nil {
		return web.Fail(err)
	}
	if len(clusters) == 0 {
		return c.KO(http.StatusNotFound, "clusters not found", "clusters_not_found")
	}
	return web.OK(models.AlchemyList(clusters))
}

func deleteCluster(c *web.Ctx) web.Response {
	n, err := db.Delete[models.Cluster](c.Context(), "WHERE id = $1", c.Int("cluster_id"))
	if err != nil {
		return web.Fail(err)
	}
	if n == 0 {
		return c.KO(http.StatusNotFound, "cluster not found", "cluster_not_found")
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "message", V: "Cluster successfully deleted"}})
}

func getClusterInfo(c *web.Ctx) web.Response {
	ctx := c.Context()
	failed := func(err error) web.Response {
		logger.Errorf(ctx, "[get_cluster_infos] Failed to get cluster information: %v", err)
		return c.KO(http.StatusInternalServerError, "Failed to get cluster information: "+err.Error(), "cluster_info_failed")
	}
	cluster, err := clusterByID(ctx, c.Int("cluster_id"))
	if err != nil {
		return web.Fail(err)
	}
	if cluster == nil {
		return c.KO(http.StatusNotFound, "cluster not found", "cluster_not_found")
	}
	file, err := kubeconfigOf(ctx, cluster)
	if err != nil {
		return web.Fail(err)
	}
	if file == nil {
		return c.KO(http.StatusNotFound, "kubeconfig file not found", "kubeconfig_not_found")
	}
	client, err := k8s.New(ctx, file.Content)
	if err != nil {
		return failed(err)
	}
	defer client.Close()
	info, err := describe(ctx, client)
	if err != nil {
		return failed(err)
	}
	return web.OK(info)
}

// describe sums a cluster up: its pods, nodes and deployments.
func describe(ctx context.Context, client *k8s.Client) (py.Obj, error) {
	version, platform, err := client.Version(ctx)
	if err != nil {
		return nil, err
	}
	pods, err := client.List(ctx, "/api/v1/pods?watch=False")
	if err != nil {
		return nil, err
	}
	nodes, err := client.List(ctx, "/api/v1/nodes")
	if err != nil {
		return nil, err
	}
	metrics, err := client.Get(ctx, "/apis/metrics.k8s.io/v1beta1/nodes")
	if err != nil {
		return nil, err
	}
	maxPods, nodesOut := int64(0), []any{}
	for i, node := range nodes {
		usage := k8s.At(metrics, "items", i, "usage")
		if usage == nil {
			logger.Errorf(ctx, "[get_cluster_infos] Error processing node %d: no metrics", i)
			continue
		}
		if n := k8s.Str(node, "status", "allocatable", "pods"); n != "" {
			max, err := strconv.ParseInt(n, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid literal for int() with base 10: '%s'", n)
			}
			maxPods += max
		}
		nodesOut = append(nodesOut, py.Obj{
			{K: "name", V: k8s.At(node, "metadata", "name")},
			{K: "ip", V: orElse(k8s.At(node, "status", "addresses", 0, "address"), "N/A")},
			{K: "status", V: orElse(k8s.At(node, "status", "conditions", 3, "type"), "Unknown")},
			{K: "t_cpu", V: orElse(k8s.At(node, "status", "capacity", "cpu"), "N/A")},
			{K: "t_memory", V: orElse(k8s.At(node, "status", "capacity", "memory"), "N/A")},
			{K: "u_cpu", V: orElse(k8s.At(usage, "cpu"), "N/A")},
			{K: "u_memory", V: orElse(k8s.At(usage, "memory"), "N/A")},
		})
	}
	podsOut := []any{}
	for _, pod := range pods {
		if k8s.At(pod, "metadata") == nil || k8s.At(pod, "status") == nil {
			continue
		}
		podsOut = append(podsOut, py.Obj{
			{K: "name", V: k8s.At(pod, "metadata", "name")},
			{K: "namespace", V: k8s.At(pod, "metadata", "namespace")},
			{K: "ip", V: orElse(k8s.At(pod, "status", "podIP"), "N/A")},
			{K: "status", V: orElse(k8s.At(pod, "status", "phase"), "Unknown")},
		})
	}
	deployments, err := client.List(ctx, "/apis/apps/v1/deployments")
	if err != nil {
		return nil, err
	}
	deploymentsOut := []any{}
	for _, d := range deployments {
		if k8s.At(d, "metadata") == nil || k8s.At(d, "status") == nil {
			continue
		}
		deploymentsOut = append(deploymentsOut, py.Obj{
			{K: "name", V: k8s.At(d, "metadata", "name")},
			{K: "namespace", V: k8s.At(d, "metadata", "namespace")},
			{K: "replicas", V: k8s.At(d, "status", "replicas")},
			{K: "available_replicas", V: k8s.At(d, "status", "availableReplicas")},
			{K: "ready_replicas", V: k8s.At(d, "status", "readyReplicas")},
			{K: "updated_replicas", V: k8s.At(d, "status", "updatedReplicas")},
			{K: "age", V: timestamp(k8s.At(d, "metadata", "creationTimestamp"))},
		})
	}
	namespaces, err := client.List(ctx, "/api/v1/namespaces")
	if err != nil {
		return nil, err
	}
	return py.Obj{
		{K: "server_info", V: py.Obj{{K: "version", V: version}, {K: "platform", V: platform}}},
		{K: "pods", V: podsOut},
		{K: "nodes", V: nodesOut},
		{K: "max_pods", V: maxPods},
		{K: "total_namespaces", V: len(namespaces)},
		{K: "deployments", V: deploymentsOut},
	}, nil
}

func uploadKubeconfig(c *web.Ctx) web.Response {
	ctx := c.Context()
	upload, err := c.File("kubeconfig")
	if err != nil {
		return web.Fail(err)
	}
	if upload == nil {
		return web.Fail(errors.New("no kubeconfig in the form"))
	}
	file := &models.KubeConfigFile{Content: upload.Content, OwnerID: c.User.ID, CreatedAt: py.NowISO()}
	if err := db.Insert(ctx, file); err != nil {
		return web.Fail(err)
	}
	if err := saveClusters(ctx, file); err != nil {
		logger.Warnf(ctx, "[kubernetes] the kubeconfig file is refused: %v", err)
		// the clusters go with the file
		if _, err := db.Delete[models.KubeConfigFile](context.WithoutCancel(ctx), "WHERE id = $1", file.ID); err != nil {
			return web.Fail(err)
		}
		return c.KO(http.StatusBadRequest, "please verify the kubeconfig file", "verify_kubeconfig_file")
	}
	return web.OK(py.Obj{{K: "status", V: "ok"}, {K: "message", V: "kubeconfig successfully uploaded"}, {K: "file_id", V: file.ID}})
}

// saveClusters adds the clusters of the file, and installs flux in the current one.
func saveClusters(ctx context.Context, file *models.KubeConfigFile) error {
	client, err := k8s.New(ctx, file.Content)
	if err != nil {
		return err
	}
	defer client.Close()
	version, platform, err := client.Version(ctx)
	if err != nil {
		return err
	}
	for _, v := range k8s.Items(client.Config, "clusters") {
		cluster := &models.Cluster{Name: k8s.Str(v, "name"), KubeconfigFileID: file.ID, Version: version, Platform: platform, CreatedAt: py.NowISO()}
		if err := db.Insert(ctx, cluster); err != nil {
			return err
		}
	}
	return installFlux(ctx, client)
}

func installFlux(ctx context.Context, client *k8s.Client) error {
	ctx2, cancel := context.WithTimeout(ctx, time.Duration(config.HTTPTimeout)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx2, http.MethodGet, fluxURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the manifests of flux can't be downloaded: %s", resp.Status)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	return apply(ctx, client, b)
}

// apply creates or updates the objects of a YAML stream.
func apply(ctx context.Context, client *k8s.Client, stream []byte) error {
	manifests, err := pyyaml.LoadAllJSON(stream)
	if err != nil {
		return err
	}
	dynamic, err := client.NewDynamic(ctx)
	if err != nil {
		return err
	}
	return dynamic.Apply(ctx, manifests)
}
