"""Admin IP management (ported from uprodit) and the audit trail."""

from datetime import datetime, timedelta

from fastapi.responses import JSONResponse
from sqlalchemy import text

from utils.common import is_empty, is_not_empty
from utils.ip_guard import ACTION_IP_BAN, ACTION_IP_UNBAN, json_dumps, ban_cache, geolocate_ip, normalize_ip, write_audit
from utils.logger import log_msg
from utils.observability.cid import get_current_cid

MAX_LIMIT = 200


def _ko(error, i18n_code, http_code):
    return JSONResponse(content = {'status': 'ko', 'error': error, 'i18n_code': i18n_code, 'cid': get_current_cid()}, status_code = http_code)


def _page(page, limit):
    limit = min(max(int(limit or 50), 1), MAX_LIMIT)
    page = max(int(page or 0), 0)
    return page, limit


def _iso(value):
    return value.isoformat() if value else None


def _like(term):
    return "%{}%".format(term.replace('\\', '\\\\').replace('%', '\\%').replace('_', '\\_'))


def _users_by_ip(ips, db):
    users = {ip: [] for ip in ips}
    if not ips:
        return users
    rows = db.execute(text(
        'SELECT iu.ip, u.id, u.email, u.is_admin, iu.data, iu.created_at, iu.updated_at '
        'FROM ip_address_user iu JOIN "user" u ON u.id = iu.user_id '
        'WHERE iu.ip = ANY(:ips) ORDER BY iu.updated_at DESC'
    ), {'ips': list(ips)}).fetchall()
    for row in rows:
        users.setdefault(row[0], []).append({
            'id': row[1],
            'email': row[2],
            'is_admin': bool(row[3]),
            'count': (row[4] or {}).get('count', 0),
            'first_seen': _iso(row[5]),
            'last_seen': _iso(row[6]),
        })
    return users


def _ip_dict(row, users):
    data = row[1] or {}
    return {
        'ip': row[0],
        'banned': 'ban' in data,
        'ban': data.get('ban'),
        'geo': data.get('geo'),
        'first_seen': _iso(row[2]),
        'last_seen': _iso(row[3]),
        'users': users.get(row[0], []),
    }


def admin_list_ips(db, search = None, banned = None, user_id = None, page = 0, limit = 50):
    page, limit = _page(page, limit)
    where = ['TRUE']
    params = {'limit': limit, 'offset': page * limit}
    if banned is not None:
        where.append("(i.data ? 'ban') = :banned")
        params['banned'] = bool(banned)
    if user_id is not None:
        where.append('EXISTS (SELECT 1 FROM ip_address_user f WHERE f.ip = i.ip AND f.user_id = :user_id)')
        params['user_id'] = user_id
    if is_not_empty(search):
        params['like'] = _like(search.strip())
        where.append(
            "(i.ip ILIKE :like OR i.data->'geo'->>'country' ILIKE :like OR i.data->'geo'->>'city' ILIKE :like "
            "OR i.data->'geo'->>'org' ILIKE :like OR i.data->'geo'->>'isp' ILIKE :like OR i.data->'ban'->>'reason' ILIKE :like "
            'OR EXISTS (SELECT 1 FROM ip_address_user s JOIN "user" su ON su.id = s.user_id WHERE s.ip = i.ip AND su.email ILIKE :like))'
        )
    #? only fixed fragments are joined, every value is a bound parameter
    base = 'FROM ip_address i WHERE ' + ' AND '.join(where)
    total = db.execute(text('SELECT COUNT(*) ' + base), params).scalar()
    rows = db.execute(text('SELECT i.ip, i.data, i.created_at, i.updated_at ' + base + ' ORDER BY i.updated_at DESC, i.ip LIMIT :limit OFFSET :offset'), params).fetchall()
    users = _users_by_ip([row[0] for row in rows], db)
    return JSONResponse(content = {
        'status': 'ok',
        'total': total,
        'page': page,
        'limit': limit,
        'results': [_ip_dict(row, users) for row in rows],
    }, status_code = 200)


def admin_ip_stats(db):
    row = db.execute(text(
        "SELECT COUNT(*), COUNT(*) FILTER (WHERE data ? 'ban'), COUNT(*) FILTER (WHERE updated_at >= date_trunc('day', NOW())), "
        "COUNT(*) FILTER (WHERE created_at >= date_trunc('day', NOW())) FROM ip_address"
    )).fetchone()
    return JSONResponse(content = {'status': 'ok', 'total': row[0], 'banned': row[1], 'seen_today': row[2], 'new_today': row[3]}, status_code = 200)


def _get_ip_row(ip, db):
    return db.execute(text('SELECT ip, data, created_at, updated_at FROM ip_address WHERE ip = :ip'), {'ip': ip}).fetchone()


def admin_get_ip(ip, db):
    ip = normalize_ip(ip)
    if ip is None:
        return _ko('invalid ip address', 'invalid_ip', 400)
    row = _get_ip_row(ip, db)
    if row is None:
        return _ko('ip not found', 'ip_not_found', 404)
    return JSONResponse(content = {'status': 'ok', **_ip_dict(row, _users_by_ip([ip], db))}, status_code = 200)


