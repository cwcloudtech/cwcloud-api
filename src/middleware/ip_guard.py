import time

from starlette.concurrency import run_in_threadpool
from starlette.datastructures import Headers
from starlette.responses import JSONResponse

from utils.ip_guard import AUTH_FAILED_SCOPE_KEY, IP_GUARD_ENABLED, alert_auth_failures, alert_banned, auth_failures, ban_cache, is_audited, is_infra_path, resolve_client_ip, submit, track_request
from utils.observability.cid import get_current_cid


class IpGuardMiddleware:
    """Ban and repeated failed authentications checks in front of every route, visit/user/audit tracking after it (utils.ip_guard).

    Must sit inside the CorrelationIdMiddleware so the cid is known (add it before)."""

    def __init__(self, app, enabled = None):
        self.app = app
        self.enabled = IP_GUARD_ENABLED if enabled is None else enabled

    async def __call__(self, scope, receive, send):
        if not self.enabled or scope.get('type') != 'http' or is_infra_path(scope.get('path', '')):
            await self.app(scope, receive, send)
            return

        headers = Headers(scope = scope)
        method = scope.get('method', 'GET')
        path = scope.get('path', '')
        ip = resolve_client_ip(headers, scope.get('client'))

        if ip is not None:
            if ban_cache.is_stale():
                await run_in_threadpool(ban_cache.refresh)
            if ban_cache.is_banned(ip):
                alert_banned(ip, method, path)
                cid = get_current_cid()
                response = JSONResponse(
                    {"status": "ko", "error": "this ip address is banned", "i18n_code": "ip_banned", "cid": cid},
                    status_code = 403,
                    headers = {'x-cwcloud-cid': cid}
                )
                await response(scope, receive, send)
                return

        user_token, auth_token = headers.get('x-user-token'), headers.get('x-auth-token')
        caller = auth_failures.key(ip, method, path, user_token, auth_token)
        retry_after = auth_failures.retry_after(caller) if ip is not None else 0
        if retry_after:
            #? the same answer as the guards, so that the clients still understand it
            response = JSONResponse(
                {"status": "ko", "error": "authentification failed", "i18n_code": "auth_failed", "cid": get_current_cid()},
                status_code = 401,
                headers = {'Retry-After': str(retry_after)}
            )
            await response(scope, receive, send)
            return

        status = {'code': None}
        started = time.monotonic()

        async def send_wrapper(message):
            if message.get('type') == 'http.response.start':
                status['code'] = message.get('status')
            await send(message)

        try:
            await self.app(scope, receive, send_wrapper)
        finally:
            if ip is not None:
                if scope.get(AUTH_FAILED_SCOPE_KEY) and auth_failures.record(caller):
                    alert_auth_failures(ip, method, path, caller != auth_failures.key(ip, method, path, None, None))
                route = scope.get('route')
                submit(track_request, {
                    'ip': ip,
                    'method': method,
                    'path': path,
                    'route': getattr(route, 'path', None),
                    'status': status['code'] or 500,
                    'cid': get_current_cid(),
                    'user_token': user_token,
                    'auth_token': auth_token,
                    'audited': is_audited(method, path),
                    'duration_ms': int((time.monotonic() - started) * 1000),
                })
