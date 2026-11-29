from typing import Annotated, Optional

from fastapi import APIRouter, Depends, Request
from sqlalchemy.orm import Session

from controllers.admin.ip import admin_ban_action, admin_get_ip, admin_ip_stats, admin_list_ips, admin_refresh_ip_geo
from database.postgres_db import get_db
from middleware.auth_guard import admin_required
from schemas.IpAddress import IpBanActionSchema
from schemas.User import UserSchema
from utils.ip_guard import resolve_client_ip
from utils.observability.counter import create_counter, increment_counter
from utils.observability.enums import Method
from utils.observability.otel import get_otel_tracer
from utils.observability.traces import span_format

router = APIRouter()

_span_prefix = "admin-ip"
_counter = create_counter("admin_ip_api", "Admin IP management counter")

@router.get("")
def get_ips(current_user: Annotated[UserSchema, Depends(admin_required)], search: Optional[str] = None, banned: Optional[bool] = None, user_id: Optional[int] = None, page: int = 0, limit: int = 50, db: Session = Depends(get_db)):
    with get_otel_tracer().start_as_current_span(span_format(_span_prefix, Method.GET)):
        increment_counter(_counter, Method.GET)
        return admin_list_ips(db, search, banned, user_id, page, limit)

@router.get("/stats")
def get_ip_stats(current_user: Annotated[UserSchema, Depends(admin_required)], db: Session = Depends(get_db)):
    with get_otel_tracer().start_as_current_span(span_format(_span_prefix, Method.GET)):
        increment_counter(_counter, Method.GET)
        return admin_ip_stats(db)

@router.get("/{ip}")
def get_ip(current_user: Annotated[UserSchema, Depends(admin_required)], ip: str, db: Session = Depends(get_db)):
    with get_otel_tracer().start_as_current_span(span_format(_span_prefix, Method.GET)):
        increment_counter(_counter, Method.GET)
        return admin_get_ip(ip, db)

@router.put("/{ip}")
def ban_action(current_user: Annotated[UserSchema, Depends(admin_required)], ip: str, payload: IpBanActionSchema, request: Request, db: Session = Depends(get_db)):
    with get_otel_tracer().start_as_current_span(span_format(_span_prefix, Method.PUT)):
        increment_counter(_counter, Method.PUT)
        return admin_ban_action(current_user, ip, payload, resolve_client_ip(request.headers, request.client), db)

@router.post("/{ip}/geo")
def refresh_geo(current_user: Annotated[UserSchema, Depends(admin_required)], ip: str, db: Session = Depends(get_db)):
    with get_otel_tracer().start_as_current_span(span_format(_span_prefix, Method.POST)):
        increment_counter(_counter, Method.POST)
        return admin_refresh_ip_geo(ip, db)
