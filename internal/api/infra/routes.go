package infra

import (
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countPricing           = obs.NewCounter("pricing_api", "Pricing API counter")
	countProvider          = obs.NewCounter("provider_api", "Provider API counter")
	countDnsZones          = obs.NewCounter("dns_zones_api", "DNS zones API counter")
	countEnvironment       = obs.NewCounter("environment_api", "Environment API counter")
	countProject           = obs.NewCounter("project_api", "Project API counter")
	countInstance          = obs.NewCounter("instance_api", "Instance API counter")
	countInstanceType      = obs.NewCounter("instance_type_api", "Instance type API counter")
	countControl           = obs.NewCounter("control_api", "Control API counter")
	countBucket            = obs.NewCounter("bucket_api", "Bucket API counter")
	countRegistry          = obs.NewCounter("registry_api", "Registry API counter")
	countAdmEnvironment    = obs.NewCounter("adm_environment_api", "Admin environment API counter")
	countAdmK8sEnvironment = obs.NewCounter("adm_k8s_environment_api", "Admin K8S environment API counter")
	countAdmProject        = obs.NewCounter("adm_project_api", "Admin project API counter")
	countAdmInstance       = obs.NewCounter("adm_instance_api", "Admin instance API counter")
	countAdmBucket         = obs.NewCounter("adm_bucket_api", "Admin bucket API counter")
	countAdmRegistry       = obs.NewCounter("adm_registry_api", "Admin registry API counter")
	countAdmDns            = obs.NewCounter("adm_dns_api", "Admin dns API counter")
)

