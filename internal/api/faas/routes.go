package faas

import (
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countFaasLanguage      = obs.NewCounter("faas_language_api", "FaaS language API counter")
	countFaasFunction      = obs.NewCounter("faas_function_api", "FaaS function API counter")
	countFaasTemplate      = obs.NewCounter("faas_template_api", "FaaS template API counter")
	countFaasInvocation    = obs.NewCounter("faas_invocation_api", "FaaS invocation API counter")
	countFaasWebhook       = obs.NewCounter("faas_webhook_api", "FaaS webhook invocation API counter")
	countFaasTriggerKind   = obs.NewCounter("faas_trigger_kind_api", "FaaS trigger kind API counter")
	countFaasTrigger       = obs.NewCounter("faas_trigger_api", "FaaS trigger API counter")
	countIotObjectType     = obs.NewCounter("iot_object_type_api", "IoT object type API counter")
	countIotDevice         = obs.NewCounter("iot_device_api", "IoT device API counter")
	countIotData           = obs.NewCounter("iot_data_api", "IoT data API counter")
	countStorageKv         = obs.NewCounter("storage_kv_api", "Storage KV API counter")
	countMonitor           = obs.NewCounter("monitor_api", "Monitor API counter")
	countImalive           = obs.NewCounter("imalive_api", "ImAlive API counter")
	countAdmFaasFunction   = obs.NewCounter("adm_faas_function_api", "Admin function API counter")
	countAdmFaasInvocation = obs.NewCounter("adm_faas_invocation_api", "Admin invocation API counter")
	countAdmFaasTrigger    = obs.NewCounter("adm_faas_trigger_api", "Admin trigger API counter")
	countAdmIotObjectType  = obs.NewCounter("adm_iot_object_type_api", "Admin IoT object type API counter")
	countAdmIotDevice      = obs.NewCounter("adm_iot_device_api", "Admin IoT device API counter")
	countAdmIotData        = obs.NewCounter("adm_iot_data_api", "Admin IoT data API counter")
	countAdminMonitor      = obs.NewCounter("admin_monitor_api", "Admin Monitor API counter")
	countAdminStorageKv    = obs.NewCounter("admin_storage_kv_api", "Admin Storage KV API counter")
)

