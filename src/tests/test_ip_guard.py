"""IP management (ban, visits, user links) and the audit trail."""

import time
import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from fastapi import FastAPI
from fastapi.testclient import TestClient

from controllers.admin import ip as controller
from middleware.ip_guard import IpGuardMiddleware
from schemas.IpAddress import IpBanActionSchema
from utils import ip_guard


class TestResolveIp(unittest.TestCase):
    def test_normalize(self):
        self.assertEqual(ip_guard.normalize_ip(' 1.2.3.4 '), '1.2.3.4')
        self.assertEqual(ip_guard.normalize_ip('1.2.3.4:5678'), '1.2.3.4')
        self.assertEqual(ip_guard.normalize_ip('::ffff:10.0.0.1'), '10.0.0.1')
        self.assertEqual(ip_guard.normalize_ip('[2001:db8::1]:443'), '2001:db8::1')
        self.assertEqual(ip_guard.normalize_ip('2001:DB8::1'), '2001:db8::1')
        for bad in [None, '', 'unknown', "1.2.3.4' OR 1=1", '999.1.1.1']:
            self.assertIsNone(ip_guard.normalize_ip(bad))

    def test_header_order(self):
        self.assertEqual(ip_guard.resolve_client_ip({'x-real-ip': '1.1.1.1', 'x-forwarded-for': '2.2.2.2'}, ('3.3.3.3', 1)), '1.1.1.1')
        self.assertEqual(ip_guard.resolve_client_ip({'x-forwarded-for': '2.2.2.2, 10.0.0.1'}, ('3.3.3.3', 1)), '2.2.2.2')
        self.assertEqual(ip_guard.resolve_client_ip({'x-forwarded-for': 'garbage'}, ('3.3.3.3', 1)), '3.3.3.3')
        self.assertIsNone(ip_guard.resolve_client_ip({}, None))

    def test_audited_requests(self):
        self.assertTrue(ip_guard.is_audited('POST', '/v1/instance'))
        self.assertTrue(ip_guard.is_audited('DELETE', '/v1/admin/ips/1.2.3.4'))
        self.assertFalse(ip_guard.is_audited('GET', '/v1/instance'))
        self.assertFalse(ip_guard.is_audited('POST', '/v1/metrics'))


class TestCaches(unittest.TestCase):
    def test_timed_cache(self):
        cache = ip_guard.TimedCache(3600)
        self.assertTrue(cache.first('a'))
        self.assertFalse(cache.first('a'))
        self.assertTrue(cache.first('b'))

    def test_ban_alert_is_deduped(self):
        alerter = ip_guard.BanAlerter()
        self.assertTrue(alerter.should_alert('ip:1.2.3.4'))
        self.assertFalse(alerter.should_alert('ip:1.2.3.4'))
        self.assertTrue(alerter.should_alert('ip:5.6.7.8'))

    def test_ban_cache_fails_open(self):
        cache = ip_guard.BanCache()
        cache.banned = {'1.2.3.4'}
        with patch.object(ip_guard, '_session') as session:
            session.return_value.execute.side_effect = Exception('db down')
            cache.refresh()
        self.assertFalse(cache.is_stale())
        self.assertTrue(cache.is_banned('1.2.3.4'))


def _app():
    app = FastAPI()

    @app.post("/v1/things/{thing_id}")
    def create(thing_id: str):
        return {"id": thing_id}

    @app.get("/v1/health")
    def health():
        return {"ok": True}

    app.add_middleware(IpGuardMiddleware, enabled = True)
    return app


class TestMiddleware(unittest.TestCase):
    def setUp(self):
        self.cache = ip_guard.BanCache()
        self.cache.loaded_at = time.time()
        self.cache.banned = {'6.6.6.6'}
        patcher = patch('middleware.ip_guard.ban_cache', self.cache)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.client = TestClient(_app())

    @patch('middleware.ip_guard.alert_banned')
    @patch('middleware.ip_guard.submit')
    def test_a_banned_ip_is_refused(self, submit, alert):
        response = self.client.post('/v1/things/1', headers = {'X-Real-IP': '6.6.6.6'})
        self.assertEqual(response.status_code, 403)
        self.assertEqual(response.json()['i18n_code'], 'ip_banned')
        alert.assert_called_once_with('6.6.6.6', 'POST', '/v1/things/1')
        submit.assert_not_called()

    @patch('middleware.ip_guard.submit')
    def test_the_request_is_tracked_with_its_route_and_caller(self, submit):
        response = self.client.post('/v1/things/42', headers = {'X-Forwarded-For': '8.8.8.8, 10.0.0.1', 'X-Auth-Token': 'secret'})
        self.assertEqual(response.status_code, 200)
        visit = submit.call_args[0][1]
        self.assertEqual(visit['ip'], '8.8.8.8')
        self.assertEqual(visit['route'], '/v1/things/{thing_id}')
        self.assertEqual(visit['status'], 200)
        self.assertEqual(visit['auth_token'], 'secret')
        self.assertTrue(visit['audited'])

    @patch('middleware.ip_guard.submit')
    def test_infra_paths_are_never_guarded(self, submit):
        self.cache.banned = {'testclient', '6.6.6.6'}
        response = self.client.get('/v1/health', headers = {'X-Real-IP': '6.6.6.6'})
        self.assertEqual(response.status_code, 200)
        submit.assert_not_called()