// Routes are the endpoints of the package. Their parameters and payloads are described
// in internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{
		{Method: "GET", Path: "/provider", Span: "provider", Counter: countProvider, Action: "all", Handler: getAllProviders},
		{Method: "GET", Path: "/provider/dns", Span: "provider", Counter: countProvider, Action: "all", Handler: getAllDnsProviders},
		{Method: "GET", Path: "/provider/{provider}/region", Span: "provider", Counter: countProvider, Action: "region", Handler: getProviderRegions},
		{Method: "GET", Path: "/provider/{provider}/instance", Span: "provider", Counter: countProvider, Action: "instance", Handler: getInstancesByProvider},
		{Method: "GET", Path: "/provider/{provider}/instance/{region}/{zone}", Span: "provider", Counter: countProvider, Action: "type", Handler: getProviderInstancesTypes},
		{Method: "GET", Path: "/provider/{provider}/instance/{region}/{zone}/pricing", Span: "provider", Counter: countProvider, Action: "pricing", Handler: getProviderInstancesPricing},
		{Method: "GET", Path: "/provider/{provider}/instance/{region}/{zone}/config", Span: "provider", Counter: countProvider, Action: "config", Handler: getProviderInstancesConfig},

		{Method: "GET", Path: "/dns_zones", Guards: []web.Guard{web.Active}, Span: "dns-zones", Counter: countDnsZones, Action: "all", Handler: getAllDnsZones},

		{Method: "GET", Path: "/environment/all", Guards: []web.Guard{web.Active}, Span: "env", Counter: countEnvironment, Action: "all", Handler: environmentGetAllEnvironments},
		{Method: "GET", Path: "/environment/{environment_id}", Guards: []web.Guard{web.Active}, Span: "env", Counter: countEnvironment, Handler: environmentGetEnvironmentById},

		{Method: "GET", Path: "/project", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Action: "all", Handler: projectGetAllProjects},
		{Method: "POST", Path: "/project", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Handler: addNewProject},
		{Method: "GET", Path: "/project/{projectId}", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Handler: projectGetProjectById},
		{Method: "DELETE", Path: "/project/{projectId}", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Handler: projectDeleteProjectById},
		{Method: "POST", Path: "/project/{project_id}/transfer", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Action: "move", Handler: transferProjectById},
		{Method: "GET", Path: "/project/name/{project_name}", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Action: "byname", Handler: getTheProjectByName},
		{Method: "DELETE", Path: "/project/name/{project_name}", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Action: "byname", Handler: deleteTheProjectByName},
		{Method: "GET", Path: "/project/url/{project_url:path}", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Action: "byurl", Handler: getTheProjectByUrl},
		{Method: "DELETE", Path: "/project/url/{project_url:path}", Guards: []web.Guard{web.Active}, Span: "project", Counter: countProject, Action: "byurl", Handler: deleteTheProjectByUrl},

		{Method: "GET", Path: "/instance/{provider}/{region}", Guards: []web.Guard{web.Active, web.DaasAPI}, Span: "instance", Counter: countInstance, Action: "all", Handler: instanceGetAllInstances},
		{Method: "GET", Path: "/instance/{provider}/{region}/{instance_id}", Guards: []web.Guard{web.Active, web.DaasAPI}, Span: "instance", Counter: countInstance, Handler: instanceGetInstanceById},
		{Method: "DELETE", Path: "/instance/{provider}/{region}/{instance_id}", Guards: []web.Guard{web.Active, web.DaasAPI}, Span: "instance", Counter: countInstance, Handler: deleteInstance},
		{Method: "PATCH", Path: "/instance/{provider}/{region}/{instance_id}", Guards: []web.Guard{web.Active, web.DaasAPI}, Span: "instance", Counter: countInstance, Handler: instanceUpdateInstanceById},
		{Method: "POST", Path: "/instance/{provider}/{region}/{zone}/attach/{project_id}", Guards: []web.Guard{web.Active, web.DaasAPI}, Span: "instance", Counter: countInstance, CountMethod: "get", Action: "attach", Handler: attachNewInstance},
		{Method: "POST", Path: "/instance/{provider}/{region}/{zone}/provision/{environment}", Guards: []web.Guard{web.Active, web.DaasAPI}, Span: "instance", Counter: countInstance, Handler: addNewInstance},

		{Method: "GET", Path: "/{provider}/instance_types", Span: "instance-types", Counter: countInstanceType, Handler: getInstanceTypes},

		{Method: "POST", Path: "/control/instance/{instance_id}", Span: "control", Counter: countControl, Handler: handleInstanceErrorCreation},
		{Method: "PATCH", Path: "/control/instance/{instance_id}", Guards: []web.Guard{web.Optional}, Span: "control", Counter: countControl, Handler: updateInstance},

		{Method: "GET", Path: "/bucket/{provider}/{region}/{bucketId}", Guards: []web.Guard{web.Active}, Span: "bucket", Counter: countBucket, Handler: get},
		{Method: "GET", Path: "/bucket/{provider}/{region}/{bucketId}/objects", Guards: []web.Guard{web.Active}, Span: "bucket", Counter: countBucket, Action: "objects", Handler: getBucketObjects},
		{Method: "GET", Path: "/bucket/{provider}/{region}/{bucketId}/download", Guards: []web.Guard{web.Active}, Span: "bucket", Counter: countBucket, Action: "download", Handler: getBucketDownload},
		{Method: "DELETE", Path: "/bucket/{provider}/{region}/{bucketId}", Guards: []web.Guard{web.Active}, Span: "bucket", Counter: countBucket, Handler: deleteBucket},
		{Method: "PATCH", Path: "/bucket/{provider}/{region}/{bucketId}", Guards: []web.Guard{web.Active}, Span: "bucket", Counter: countBucket, Handler: patchBucket},
		{Method: "GET", Path: "/bucket/{provider}/{region}", Guards: []web.Guard{web.Active}, Span: "bucket", Counter: countBucket, Action: "all", Handler: bucketGetAllBuckets},

		{Method: "GET", Path: "/registry/{provider}/{region}", Guards: []web.Guard{web.Active}, Span: "registry", Counter: countRegistry, CountMethod: "all", Handler: registryGetAllRegistries},
		{Method: "GET", Path: "/registry/{provider}/{region}/{registryId}", Guards: []web.Guard{web.Active}, Span: "registry", Counter: countRegistry, Handler: getRegistryInfo},
		{Method: "GET", Path: "/registry/{provider}/{region}/{registryId}/docker-login", Guards: []web.Guard{web.Active}, Span: "registry", Counter: countRegistry, Action: "docker-login", Handler: getRegistryLogin},
		{Method: "GET", Path: "/registry/{provider}/{region}/{registryId}/images", Guards: []web.Guard{web.Active}, Span: "registry", Counter: countRegistry, Action: "images", Handler: getRegistryImages},
		{Method: "GET", Path: "/registry/{provider}/{region}/{registryId}/images/versions", Guards: []web.Guard{web.Active}, Span: "registry", Counter: countRegistry, Action: "versions", Handler: getRegistryImageVersions},
		{Method: "DELETE", Path: "/registry/{provider}/{region}/{registryId}", Guards: []web.Guard{web.Active}, Span: "registry", Counter: countRegistry, Handler: deleteRegistry},
		{Method: "PATCH", Path: "/registry/{provider}/{region}/{registryId}", Guards: []web.Guard{web.Active}, Span: "registry", Counter: countRegistry, Handler: patchRegistryData},

		{Method: "GET", Path: "/admin/environment/roles", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Action: "template", Handler: getRoles},
		{Method: "GET", Path: "/admin/environment/all", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Action: "all", Handler: adminEnvironmentGetAllEnvironments},
		{Method: "GET", Path: "/admin/environment/{environment_id}/export", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Action: "export", Handler: exportEnvironmentById},
		{Method: "GET", Path: "/admin/environment/{environment_id}", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Handler: adminEnvironmentGetEnvironmentById},
		{Method: "PUT", Path: "/admin/environment/{environment_id}", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Handler: updateEnvironmentById},
		{Method: "DELETE", Path: "/admin/environment/{environment_id}", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Handler: deleteEnvironmentById},
		{Method: "POST", Path: "/admin/environment/import", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Action: "import", Handler: importEnvironment},
		{Method: "POST", Path: "/admin/environment", Guards: []web.Guard{web.Admin}, Span: "adm-env", Counter: countAdmEnvironment, Handler: addEnvironment},
		{Method: "POST", Path: "/admin/environment/kubernetes", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-env-k8s", Counter: countAdmK8sEnvironment, Handler: createK8sEnvironment},
		{Method: "GET", Path: "/admin/environment/kubernetes/charts", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-env-k8s", Counter: countAdmK8sEnvironment, Action: "template", Handler: getAvailableCharts},
		{Method: "GET", Path: "/admin/environment/kubernetes/{environment_id}", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-env-k8s", Counter: countAdmK8sEnvironment, Handler: getK8sEnvironmentById},
		{Method: "DELETE", Path: "/admin/environment/kubernetes/{environment_id}", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-env-k8s", Counter: countAdmK8sEnvironment, Handler: deleteK8sEnvironmentById},
		{Method: "PUT", Path: "/admin/environment/kubernetes/{environment_id}", Guards: []web.Guard{web.Admin, web.K8sAPI}, Span: "adm-env-k8s", Counter: countAdmK8sEnvironment, Handler: updateK8sEnvironmentById},

		{Method: "POST", Path: "/admin/project", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Handler: addProject},
		{Method: "GET", Path: "/admin/project", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Action: "all", Handler: adminProjectGetAllProjects},
		{Method: "POST", Path: "/admin/project/{project_id}/transfer", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Action: "move", Handler: transferProject},
		{Method: "GET", Path: "/admin/project/{project_id}", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Handler: adminProjectGetProjectById},
		{Method: "DELETE", Path: "/admin/project/{project_id}", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Handler: adminProjectDeleteProjectById},
		{Method: "GET", Path: "/admin/project/name/{project_name}", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Action: "byname", Handler: getProjectByName},
		{Method: "DELETE", Path: "/admin/project/name/{project_name}", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Action: "byname", Handler: deleteProjectByName},
		{Method: "GET", Path: "/admin/project/url/{project_url}", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Action: "byurl", Handler: getProjectByUrl},
		{Method: "DELETE", Path: "/admin/project/url/{project_url}", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Action: "byurl", Handler: deleteProjectByUrl},
		{Method: "GET", Path: "/admin/project/user/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-project", Counter: countAdmProject, Action: "byuser", Handler: getAllUserProjects},

		{Method: "POST", Path: "/admin/instance/{provider}/{region}/{zone}/provision/{environment}", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Handler: addInstance},
		{Method: "POST", Path: "/admin/instance/{provider}/{region}/{zone}/attach/{project_id}", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Action: "attach", Handler: attachInstance},
		{Method: "POST", Path: "/admin/instance/refresh/{instance_id}", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Action: "refresh", Handler: refreshInstance},
		{Method: "GET", Path: "/admin/instance/{instance_id}", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Handler: adminInstanceGetInstanceById},
		{Method: "DELETE", Path: "/admin/instance/{instance_id}", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Handler: deleteInstanceById},
		{Method: "PATCH", Path: "/admin/instance/{instance_id}", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Handler: adminInstanceUpdateInstanceById},
		{Method: "PATCH", Path: "/admin/instance/{instance_id}/type", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Handler: updateInstanceTypeById},
		{Method: "POST", Path: "/admin/instance/{instance_id}/activate", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Action: "activate", Handler: forceInstanceActive},
		{Method: "GET", Path: "/admin/instance/{provider}/{region}/all", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Action: "all", Handler: adminInstanceGetAllInstances},
		{Method: "GET", Path: "/admin/instance/{provider}/{region}/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-instance", Counter: countAdmInstance, Action: "byuser", Handler: getUserInstances},

		{Method: "GET", Path: "/admin/bucket/{provider}/{region}/all", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Action: "all", Handler: adminBucketGetAllBuckets},
		{Method: "GET", Path: "/admin/bucket/{provider}/{region}/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Action: "byuser", Handler: getAllBucketsByUserId},
		{Method: "POST", Path: "/admin/bucket/{provider}/{region}/provision", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Handler: createBucket},
		{Method: "POST", Path: "/admin/bucket/refresh/{bucket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Action: "refresh", Handler: refreshBucket},
		{Method: "GET", Path: "/admin/bucket/{bucket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Handler: getBucketById},
		{Method: "GET", Path: "/admin/bucket/{bucket_id}/objects", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Action: "objects", Handler: getBucketObjectsByID},
		{Method: "GET", Path: "/admin/bucket/{bucket_id}/download", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Action: "download", Handler: getBucketDownloadByID},
		{Method: "DELETE", Path: "/admin/bucket/{bucket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Handler: deleteBucketById},
		{Method: "PATCH", Path: "/admin/bucket/{bucket_id}", Guards: []web.Guard{web.Admin}, Span: "adm-bucket", Counter: countAdmBucket, Handler: updateBucketById},

		{Method: "POST", Path: "/admin/registry/{provider}/{region}/provision", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Handler: addRegistry},
		{Method: "GET", Path: "/admin/registry/{registry_id}", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Handler: getRegistryById},
		{Method: "GET", Path: "/admin/registry/{registry_id}/docker-login", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Action: "docker-login", Handler: getRegistryLoginById},
		{Method: "GET", Path: "/admin/registry/{registry_id}/images", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Action: "images", Handler: getRegistryImagesByID},
		{Method: "GET", Path: "/admin/registry/{registry_id}/images/versions", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Action: "versions", Handler: getRegistryImageVersionsByID},
		{Method: "DELETE", Path: "/admin/registry/{registry_id}", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Handler: deleteRegistryById},
		{Method: "PATCH", Path: "/admin/registry/{registry_id}", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Handler: updateRegistryById},
		{Method: "POST", Path: "/admin/registry/refresh/{registry_id}", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Action: "refresh", Handler: refreshRegistryById},
		{Method: "GET", Path: "/admin/registry/{provider}/{region}/all", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Action: "all", Handler: adminRegistryGetAllRegistries},
		{Method: "GET", Path: "/admin/registry/{provider}/{region}/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-registry", Counter: countAdmRegistry, Action: "byuser", Handler: getUserRegistries},

		{Method: "GET", Path: "/admin/dns/{provider}/dns_zones", Guards: []web.Guard{web.Admin}, Span: "adm-dns", Counter: countAdmDns, Action: "all", Handler: listDnsZones},
		{Method: "GET", Path: "/admin/dns/{provider}/list", Guards: []web.Guard{web.Admin}, Span: "adm-dns", Counter: countAdmDns, Action: "byuser", Handler: listDnsRecords},
		{Method: "POST", Path: "/admin/dns/{provider}/create", Guards: []web.Guard{web.Admin}, Span: "adm-dns", Counter: countAdmDns, Action: "byuser", Handler: createDnsRecord},
		{Method: "GET", Path: "/admin/dns/{provider}/create/{job_id}", Guards: []web.Guard{web.Admin}, Span: "adm-dns", Counter: countAdmDns, Action: "job", Handler: getDnsRecordJob},
		{Method: "PATCH", Path: "/admin/dns/{provider}/delete", Guards: []web.Guard{web.Admin}, Span: "adm-dns", Counter: countAdmDns, CountMethod: "delete", Action: "byuser", Handler: deleteDnsRecord},

		{Method: "GET", Path: "/{provider}/pricing", Unversioned: true, Span: "pricing", Counter: countPricing, Handler: pricingGet},
	}
}
