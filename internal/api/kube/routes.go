package kube

import (
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countK8sDeployment = obs.NewCounter("k8s_deployment_api", "K8S deployment API counter")
	countK8sCluster    = obs.NewCounter("k8s_cluster_api", "K8S cluster API counter")
	countAdmK8sCluster = obs.NewCounter("adm_k8s_cluster_api", "Admin K8S cluster API counter")
	countAdmK8sObject  = obs.NewCounter("adm_k8s_object_api", "Admin K8S object API counter")
)

// Routes are the endpoints of the package. Their parameters and payloads are described
// in internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{
		{Method: "POST", Path: "/kubernetes/deployment", Guards: []web.Guard{web.CurrentUser, web.K8sAPI}, Span: "k8s-deployment", Counter: countK8sDeployment, Handler: createDeployment},
		{Method: "GET", Path: "/kubernetes/deployment", Guards: []web.Guard{web.CurrentUser, web.K8sAPI}, Span: "k8s-deployment", Counter: countK8sDeployment, Action: "all", Handler: getAllDeployments},
		{Method: "GET", Path: "/kubernetes/deployment/{deployment_id}", Guards: []web.Guard{web.CurrentUser, web.K8sAPI}, Span: "k8s-deployment", Counter: countK8sDeployment, Handler: getDeploymentById},
		{Method: "DELETE", Path: "/kubernetes/deployment/{deployment_id}", Guards: []web.Guard{web.CurrentUser, web.K8sAPI}, Span: "k8s-deployment", Counter: countK8sDeployment, Handler: deleteDeploymentById},

		{Method: "GET", Path: "/kubernetes/cluster", Guards: []web.Guard{web.Active, web.K8sAPI}, Span: "k8s-cluster", Counter: countK8sCluster, Action: "all", Handler: clusterGetClusters},

		{Method: "POST", Path: "/admin/kubernetes/cluster", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-cluster", Counter: countAdmK8sCluster, Handler: uploadKubeconfig},
		{Method: "GET", Path: "/admin/kubernetes/cluster", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-cluster", Counter: countAdmK8sCluster, Action: "all", Handler: adminClusterGetClusters},
		{Method: "GET", Path: "/admin/kubernetes/cluster/{kube_id}", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-cluster", Counter: countAdmK8sCluster, Handler: getClustersByKubeconfig},
		{Method: "GET", Path: "/admin/kubernetes/cluster/{cluster_id}/info", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-cluster", Counter: countAdmK8sCluster, Action: "info", Handler: getClusterInfo},
		{Method: "DELETE", Path: "/admin/kubernetes/cluster/{cluster_id}", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-cluster", Counter: countAdmK8sCluster, Handler: deleteCluster},

		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/services", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "svc", Handler: getServices},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/configMaps", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "cm", Handler: getConfigMaps},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/ingresses", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "ingress", Handler: getIngresses},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/secrets", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "secret", Handler: getSecrets},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/general/services", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "gensvc", Handler: getGeneralServices},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/general/namespaces", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "ns", Handler: getGeneralNamespaces},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/general/ingressClasses", Guards: []web.Guard{web.Admin}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "ingressclass", Handler: getGeneralIngressClasses},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/pods", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "pod", Handler: getPods},
		{Method: "GET", Path: "/admin/kubernetes/object/cluster/{cluster_id}/yaml", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Handler: getObjectYaml},
		{Method: "PUT", Path: "/admin/kubernetes/object/cluster/yaml", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Handler: updateObjectYaml},
		{Method: "DELETE", Path: "/admin/kubernetes/object", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Handler: deleteObjectFromCluster},
		{Method: "POST", Path: "/admin/kubernetes/object", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Handler: addObject},
		{Method: "GET", Path: "/admin/kubernetes/object/templates/values", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-k8s-object", Counter: countAdmK8sObject, Action: "template", Handler: getTemplateValues},
	}
}