class TestTrackRequest(unittest.TestCase):
    @patch.object(ip_guard, 'write_audit')
    @patch.object(ip_guard, 'link_ip_user')
    @patch.object(ip_guard, 'geolocate_ip', return_value = {'country': 'France'})
    @patch.object(ip_guard, 'record_ip', return_value = True)
    @patch.object(ip_guard, 'resolve_actor', return_value = (7, 'bob@example.com'))
    @patch.object(ip_guard, '_session')
    def test_first_seen_ip_is_geolocated_linked_and_audited(self, session, actor, record, geo, link, audit):
        ip_guard._visit_cache.seen.discard('9.9.9.9')
        ip_guard._link_cache.seen.discard('7|9.9.9.9')
        ip_guard.track_request({'ip': '9.9.9.9', 'method': 'POST', 'path': '/v1/x/1', 'route': '/v1/x/{id}', 'status': 201, 'cid': 'c', 'audited': True, 'user_token': 't'})
        geo.assert_called_once()
        link.assert_called_once_with('9.9.9.9', 7, session.return_value)
        actions = [c.args[1] for c in audit.call_args_list]
        self.assertEqual(actions, [ip_guard.ACTION_IP_FIRST_SEEN, 'POST /v1/x/{id}'])
        self.assertEqual(audit.call_args_list[1].args[2], 7)
        self.assertEqual(audit.call_args_list[1].args[3]['email'], 'bob@example.com')


class TestBanAction(unittest.TestCase):
    def setUp(self):
        self.admin = SimpleNamespace(id = 1, email = 'admin@example.com')
        self.db = MagicMock()

    def test_invalid_ip(self):
        response = controller.admin_ban_action(self.admin, 'nope', IpBanActionSchema(action = 'ban'), '1.1.1.1', self.db)
        self.assertEqual(response.status_code, 400)

    def test_own_ip_can_not_be_banned(self):
        response = controller.admin_ban_action(self.admin, '1.1.1.1', IpBanActionSchema(action = 'ban'), '1.1.1.1', self.db)
        self.assertEqual(response.status_code, 409)
        self.assertIn(b'ip_ban_self', response.body)

    @patch('controllers.admin.ip._admin_linked', return_value = ('other-admin@example.com',))
    def test_an_ip_of_an_admin_can_not_be_banned(self, linked):
        response = controller.admin_ban_action(self.admin, '2.2.2.2', IpBanActionSchema(action = 'ban', reason = 'spam'), '1.1.1.1', self.db)
        self.assertEqual(response.status_code, 409)
        self.assertIn(b'ip_ban_admin', response.body)
        self.db.commit.assert_not_called()

    @patch('controllers.admin.ip.admin_get_ip')
    @patch('controllers.admin.ip.write_audit')
    @patch('controllers.admin.ip._admin_linked', return_value = None)
    def test_ban_is_stored_cached_and_audited(self, linked, audit, get_ip):
        cache = ip_guard.BanCache()
        with patch('controllers.admin.ip.ban_cache', cache):
            controller.admin_ban_action(self.admin, '2.2.2.2', IpBanActionSchema(action = 'ban', reason = 'spam'), '1.1.1.1', self.db)
        self.assertTrue(cache.is_banned('2.2.2.2'))
        self.assertEqual(audit.call_args.args[1], ip_guard.ACTION_IP_BAN)
        self.assertEqual(audit.call_args.args[3]['reason'], 'spam')
        self.db.commit.assert_called_once()

    @patch('controllers.admin.ip.admin_get_ip')
    @patch('controllers.admin.ip.write_audit')
    @patch('controllers.admin.ip._get_ip_row', return_value = ('2.2.2.2', {'ban': {}}, None, None))
    def test_unban(self, row, audit, get_ip):
        cache = ip_guard.BanCache()
        cache.banned = {'2.2.2.2'}
        with patch('controllers.admin.ip.ban_cache', cache):
            controller.admin_ban_action(self.admin, '2.2.2.2', IpBanActionSchema(action = 'unban'), '2.2.2.2', self.db)
        self.assertFalse(cache.is_banned('2.2.2.2'))
        self.assertEqual(audit.call_args.args[1], ip_guard.ACTION_IP_UNBAN)


class TestAuditList(unittest.TestCase):
    def test_invalid_date(self):
        response = controller.admin_list_audit(MagicMock(), date_from = 'yesterday')
        self.assertEqual(response.status_code, 400)

    def test_like_is_escaped(self):
        self.assertEqual(controller._like('50%_off'), '%50\\%\\_off%')


if __name__ == '__main__':
    unittest.main()