// Routes are the endpoints of the package. Their parameters and payloads are described
// in internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{
		{Method: "GET", Path: "/faas/languages", Guards: []web.Guard{web.FaasAPI}, Span: "faas-language", Counter: countFaasLanguage, Action: "all", Handler: findAllLanguages},

		{Method: "POST", Path: "/faas/function", Guards: []web.Guard{web.FaasAPI}, Span: "faas-function", Counter: countFaasFunction, Handler: createFunction},
		{Method: "POST", Path: "/faas/function/import", Guards: []web.Guard{web.FaasAPI}, Span: "faas-function", Counter: countFaasFunction, Action: "import", Handler: importFunction},
		{Method: "GET", Path: "/faas/functions", Guards: []web.Guard{web.FaasAPI}, Span: "faas-function", Counter: countFaasFunction, Action: "all", Handler: findMyFunctions},
		{Method: "PUT", Path: "/faas/function/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-function", Counter: countFaasFunction, Handler: updateFunction},
		{Method: "GET", Path: "/faas/function/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-function", Counter: countFaasFunction, Handler: findFunctionById},
		{Method: "GET", Path: "/faas/function/{id}/export", Guards: []web.Guard{web.FaasAPI}, Span: "faas-function", Counter: countFaasFunction, Action: "export", Handler: exportFunctionById},
		{Method: "DELETE", Path: "/faas/function/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-function", Counter: countFaasFunction, Handler: deleteFunctionById},

		{Method: "POST", Path: "/faas/template", Guards: []web.Guard{web.FaasAPI}, Span: "faas-template", Counter: countFaasTemplate, CountMethod: "get", Action: "all", Handler: generateTpl},

		{Method: "POST", Path: "/faas/invocation", Guards: []web.Guard{web.Optional}, Span: "faas-invocation", Counter: countFaasInvocation, Handler: createInvocation},
		{Method: "POST", Path: "/faas/invocation/sync", Guards: []web.Guard{web.Optional}, Span: "faas-invocation", Counter: countFaasInvocation, Action: "sync", Handler: createSyncInvocation},
		{Method: "PUT", Path: "/faas/invocation/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-invocation", Counter: countFaasInvocation, Handler: updateInvocation},
		{Method: "GET", Path: "/faas/invocation/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-invocation", Counter: countFaasInvocation, Handler: findInvocationById},
		{Method: "GET", Path: "/faas/invocations", Guards: []web.Guard{web.CurrentUser}, Span: "faas-invocation", Counter: countFaasInvocation, Action: "all", Handler: findMyInvocations},
		{Method: "DELETE", Path: "/faas/invocation/{id}", Guards: []web.Guard{web.CurrentUser}, Span: "faas-invocation", Counter: countFaasInvocation, Handler: deleteInvocationById},
		{Method: "DELETE", Path: "/faas/invocations", Guards: []web.Guard{web.CurrentUser}, Span: "faas-invocation", Counter: countFaasInvocation, Action: "all", Handler: deleteAllInvocations},

		{Method: "POST", Path: "/faas/webhook/{function_id}", Guards: []web.Guard{web.Optional}, Span: "faas-webhook", Counter: countFaasWebhook, Handler: webhookInvocation},
		{Method: "POST", Path: "/faas/webhook/{function_id}/sync", Guards: []web.Guard{web.Optional}, Span: "faas-webhook", Counter: countFaasWebhook, Action: "sync", Handler: webhookInvocationSync},

		{Method: "GET", Path: "/faas/trigger_kinds", Guards: []web.Guard{web.FaasAPI}, Span: "faas-trigger-kind", Counter: countFaasTriggerKind, Action: "all", Handler: getAllKinds},

		{Method: "POST", Path: "/faas/trigger", Guards: []web.Guard{web.FaasAPI}, Span: "faas-trigger", Counter: countFaasTrigger, Handler: createTrigger},
		{Method: "PUT", Path: "/faas/trigger/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-trigger", Counter: countFaasTrigger, Handler: updateTrigger},
		{Method: "GET", Path: "/faas/trigger/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-trigger", Counter: countFaasTrigger, Handler: findTriggerById},
		{Method: "GET", Path: "/faas/triggers", Guards: []web.Guard{web.FaasAPI}, Span: "faas-trigger", Counter: countFaasTrigger, Action: "all", Handler: findMyTriggers},
		{Method: "DELETE", Path: "/faas/trigger/{id}", Guards: []web.Guard{web.FaasAPI}, Span: "faas-trigger", Counter: countFaasTrigger, Handler: deleteTriggerById},
		{Method: "DELETE", Path: "/faas/triggers", Guards: []web.Guard{web.FaasAPI}, Span: "faas-trigger", Counter: countFaasTrigger, Action: "all", Handler: deleteAllTriggers},

		{Method: "POST", Path: "/iot/object-type", Guards: []web.Guard{web.IotAPI}, Span: "iot-object-type", Counter: countIotObjectType, Handler: objectTypeCreateObjectType},
		{Method: "GET", Path: "/iot/object-types", Guards: []web.Guard{web.IotAPI}, Span: "iot-object-type", Counter: countIotObjectType, Handler: getUserObjectTypes},
		{Method: "GET", Path: "/iot/object-type/{object_type_id}", Guards: []web.Guard{web.IotAPI}, Span: "iot-object-type", Counter: countIotObjectType, Handler: getUserObjectType},
		{Method: "PUT", Path: "/iot/object-type/{object_type_id}", Guards: []web.Guard{web.IotAPI}, Span: "iot-object-type", Counter: countIotObjectType, Handler: updateUserObjectType},
		{Method: "DELETE", Path: "/iot/object-type/{object_type_id}", Guards: []web.Guard{web.IotAPI}, Span: "iot-object-type", Counter: countIotObjectType, Handler: deleteUserObjectType},
		{Method: "POST", Path: "/iot/object-type/import", Guards: []web.Guard{web.IotAPI}, Span: "iot-object-type", Counter: countIotObjectType, Action: "import", Handler: importObjectType},
		{Method: "GET", Path: "/iot/object-type/{object_type_id}/export", Guards: []web.Guard{web.IotAPI}, Span: "iot-object-type", Counter: countIotObjectType, CountMethod: "post", Action: "export", Handler: exportObjectTypeById},

		{Method: "POST", Path: "/iot/device", Guards: []web.Guard{web.Optional}, Span: "iot-device", Counter: countIotDevice, Handler: createDevice},
		{Method: "POST", Path: "/iot/device-confirmation/{token}", Span: "iot-device", Counter: countIotDevice, Handler: confirmDevice},
		{Method: "GET", Path: "/iot/devices", Guards: []web.Guard{web.CurrentUser}, Span: "iot-device", Counter: countIotDevice, Handler: getDevices},
		{Method: "GET", Path: "/iot/device/{device_id}", Guards: []web.Guard{web.CurrentUser}, Span: "iot-device", Counter: countIotDevice, Handler: getDevice},
		{Method: "DELETE", Path: "/iot/device/{device_id}", Guards: []web.Guard{web.CurrentUser}, Span: "iot-device", Counter: countIotDevice, Handler: deleteDevice},

		{Method: "POST", Path: "/iot/data", Guards: []web.Guard{web.CurrentUser}, Span: "iot-data", Counter: countIotData, Handler: createData},

		{Method: "POST", Path: "/storage/kv", Guards: []web.Guard{web.StorageAPI}, Span: "storage_kv", Counter: countStorageKv, Handler: createStorageKv},
		{Method: "GET", Path: "/storage/kv/{key}", Guards: []web.Guard{web.StorageAPI}, Span: "storage_kv", Counter: countStorageKv, Handler: getStorageKv},
		{Method: "GET", Path: "/storage/kv", Guards: []web.Guard{web.StorageAPI}, Span: "storage_kv", Counter: countStorageKv, Handler: getAllStorageKvs},
		{Method: "PUT", Path: "/storage/kv/{key}", Guards: []web.Guard{web.StorageAPI}, Span: "storage_kv", Counter: countStorageKv, Handler: updateStorageKv},
		{Method: "DELETE", Path: "/storage/kv/{key}", Guards: []web.Guard{web.StorageAPI}, Span: "storage_kv", Counter: countStorageKv, Handler: kvDeleteStorageKv},

		{Method: "GET", Path: "/monitor/all", Guards: []web.Guard{web.MonitorAPI}, Span: "monitor", Counter: countMonitor, Handler: monitorGetAllMonitors},
		{Method: "GET", Path: "/monitor/{monitor_id}", Guards: []web.Guard{web.MonitorAPI}, Span: "monitor", Counter: countMonitor, Handler: monitorGetMonitorById},
		{Method: "POST", Path: "/monitor", Guards: []web.Guard{web.MonitorAPI}, Span: "monitor", Counter: countMonitor, Handler: monitorCreateMonitor},
		{Method: "PUT", Path: "/monitor/{monitor_id}", Guards: []web.Guard{web.MonitorAPI}, Span: "monitor", Counter: countMonitor, Handler: monitorUpdateMonitorById},
		{Method: "DELETE", Path: "/monitor/{monitor_id}", Guards: []web.Guard{web.MonitorAPI}, Span: "monitor", Counter: countMonitor, Handler: monitorDeleteMonitor},

		{Method: "POST", Path: "/imalive", Guards: []web.Guard{web.CurrentUser}, Span: "imalive", Counter: countImalive, Handler: postImalive},

		{Method: "GET", Path: "/admin/faas/functions", Guards: []web.Guard{web.Admin}, Span: "adm-faas-function", Counter: countAdmFaasFunction, Action: "all", Handler: findAllFunctions},
		{Method: "GET", Path: "/admin/faas/function/{id}/owner", Guards: []web.Guard{web.Admin}, Span: "adm-faas-function", Counter: countAdmFaasFunction, Action: "owner", Handler: findOwnerByFunctionId},

		{Method: "GET", Path: "/admin/faas/invocations", Guards: []web.Guard{web.Admin}, Span: "adm-faas-invocation", Counter: countAdmFaasInvocation, Action: "all", Handler: findAllInvocations},
		{Method: "GET", Path: "/admin/faas/invocation/{id}/invoker", Guards: []web.Guard{web.Admin}, Span: "adm-faas-invocation", Counter: countAdmFaasInvocation, Action: "invoker", Handler: findInvokerByInvocationId},

		{Method: "GET", Path: "/admin/faas/triggers", Guards: []web.Guard{web.Admin}, Span: "adm-faas-trigger", Counter: countAdmFaasTrigger, Action: "all", Handler: findAllTriggers},
		{Method: "GET", Path: "/admin/faas/trigger/{id}/owner", Guards: []web.Guard{web.Admin}, Span: "adm-faas-trigger", Counter: countAdmFaasTrigger, Action: "owner", Handler: findOwnerByTriggerId},

		{Method: "POST", Path: "/admin/iot/object-type", Guards: []web.Guard{web.Admin}, Span: "adm-iot-object-type", Counter: countAdmIotObjectType, Handler: adminObjectTypeCreateObjectType},
		{Method: "GET", Path: "/admin/iot/object-types", Guards: []web.Guard{web.Admin}, Span: "adm-iot-object-type", Counter: countAdmIotObjectType, Handler: getAllObjectTypes},
		{Method: "GET", Path: "/admin/iot/object-type/{object_type_id}", Guards: []web.Guard{web.Admin}, Span: "adm-iot-object-type", Counter: countAdmIotObjectType, Handler: getObjectTypeById},
		{Method: "PUT", Path: "/admin/iot/object-type/{object_type_id}", Guards: []web.Guard{web.Admin}, Span: "adm-iot-object-type", Counter: countAdmIotObjectType, Handler: updateObjectTypeById},
		{Method: "DELETE", Path: "/admin/iot/object-type/{object_type_id}", Guards: []web.Guard{web.Admin}, Span: "adm-iot-object-type", Counter: countAdmIotObjectType, Handler: deleteObjectTypeById},

		{Method: "GET", Path: "/admin/iot/devices", Guards: []web.Guard{web.Admin}, Span: "adm-iot-device", Counter: countAdmIotDevice, Handler: getAllDevices},
		{Method: "DELETE", Path: "/admin/iot/device/{device_id}", Guards: []web.Guard{web.Admin}, Span: "adm-iot-device", Counter: countAdmIotDevice, Handler: removeDevice},

		{Method: "GET", Path: "/admin/iot/data", Guards: []web.Guard{web.Admin}, Span: "adm-iot-data", Counter: countAdmIotData, Handler: getAllData},
		{Method: "GET", Path: "/admin/iot/data/numeric", Guards: []web.Guard{web.Admin}, Span: "adm-iot-data", Counter: countAdmIotData, Handler: getAllNumericData},
		{Method: "GET", Path: "/admin/iot/data/string", Guards: []web.Guard{web.Admin}, Span: "adm-iot-data", Counter: countAdmIotData, Handler: getAllStringData},

		{Method: "GET", Path: "/admin/monitor/all", Guards: []web.Guard{web.Admin}, Span: "admin-monitor", Counter: countAdminMonitor, Handler: adminMonitorGetAllMonitors},
		{Method: "GET", Path: "/admin/monitor/{monitor_id}", Guards: []web.Guard{web.Admin}, Span: "admin-monitor", Counter: countAdminMonitor, Handler: adminMonitorGetMonitorById},
		{Method: "POST", Path: "/admin/monitor", Guards: []web.Guard{web.Admin}, Span: "admin-monitor", Counter: countAdminMonitor, Handler: adminMonitorCreateMonitor},
		{Method: "PUT", Path: "/admin/monitor/{monitor_id}", Guards: []web.Guard{web.Admin}, Span: "admin-monitor", Counter: countAdminMonitor, Handler: adminMonitorUpdateMonitorById},
		{Method: "DELETE", Path: "/admin/monitor/{monitor_id}", Guards: []web.Guard{web.Admin}, Span: "admin-monitor", Counter: countAdminMonitor, Handler: adminMonitorDeleteMonitor},

		{Method: "GET", Path: "/admin/storage/kv/all", Guards: []web.Guard{web.Admin}, Counter: countAdminStorageKv, Handler: getAllKvs},
		{Method: "GET", Path: "/admin/storage/kv/user/{user_id}", Guards: []web.Guard{web.Admin}, Counter: countAdminStorageKv, Handler: getUserKvs},
		{Method: "GET", Path: "/admin/storage/kv/{kv_id}", Guards: []web.Guard{web.Admin}, Counter: countAdminStorageKv, Handler: getKvById},
		{Method: "DELETE", Path: "/admin/storage/kv/user/{user_id}/storage/{key}", Guards: []web.Guard{web.Admin}, Counter: countAdminStorageKv, Handler: adminKvDeleteStorageKv},
		{Method: "PUT", Path: "/admin/storage/kv/user/{user_id}/storage/{key}", Guards: []web.Guard{web.Admin}, Counter: countAdminStorageKv, Handler: updateUserStorageKv},
	}
}
