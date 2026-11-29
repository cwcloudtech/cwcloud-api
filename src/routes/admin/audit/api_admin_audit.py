from typing import Annotated, Optional

from fastapi import APIRouter, Depends
from sqlalchemy.orm import Session

from controllers.admin.ip import admin_list_audit
from database.postgres_db import get_db
from middleware.auth_guard import admin_required
from schemas.User import UserSchema
from utils.observability.counter import create_counter, increment_counter
from utils.observability.enums import Method
from utils.observability.otel import get_otel_tracer
from utils.observability.traces import span_format

router = APIRouter()

_span_prefix = "admin-audit"
_counter = create_counter("admin_audit_api", "Admin audit trail counter")

@router.get("")
def get_audit(current_user: Annotated[UserSchema, Depends(admin_required)], user_id: Optional[int] = None, action: Optional[str] = None, ip: Optional[str] = None, search: Optional[str] = None, date_from: Optional[str] = None, date_to: Optional[str] = None, page: int = 0, limit: int = 50, db: Session = Depends(get_db)):
    with get_otel_tracer().start_as_current_span(span_format(_span_prefix, Method.GET)):
        increment_counter(_counter, Method.GET)
        return admin_list_audit(db, user_id, action, ip, search, date_from, date_to, page, limit)
