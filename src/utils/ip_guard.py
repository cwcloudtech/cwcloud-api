"""IP management (ported from uprodit's IpGuard) and the audit trail.

For every HTTP request the IpGuardMiddleware:
  1. resolves the client IP (X-Real-IP, then the first X-Forwarded-For hop, then the socket);
  2. refuses a banned IP with a 403 (`ip_banned`) and a deduped Discord alert,
     failing OPEN when the ban list can't be read;
  3. refuses for a while, without the database, the caller whose authentication keeps
     failing (AuthFailures);
  4. after the response, hands the request to a small background pool that
     - records the visit in ip_address (first seen / last seen), geolocating a first-seen IP,
     - links the IP to the caller (X-User-Token or X-Auth-Token), counting distinct days,
     - writes an audit_log row for every write request (POST/PUT/PATCH/DELETE).
Nothing in the background ever affects the request: errors are logged and dropped."""

import hashlib
import ipaddress
import math
import os
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta

from sqlalchemy import text

from utils.common import get_env_bool, get_env_int, is_empty, is_not_empty
from utils.geo import geolocate
from utils.logger import log_msg

IP_GUARD_ENABLED = get_env_bool('IP_GUARD_ENABLED', True)
AUDIT_ENABLED = get_env_bool('AUDIT_ENABLED', True)
AUDIT_RETENTION_DAYS = get_env_int('AUDIT_RETENTION_DAYS', 365)
AUDIT_EXCLUDED_PATHS = [p.strip() for p in os.getenv('AUDIT_EXCLUDED_PATHS', '').split(',') if p.strip()]
IP_BAN_CACHE_TTL = get_env_int('IP_BAN_CACHE_TTL', 30)
#? failed authentications of a caller per minute before it's refused at once, 0 for no limit
AUTH_FAILURES_MAX = get_env_int('AUTH_FAILURES_MAX', 10)
AUTH_FAILURES_WINDOW = 60
#? set on the request by exceptions.handlers when its credential is missing or invalid
AUTH_FAILED_SCOPE_KEY = 'cwcloud.auth_failed'

#? infra endpoints never depend on the database (probes, scrapers)
INFRA_PATHS = ('/metrics', '/v1/metrics', '/v1/health', '/health')
AUDITED_METHODS = ('POST', 'PUT', 'PATCH', 'DELETE')
BAN_ALERT_TTL = 3600
ACTOR_CACHE_TTL = 300
MAX_QUEUE = 10000

ACTION_IP_FIRST_SEEN = 'ip.first_seen'
ACTION_IP_BAN = 'ip.ban'
ACTION_IP_UNBAN = 'ip.unban'


def _session():
    from database.postgres_db import SessionLocal
    return SessionLocal()


def normalize_ip(value):
    """The canonical form of an IP (an IPv4-mapped IPv6 becomes IPv4), None if it isn't one."""
    if is_empty(value):
        return None
    candidate = str(value).strip()
    if candidate.startswith('[') and ']' in candidate:
        candidate = candidate[1:candidate.index(']')]
    try:
        parsed = ipaddress.ip_address(candidate)
    except ValueError:
        try:
            #? "1.2.3.4:5678"
            parsed = ipaddress.ip_address(candidate.rsplit(':', 1)[0]) if candidate.count(':') == 1 else None
        except ValueError:
            parsed = None
    if parsed is None:
        return None
    if isinstance(parsed, ipaddress.IPv6Address) and parsed.ipv4_mapped:
        parsed = parsed.ipv4_mapped
    return str(parsed)


def resolve_client_ip(headers, client = None):
    """Same order as uprodit: X-Real-IP, the first X-Forwarded-For hop, the socket peer."""
    forwarded = headers.get('x-forwarded-for') or ''
    candidates = [headers.get('x-real-ip'), forwarded.split(',')[0] if forwarded else None]
    if client:
        candidates.append(client[0] if isinstance(client, (tuple, list)) else getattr(client, 'host', None))
    for candidate in candidates:
        ip = normalize_ip(candidate)
        if ip:
            return ip
    return None