def _admin_linked(ip, db):
    return db.execute(text(
        'SELECT u.email FROM ip_address_user iu JOIN "user" u ON u.id = iu.user_id WHERE iu.ip = :ip AND u.is_admin = TRUE LIMIT 1'
    ), {'ip': ip}).fetchone()


def admin_ban_action(current_user, ip, payload, caller_ip, db):
    ip = normalize_ip(ip)
    if ip is None:
        return _ko('invalid ip address', 'invalid_ip', 400)

    if payload.action == 'ban':
        #? an admin can't be locked out: neither the ip of an admin account nor the caller's own one
        if ip == caller_ip:
            return _ko('you can not ban your own ip address', 'ip_ban_self', 409)
        if _admin_linked(ip, db) is not None:
            return _ko('this ip address is associated with an admin account', 'ip_ban_admin', 409)
        ban = {'reason': (payload.reason or '').strip() or None, 'by': current_user.email, 'at': datetime.now().isoformat()}
        db.execute(text(
            "INSERT INTO ip_address (ip, data, created_at, updated_at) VALUES (:ip, jsonb_build_object('ban', CAST(:ban AS jsonb)), NOW(), NOW()) "
            "ON CONFLICT (ip) DO UPDATE SET data = jsonb_set(ip_address.data, '{ban}', CAST(:ban AS jsonb))"
        ), {'ip': ip, 'ban': json_dumps(ban)})
        write_audit(db, ACTION_IP_BAN, current_user.id, {'ip': ip, 'reason': ban['reason'], 'email': current_user.email, 'cid': get_current_cid()}, commit = False)
        db.commit()
        ban_cache.set(ip, True)
        log_msg("INFO", "[BAN] :no_entry: ip = {}, reason = {}, by = {}".format(ip, ban['reason'], current_user.email))
    else:
        row = _get_ip_row(ip, db)
        if row is None:
            return _ko('ip not found', 'ip_not_found', 404)
        db.execute(text("UPDATE ip_address SET data = data - 'ban' WHERE ip = :ip"), {'ip': ip})
        write_audit(db, ACTION_IP_UNBAN, current_user.id, {'ip': ip, 'email': current_user.email, 'cid': get_current_cid()}, commit = False)
        db.commit()
        ban_cache.set(ip, False)
        log_msg("INFO", "[UNBAN] :white_check_mark: ip = {}, by = {}".format(ip, current_user.email))

    return admin_get_ip(ip, db)


def admin_refresh_ip_geo(ip, db):
    ip = normalize_ip(ip)
    if ip is None:
        return _ko('invalid ip address', 'invalid_ip', 400)
    if _get_ip_row(ip, db) is None:
        return _ko('ip not found', 'ip_not_found', 404)
    geolocate_ip(ip, db)
    return admin_get_ip(ip, db)


def _parse_date(value, end = False):
    if is_empty(value):
        return None
    try:
        parsed = datetime.fromisoformat(value)
    except ValueError:
        return False
    if end and len(value) <= 10:
        parsed = parsed + timedelta(days = 1)
    return parsed


def admin_list_audit(db, user_id = None, action = None, ip = None, search = None, date_from = None, date_to = None, page = 0, limit = 50):
    page, limit = _page(page, limit)
    start = _parse_date(date_from)
    end = _parse_date(date_to, end = True)
    if start is False or end is False:
        return _ko('invalid date', 'invalid_date', 400)

    where = ['TRUE']
    params = {'limit': limit, 'offset': page * limit}
    if user_id is not None:
        where.append('a.user_id = :user_id')
        params['user_id'] = user_id
    if is_not_empty(action):
        where.append('a.action ILIKE :action')
        params['action'] = _like(action.strip())
    if is_not_empty(ip):
        where.append("a.data->>'ip' = :ip")
        params['ip'] = normalize_ip(ip) or ip.strip()
    if is_not_empty(search):
        where.append("(a.action ILIKE :like OR a.data->>'email' ILIKE :like OR u.email ILIKE :like OR a.data->>'path' ILIKE :like OR a.data->>'ip' ILIKE :like OR a.data->>'cid' = :term)")
        params['like'] = _like(search.strip())
        params['term'] = search.strip()
    if start:
        where.append('a.created_at >= :start')
        params['start'] = start
    if end:
        where.append('a.created_at < :end')
        params['end'] = end

    #? only fixed fragments are joined, every value is a bound parameter
    base = 'FROM audit_log a LEFT JOIN "user" u ON u.id = a.user_id WHERE ' + ' AND '.join(where)
    total = db.execute(text('SELECT COUNT(*) ' + base), params).scalar()
    rows = db.execute(text('SELECT a.id, a.user_id, u.email, a.action, a.data, a.created_at ' + base + ' ORDER BY a.created_at DESC LIMIT :limit OFFSET :offset'), params).fetchall()
    return JSONResponse(content = {
        'status': 'ok',
        'total': total,
        'page': page,
        'limit': limit,
        'results': [{
            'id': str(row[0]),
            'user_id': row[1],
            'email': row[2] or (row[4] or {}).get('email'),
            'action': row[3],
            'data': row[4] or {},
            'created_at': _iso(row[5]),
        } for row in rows],
    }, status_code = 200)
