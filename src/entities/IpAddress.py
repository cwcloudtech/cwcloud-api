from datetime import datetime

from fastapi_utils.guid_type import GUID_SERVER_DEFAULT_POSTGRESQL
from sqlalchemy import Column, ForeignKey, Integer, String, TIMESTAMP
from sqlalchemy.dialects.postgresql import JSONB

from database.postgres_db import Base
from database.types import CachedGUID


class IpAddress(Base):
    """A visitor IP: first seen (created_at), last seen (updated_at), geo and ban in `data`."""

    __tablename__ = 'ip_address'
    id = Column(CachedGUID, primary_key = True, server_default = GUID_SERVER_DEFAULT_POSTGRESQL)
    ip = Column(String(64), nullable = False, unique = True)
    data = Column(JSONB, nullable = False, default = dict)
    created_at = Column(TIMESTAMP, nullable = False, default = datetime.now)
    updated_at = Column(TIMESTAMP, nullable = False, default = datetime.now)


class IpAddressUser(Base):
    """The link between an IP and a user it was seen with (data.count = distinct days)."""

    __tablename__ = 'ip_address_user'
    id = Column(CachedGUID, primary_key = True, server_default = GUID_SERVER_DEFAULT_POSTGRESQL)
    ip = Column(String(64), ForeignKey("ip_address.ip", ondelete = "CASCADE"), nullable = False)
    user_id = Column(Integer, ForeignKey("user.id", ondelete = "CASCADE"), nullable = False)
    data = Column(JSONB, nullable = False, default = dict)
    created_at = Column(TIMESTAMP, nullable = False, default = datetime.now)
    updated_at = Column(TIMESTAMP, nullable = False, default = datetime.now)


class AuditLog(Base):
    """One audited action (a write request, a ban...)."""

    __tablename__ = 'audit_log'
    id = Column(CachedGUID, primary_key = True, server_default = GUID_SERVER_DEFAULT_POSTGRESQL)
    user_id = Column(Integer, ForeignKey("user.id", ondelete = "SET NULL"), nullable = True)
    action = Column(String(255), nullable = False)
    data = Column(JSONB, nullable = False, default = dict)
    created_at = Column(TIMESTAMP, nullable = False, default = datetime.now)