def is_infra_path(path):
    return any(path == p or path.startswith(p + '/') for p in INFRA_PATHS)


def is_audited(method, path):
    return AUDIT_ENABLED and method in AUDITED_METHODS and not is_infra_path(path) \
        and not any(path.startswith(p) for p in AUDIT_EXCLUDED_PATHS)


class TimedCache:
    """`first(key)`: True the first time a key is seen in its time bucket (per process)."""

    def __init__(self, bucket_seconds, max_size = 100000):
        self.bucket_seconds = bucket_seconds
        self.max_size = max_size
        self.bucket = None
        self.seen = set()
        self.lock = threading.Lock()

    def first(self, key):
        bucket = int(time.time() // self.bucket_seconds)
        with self.lock:
            if bucket != self.bucket or len(self.seen) >= self.max_size:
                self.bucket = bucket
                self.seen = set()
            if key in self.seen:
                return False
            self.seen.add(key)
            return True


class BanCache:
    """The banned IPs, reloaded every IP_BAN_CACHE_TTL seconds (per process)."""

    def __init__(self, ttl = IP_BAN_CACHE_TTL):
        self.ttl = ttl
        self.banned = set()
        self.loaded_at = 0
        self.lock = threading.Lock()

    def is_stale(self):
        return time.time() - self.loaded_at > self.ttl

    def refresh(self):
        db = _session()
        try:
            rows = db.execute(text("SELECT ip FROM ip_address WHERE data ? 'ban'")).fetchall()
            with self.lock:
                self.banned = {row[0] for row in rows}
                self.loaded_at = time.time()
        except Exception as e:
            #? fail open, retry on the next ttl
            self.loaded_at = time.time()
            log_msg("WARN", "[ip_guard] could not load the banned ips, allowing: {}".format(e))
        finally:
            db.close()

    def is_banned(self, ip):
        return ip in self.banned

    def set(self, ip, banned):
        with self.lock:
            if banned:
                self.banned.add(ip)
            else:
                self.banned.discard(ip)


class BanAlerter:
    """One Discord alert per banned subject per hour, so a flood can't spam the channel."""

    def __init__(self, ttl = BAN_ALERT_TTL):
        self.ttl = ttl
        self.seen = {}
        self.lock = threading.Lock()

    def should_alert(self, key):
        now = time.time()
        with self.lock:
            last = self.seen.get(key)
            if last is not None and now - last < self.ttl:
                return False
            self.seen[key] = now
            if len(self.seen) > 1024:
                self.seen = {k: t for k, t in self.seen.items() if now - t < self.ttl}
            return True


class AuthFailures:
    """The callers whose authentication keeps failing (per process): over the limit,
    they're refused until the end of the minute.

    A caller is an IP with its credential on an endpoint: neither the valid users behind
    the same IP nor the public endpoints (the login with an expired token) are refused."""

    def __init__(self, limit = AUTH_FAILURES_MAX, window = AUTH_FAILURES_WINDOW, max_size = 50000):
        self.limit = limit
        self.window = window
        self.max_size = max_size
        self.failures = {}
        self.lock = threading.Lock()

    @staticmethod
    def key(ip, method, path, user_token, auth_token):
        #? same priority as the guards
        if is_not_empty(user_token):
            credential = _token_key('u', user_token)
        elif is_not_empty(auth_token):
            credential = _token_key('k', auth_token)
        else:
            credential = 'none'
        return "{}|{} {}|{}".format(ip, method, path, credential)

    def retry_after(self, key):
        """The seconds during which this caller is refused, 0 when it isn't."""
        started, count = self.failures.get(key, (0, 0))
        left = started + self.window - time.time()
        return math.ceil(left) if 0 < self.limit <= count and left > 0 else 0

    def record(self, key):
        """True when this failure reaches the limit."""
        now = time.time()
        with self.lock:
            started, count = self.failures.get(key, (now, 0))
            if now - started >= self.window:
                started, count = now, 0
            if key not in self.failures and len(self.failures) >= self.max_size:
                self.failures = {k: f for k, f in self.failures.items() if now - f[0] < self.window}
                if len(self.failures) >= self.max_size:
                    self.failures = {}
            self.failures[key] = (started, count + 1)
            return count + 1 == self.limit


ban_cache = BanCache()
auth_failures = AuthFailures()
ban_alerter = BanAlerter()
_visit_cache = TimedCache(3600)
_link_cache = TimedCache(3600)
_actor_cache = {}
_actor_lock = threading.Lock()
_executor = ThreadPoolExecutor(max_workers = get_env_int('IP_GUARD_WORKERS', 2), thread_name_prefix = 'ip_guard')


def alert_banned(ip, method, path):
    if ban_alerter.should_alert("ip:{}".format(ip)):
        log_msg("WARN", "[BAN] :rotating_light: banned ip {} tried {} {}".format(ip, method, path))


def alert_auth_failures(ip, method, path, has_credential):
    if ban_alerter.should_alert("auth:{}".format(ip)):
        log_msg("WARN", "[auth] :rotating_light: ip {} keeps calling {} {} {}: refused for a while after {} failures in a minute (it can be banned from the IP addresses of the admin console)".format(
            ip, method, path, "with an invalid or expired credential" if has_credential else "without any credential", AUTH_FAILURES_MAX))


def submit(fn, *args):
    """Run fn in the background pool; dropped (and logged) when the pool is flooded."""
    try:
        if _executor._work_queue.qsize() > MAX_QUEUE:
            log_msg("WARN", "[ip_guard] background queue is full, dropping a task")
            return
        _executor.submit(_safe, fn, *args)
    except RuntimeError:
        pass


def _safe(fn, *args):
    try:
        fn(*args)
    except Exception as e:
        log_msg("WARN", "[ip_guard] background task failed: {}".format(e))


def _token_key(kind, token):
    return "{}:{}".format(kind, hashlib.sha256(token.encode()).hexdigest())


def resolve_actor(user_token, auth_token, db):
    """(user_id, email) of the caller, None when anonymous or not resolvable. Cached."""
    if is_empty(user_token) and is_empty(auth_token):
        return None
    key = _token_key('u', user_token) if is_not_empty(user_token) else _token_key('k', auth_token)
    now = time.time()
    with _actor_lock:
        cached = _actor_cache.get(key)
        if cached and now - cached[1] < ACTOR_CACHE_TTL:
            return cached[0]

    actor = None
    try:
        if is_not_empty(user_token):
            from entities.User import User
            from utils.jwt import jwt_decode
            email = jwt_decode(user_token).get('email')
            user = User.getUserByEmail(email, db) if is_not_empty(email) else None
        else:
            from entities.Apikeys import ApiKeys
            from entities.User import User
            key_row = ApiKeys.getApiKeyBySecretKey(auth_token, db)
            user = User.getUserById(key_row.user_id, db) if key_row else None
        if user is not None:
            actor = (user.id, user.email)
    except Exception:
        actor = None

    with _actor_lock:
        if len(_actor_cache) > 10000:
            _actor_cache.clear()
        _actor_cache[key] = (actor, now)
    return actor


def record_ip(ip, db):
    """Upsert the IP (last seen = now). Returns True when it's seen for the first time."""
    row = db.execute(text(
        "INSERT INTO ip_address (ip, data, created_at, updated_at) VALUES (:ip, '{}'::jsonb, NOW(), NOW()) "
        "ON CONFLICT (ip) DO UPDATE SET updated_at = NOW() RETURNING (xmax = 0)"
    ), {'ip': ip}).fetchone()
    db.commit()
    return bool(row and row[0])


def link_ip_user(ip, user_id, db):
    """Link the IP to the user; data.count = the distinct days it was seen with that user."""
    db.execute(text(
        "INSERT INTO ip_address (ip, data, created_at, updated_at) VALUES (:ip, '{}'::jsonb, NOW(), NOW()) ON CONFLICT (ip) DO NOTHING"
    ), {'ip': ip})
    db.execute(text(
        "INSERT INTO ip_address_user (ip, user_id, data, created_at, updated_at) VALUES (:ip, :user_id, '{\"count\": 1}'::jsonb, NOW(), NOW()) "
        "ON CONFLICT (ip, user_id) DO UPDATE SET "
        "data = CASE WHEN ip_address_user.updated_at < date_trunc('day', NOW()) "
        "THEN jsonb_set(ip_address_user.data, '{count}', to_jsonb(COALESCE((ip_address_user.data->>'count')::int, 0) + 1)) "
        "ELSE ip_address_user.data END, updated_at = NOW()"
    ), {'ip': ip, 'user_id': user_id})
    db.commit()


def write_audit(db, action, user_id = None, data = None, commit = True):
    db.execute(text(
        "INSERT INTO audit_log (user_id, action, data, created_at) VALUES (:user_id, :action, CAST(:data AS jsonb), NOW())"
    ), {'user_id': user_id, 'action': action[:255], 'data': json_dumps(data or {})})
    if commit:
        db.commit()


def geolocate_ip(ip, db):
    """Store the geo info of the IP (kept when the providers answer nothing)."""
    geo = geolocate(ip)
    if geo:
        db.execute(text(
            "UPDATE ip_address SET data = jsonb_set(data, '{geo}', CAST(:geo AS jsonb)) WHERE ip = :ip"
        ), {'ip': ip, 'geo': json_dumps(geo)})
        db.commit()
    return geo


def json_dumps(value):
    import json
    return json.dumps(value)


def track_request(visit):
    """The background half of the middleware (see the module docstring)."""
    ip = visit['ip']
    db = _session()
    try:
        if _visit_cache.first(ip) and record_ip(ip, db):
            geo = geolocate_ip(ip, db)
            write_audit(db, ACTION_IP_FIRST_SEEN, None, {'ip': ip, 'geo': geo, 'path': visit['path'], 'cid': visit.get('cid')})

        actor = resolve_actor(visit.get('user_token'), visit.get('auth_token'), db)
        if actor is not None and _link_cache.first("{}|{}".format(actor[0], ip)):
            link_ip_user(ip, actor[0], db)

        if visit.get('audited'):
            write_audit(db, "{} {}".format(visit['method'], visit.get('route') or visit['path']), actor[0] if actor else None, {
                'method': visit['method'],
                'path': visit['path'],
                'route': visit.get('route'),
                'status': visit.get('status'),
                'ip': ip,
                'cid': visit.get('cid'),
                'email': actor[1] if actor else None,
                'duration_ms': visit.get('duration_ms'),
            })
    finally:
        db.close()


def purge_audit_logs(retention_days = AUDIT_RETENTION_DAYS):
    if retention_days is None or retention_days <= 0:
        return 0
    db = _session()
    try:
        result = db.execute(text("DELETE FROM audit_log WHERE created_at < :limit"), {'limit': datetime.now() - timedelta(days = retention_days)})
        db.commit()
        return result.rowcount
    finally:
        db.close()


def start_audit_sweeper(interval = 6 * 3600):
    """Drop the audit rows older than AUDIT_RETENTION_DAYS (0 keeps everything)."""
    if AUDIT_RETENTION_DAYS is None or AUDIT_RETENTION_DAYS <= 0:
        return

    def loop():
        while True:
            try:
                purged = purge_audit_logs()
                if purged:
                    log_msg("INFO", "[ip_guard] purged {} audit rows older than {} days".format(purged, AUDIT_RETENTION_DAYS))
            except Exception as e:
                log_msg("WARN", "[ip_guard] audit purge failed: {}".format(e))
            time.sleep(interval)

    threading.Thread(target = loop, name = 'audit_sweeper', daemon = True).start()
