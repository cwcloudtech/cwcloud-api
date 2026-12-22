"""The answers and the logs of the exceptions raised by the routes."""

import os

from fastapi import FastAPI, HTTPException, Request
from fastapi.exception_handlers import http_exception_handler
from fastapi.responses import JSONResponse
from starlette.exceptions import HTTPException as StarletteHTTPException

from exceptions.CwHTTPException import CwHTTPException
from utils.ip_guard import AUTH_FAILED_SCOPE_KEY, resolve_client_ip
from utils.logger import log_msg, quiet_log_msg
from utils.observability.cid import get_current_cid

_SRC = os.path.dirname(os.path.dirname(os.path.abspath(__file__))) + os.sep
_AUTH_FAILURES = ('auth_failed', 'api_key_expired')


def origin(exc):
    """Where the exception was raised: the deepest line of our own code, not of a library."""
    found, tb = None, exc.__traceback__
    while tb is not None:
        filename = os.path.abspath(tb.tb_frame.f_code.co_filename)
        if filename.startswith(_SRC):
            found = f"{filename[len(_SRC):]}:{tb.tb_lineno} ({tb.tb_frame.f_code.co_name})"
        tb = tb.tb_next
    return found or "unknown"


def caller(request):
    """The route rather than the path, which may contain a token."""
    path = getattr(request.scope.get('route'), 'path', None) or request.url.path
    return f"{request.method} {path} from {resolve_client_ip(request.headers, request.client)}"


async def handle_cw_exception(request: Request, exc: CwHTTPException) -> JSONResponse:
    i18n_code = exc.message.get('i18n_code') if isinstance(exc.message, dict) else None
    if exc.status_code == 401 and i18n_code in _AUTH_FAILURES:
        request.scope[AUTH_FAILED_SCOPE_KEY] = True

    message = f"[api] {exc.status_code} {i18n_code} on {caller(request)}, raised at {origin(exc)}: {exc.message}"
    if exc.status_code >= 500:
        log_msg("ERROR", message)
    else:
        #? a refused request isn't an incident: in the logs, without a notification
        quiet_log_msg("WARN", message)
    return JSONResponse(content = exc.message, status_code = exc.status_code)


async def handle_http_exception(request: Request, exc: StarletteHTTPException):
    if exc.status_code >= 500:
        log_msg("ERROR", f"[api] {exc.status_code} on {caller(request)}, raised at {origin(exc)}: {exc.detail}")
    return await http_exception_handler(request, exc)


async def handle_unexpected_exception(request: Request, exc: Exception) -> JSONResponse:
    log_msg("ERROR", f"[api] unexpected {type(exc).__name__} on {caller(request)}, raised at {origin(exc)}: {exc}")
    #? outside of the middlewares: the cid header isn't added by them
    return await http_exception_handler(request, HTTPException(500, 'Internal server error', headers = {'x-cwcloud-cid': get_current_cid()}))


def register_exception_handlers(app: FastAPI):
    app.add_exception_handler(CwHTTPException, handle_cw_exception)
    app.add_exception_handler(StarletteHTTPException, handle_http_exception)
    app.add_exception_handler(Exception, handle_unexpected_exception)
