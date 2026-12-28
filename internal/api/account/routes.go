package account

import (
	"cwcloud-api/internal/obs"
	"cwcloud-api/internal/web"
)

var (
	countAuth          = obs.NewCounter("auth_api", "Auth API counter")
	countResetPassword = obs.NewCounter("reset_password_api", "Reset password API counter")
	countUser          = obs.NewCounter("user_api", "User password API counter")
	countMfa           = obs.NewCounter("mfa_api", "MFA API counter")
	countKeys          = obs.NewCounter("keys_api", "Keys API counter")
	countAccess        = obs.NewCounter("access_api", "Access API counter")
	countConfig        = obs.NewCounter("config_api", "Config API counter")
	countAdmUser       = obs.NewCounter("adm_user_api", "Admin user API counter")
	countAdmMfa        = obs.NewCounter("adm_mfa_api", "Admin MFA API counter")
	countAdminKeys     = obs.NewCounter("admin_keys_api", "Admin API keys counter")
	countAdminIp       = obs.NewCounter("admin_ip_api", "Admin IP management counter")
	countAdminAudit    = obs.NewCounter("admin_audit_api", "Admin audit trail counter")
)

// Routes are the endpoints of the package. Their parameters and payloads are described
// in internal/openapi/openapi.json.
func Routes() []web.Route {
	return []web.Route{
		{Method: "POST", Path: "/auth/login", Span: "login", Counter: countAuth, Handler: loginUser},

		{Method: "PATCH", Path: "/admin/user/reset-password", Guards: []web.Guard{web.Admin}, Span: "reset-password", Counter: countResetPassword, Handler: resetPasswordResetPassword},

		{Method: "POST", Path: "/user", Span: "user", Counter: countUser, Handler: createUser},
		{Method: "PUT", Path: "/user", Guards: []web.Guard{web.Active}, Span: "user", Counter: countUser, Handler: updateUser},
		{Method: "GET", Path: "/user", Guards: []web.Guard{web.Active}, Span: "user", Counter: countUser, Handler: getUser},
		{Method: "GET", Path: "/user/statistics", Guards: []web.Guard{web.Active}, Span: "user", Counter: countUser, Action: "stat", Handler: getUserStatistics},
		{Method: "GET", Path: "/user/resources", Guards: []web.Guard{web.Active}, Span: "user", Counter: countUser, Action: "resource", Handler: getUserResources},
		{Method: "PATCH", Path: "/user/password", Guards: []web.Guard{web.Active}, Span: "user", Counter: countUser, Action: "password", Handler: updatePassword},
		{Method: "POST", Path: "/user/forget-password", Span: "user", Counter: countUser, Action: "forgot", Handler: forgetPassword},
		{Method: "POST", Path: "/user/reset-password", Span: "user", Counter: countUser, Action: "reset", Handler: userResetPassword},
		{Method: "GET", Path: "/user/verify/{token}", Span: "user", Counter: countUser, Action: "verify", Handler: verifyToken},
		{Method: "POST", Path: "/user/confirm/{token}", Span: "user", Counter: countUser, Action: "confirm", Handler: confirmAccount},
		{Method: "POST", Path: "/user/confirmation-mail", Guards: []web.Guard{web.Active}, Span: "user", Counter: countUser, Action: "requestconfirm", Handler: confirmEmail},

		{Method: "GET", Path: "/mfa", Guards: []web.Guard{web.Active}, Span: "mfa", Counter: countMfa, Action: "all", Handler: getMFAMethods},
		{Method: "DELETE", Path: "/mfa", Guards: []web.Guard{web.Active}, Span: "mfa", Counter: countMfa, Action: "all", Handler: deleteUserMethods},
		{Method: "DELETE", Path: "/mfa/{method_id}", Guards: []web.Guard{web.Active}, Span: "mfa", Counter: countMfa, Handler: deleteMFA},
		{Method: "POST", Path: "/mfa/register/u2f", Guards: []web.Guard{web.Active}, Span: "mfa", Counter: countMfa, Action: "register", Handler: registerU2f},
		{Method: "POST", Path: "/mfa/u2f/verify", Guards: []web.Guard{web.PreToken}, Span: "mfa", Counter: countMfa, Action: "verify", Handler: verifyU2f},
		{Method: "GET", Path: "/mfa/register/2fa", Guards: []web.Guard{web.Active}, Span: "mfa", Counter: countMfa, CountMethod: "post", Action: "register", Handler: get2fa},
		{Method: "PATCH", Path: "/mfa/register/2fa", Guards: []web.Guard{web.Active}, Span: "mfa", Counter: countMfa, Action: "register", Handler: register2fa},
		{Method: "POST", Path: "/mfa/2fa/verify", Guards: []web.Guard{web.PreToken}, Span: "mfa", Counter: countMfa, Action: "verify", Handler: post},

		{Method: "POST", Path: "/api_keys", Guards: []web.Guard{web.Active}, Span: "api-keys", Counter: countKeys, Handler: keysCreateApiKey},
		{Method: "POST", Path: "/api_keys/web_cli", Guards: []web.Guard{web.Active}, Span: "api-keys", Counter: countKeys, Action: "web_cli", Handler: keysCreateWebCliKey},
		{Method: "GET", Path: "/api_keys", Guards: []web.Guard{web.Active}, Span: "api-keys", Counter: countKeys, Handler: keysGetApiKeys},
		{Method: "GET", Path: "/api_keys/{key_id}/value", Guards: []web.Guard{web.Active}, Span: "api-keys", Counter: countKeys, Handler: keysGetApiKeyValue},
		{Method: "DELETE", Path: "/api_keys/{key_id}", Guards: []web.Guard{web.Active}, Span: "api-keys", Counter: countKeys, Handler: keysDeleteApiKey},
		{Method: "POST", Path: "/api_keys/verify", Span: "api-keys", Counter: countKeys, CountMethod: "get", Action: "verify", Handler: verifyApiKey},

		{Method: "GET", Path: "/access", Guards: []web.Guard{web.Active}, Span: "access", Counter: countAccess, Handler: getAccess},
		{Method: "POST", Path: "/access", Guards: []web.Guard{web.Active}, Span: "access", Counter: countAccess, Handler: createAccess},
		{Method: "DELETE", Path: "/access/{access_id}", Guards: []web.Guard{web.Active}, Span: "access", Counter: countAccess, Handler: deleteAccess},

		{Method: "GET", Path: "/config/{key_id}/qr", Guards: []web.Guard{web.Active}, Span: "config", Counter: countConfig, Handler: getQrCode},
		{Method: "GET", Path: "/config/{key_id}", Guards: []web.Guard{web.Active}, Span: "config", Counter: countConfig, Action: "download", Handler: downloadConfigFile},

		{Method: "GET", Path: "/admin/user/all", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Action: "all", Handler: getAllUsers},
		{Method: "POST", Path: "/admin/user", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Handler: addUser},
		{Method: "GET", Path: "/admin/user/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Handler: getUserById},
		{Method: "PUT", Path: "/admin/user/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Handler: updateUserById},
		{Method: "DELETE", Path: "/admin/user/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Handler: deleteUserById},
		{Method: "PATCH", Path: "/admin/user/confirm/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Action: "confirm", Handler: updateUserConfirmationById},
		{Method: "PATCH", Path: "/admin/user/confirm/admin/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Action: "grant", Handler: updateUserRoleById},
		{Method: "DELETE", Path: "/admin/user/2fa/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-user", Counter: countAdmUser, Action: "mfa", Handler: deleteUser2faById},

		{Method: "GET", Path: "/admin/mfa/user/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-mfa", Counter: countAdmMfa, Handler: getUserMfaMethods},
		{Method: "DELETE", Path: "/admin/mfa/user/{user_id}", Guards: []web.Guard{web.Admin}, Span: "adm-mfa", Counter: countAdmMfa, Action: "byuser", Handler: deleteUserMethod},
		{Method: "DELETE", Path: "/admin/mfa/{method_id}", Guards: []web.Guard{web.Admin}, Span: "adm-mfa", Counter: countAdmMfa, Handler: deleteMethod},

		{Method: "POST", Path: "/admin/api_keys", Guards: []web.Guard{web.Admin}, Span: "admin-api-keys", Counter: countAdminKeys, Handler: adminApiKeysCreateApiKey},
		{Method: "GET", Path: "/admin/api_keys", Guards: []web.Guard{web.Admin}, Span: "admin-api-keys", Counter: countAdminKeys, Handler: adminApiKeysGetApiKeys},
		{Method: "GET", Path: "/admin/api_keys/{key_id}/value", Guards: []web.Guard{web.Admin}, Span: "admin-api-keys", Counter: countAdminKeys, Handler: adminApiKeysGetApiKeyValue},
		{Method: "DELETE", Path: "/admin/api_keys/{key_id}", Guards: []web.Guard{web.Admin}, Span: "admin-api-keys", Counter: countAdminKeys, Handler: adminApiKeysDeleteApiKey},

		{Method: "GET", Path: "/admin/ips", Guards: []web.Guard{web.Admin}, Span: "admin-ip", Counter: countAdminIp, Handler: getIps},
		{Method: "GET", Path: "/admin/ips/stats", Guards: []web.Guard{web.Admin}, Span: "admin-ip", Counter: countAdminIp, Handler: getIpStats},
		{Method: "GET", Path: "/admin/ips/{ip}", Guards: []web.Guard{web.Admin}, Span: "admin-ip", Counter: countAdminIp, Handler: getIp},
		{Method: "PUT", Path: "/admin/ips/{ip}", Guards: []web.Guard{web.Admin}, Span: "admin-ip", Counter: countAdminIp, Handler: banAction},
		{Method: "POST", Path: "/admin/ips/{ip}/geo", Guards: []web.Guard{web.Admin}, Span: "admin-ip", Counter: countAdminIp, Handler: refreshGeo},

		{Method: "GET", Path: "/admin/audit", Guards: []web.Guard{web.Admin}, Span: "admin-audit", Counter: countAdminAudit, Handler: getAudit},
	}
}
