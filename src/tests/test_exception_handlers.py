"""The logs of the exceptions tell where they come from, and the callers that keep
failing their authentication are refused without the database."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from fastapi import Depends, FastAPI, HTTPException
from fastapi.testclient import TestClient

from controllers.iot import device as device_controller
from database.postgres_db import get_db
from exceptions import handlers
from exceptions.CwHTTPException import CwHTTPException
from middleware import auth_guard, ip_guard as middleware
from middleware.auth_guard import get_current_user
from middleware.ip_guard import IpGuardMiddleware
from routes.iot import api_data, api_device
from utils import ip_guard


def boom():
    return None.email


def get_fake_db():
    yield MagicMock()


class TestExceptions(unittest.TestCase):
    def setUp(self):
        app = FastAPI()
        app.add_middleware(IpGuardMiddleware, enabled = True)
        handlers.register_exception_handlers(app)
        app.include_router(api_data.router, prefix = '/v1/iot')
        app.include_router(api_device.router, prefix = '/v1/iot')

        @app.get('/crash/{token}')
        def crash(token: str, db = Depends(get_db)):
            boom()

        @app.get('/me')
        def me(user = Depends(get_current_user)):
            return {'id': user.id}

        @app.get('/status/{code}')
        def status(code: int):
            raise CwHTTPException(code, {'status': 'ko', 'i18n_code': 'other'}) if code != 502 else HTTPException(502, 'bad gateway')

        app.dependency_overrides[get_db] = get_fake_db
        self.failures = ip_guard.AuthFailures(limit = 3)
        self.logged, self.quiet, self.alerts = MagicMock(), MagicMock(), MagicMock()
        self.get_key = MagicMock(side_effect = lambda secret, db: SimpleNamespace(user_id = 7, expiration_date = None) if secret == 'good' else None)
        for target, name, value in (
            (handlers, 'log_msg', self.logged), (handlers, 'quiet_log_msg', self.quiet), (middleware, 'alert_auth_failures', self.alerts),
            (middleware, 'auth_failures', self.failures), (middleware, 'submit', MagicMock()), (middleware, 'ban_cache', MagicMock(is_stale = lambda: False, is_banned = lambda ip: False)),
            (auth_guard, 'is_expired', lambda date: False), (auth_guard.ApiKeys, 'getApiKeyBySecretKey', self.get_key), (auth_guard.User, 'getUserById', lambda user_id, db: SimpleNamespace(id = user_id))
        ):
            patcher = patch.object(target, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.client = TestClient(app, raise_server_exceptions = False, headers = {'X-Real-IP': '1.2.3.4'})

    def test_the_real_error_is_logged_once(self):
        response = self.client.get('/crash/secret')
        self.assertEqual((response.status_code, response.json()), (500, {'detail': 'Internal server error'}))
        self.logged.assert_called_once()
        level, message = self.logged.call_args.args
        self.assertEqual(level, 'ERROR')
        for part in ('AttributeError', 'GET /crash/{token} from 1.2.3.4', 'tests/test_exception_handlers.py', '(boom)', "no attribute 'email'"):
            self.assertIn(part, message)
        for part in ('secret', 'postgres_db'):
            self.assertNotIn(part, message)

    def test_only_the_server_errors_are_notified(self):
        self.assertEqual(self.client.get('/status/403').status_code, 403)
        self.logged.assert_not_called()
        self.assertIn('403 other on GET /status/{code}', self.quiet.call_args.args[1])
        self.assertEqual(self.client.get('/status/503').json()['i18n_code'], 'other')
        self.client.get('/status/502')
        self.assertEqual(self.logged.call_count, 2)

    def test_iot_without_a_valid_user(self):
        device = '11111111-1111-4111-8111-111111111111'
        for headers in ({}, {'X-Auth-Token': 'bad'}):
            for method, path in (('GET', '/v1/iot/devices'), ('GET', f'/v1/iot/device/{device}'), ('DELETE', f'/v1/iot/device/{device}'), ('POST', '/v1/iot/data')):
                self.failures.failures = {}
                response = self.client.request(method, path, headers = headers, json = {'device_id': device, 'content': 'x'})
                self.assertEqual((response.status_code, response.json()['i18n_code']), (401, 'auth_failed'), (method, path))
        self.logged.assert_not_called()

    def test_a_bad_credential_is_refused_from_memory(self):
        answers = [self.client.get('/me', headers = {'X-Auth-Token': 'bad'}) for _ in range(8)]
        self.assertEqual({(a.status_code, a.json()['i18n_code']) for a in answers}, {(401, 'auth_failed')})
        self.assertEqual(self.get_key.call_count, 3)
        self.assertGreater(int(answers[-1].headers['Retry-After']), 0)
        self.alerts.assert_called_once_with('1.2.3.4', 'GET', '/me', True)

        self.assertEqual(self.client.get('/me', headers = {'X-Auth-Token': 'good'}).json(), {'id': 7})
        self.assertEqual(self.client.get('/me', headers = {'X-Auth-Token': 'bad', 'X-Real-IP': '5.6.7.8'}).status_code, 401)
        self.assertEqual(self.get_key.call_count, 5)

    def test_the_other_endpoints_stay_open_with_an_expired_token(self):
        for _ in range(5):
            self.client.get('/me', headers = {'X-Auth-Token': 'bad'})
        self.assertEqual(self.client.get('/status/403', headers = {'X-Auth-Token': 'bad'}).status_code, 403)

    def test_an_admin_adds_a_device_without_a_confirmation(self):
        db = MagicMock()
        payload = SimpleNamespace(username = 'user@example.com', dict = lambda: {'username': 'user@example.com'})
        with patch.object(device_controller.User, 'getUserByEmail', return_value = SimpleNamespace(id = 7, email = 'user@example.com')), \
                patch.object(device_controller, 'send_device_confirmation_email') as send:
            response = device_controller.add_device(SimpleNamespace(is_admin = True), payload, db)
        self.assertEqual(response.status_code, 201)
        send.assert_not_called()

    def test_without_a_credential_only_the_endpoint_is_refused(self):
        for _ in range(5):
            self.assertEqual(self.client.get('/me').status_code, 401)
        self.assertEqual(self.client.get('/status/403').status_code, 403)
        self.alerts.assert_called_once_with('1.2.3.4', 'GET', '/me', False)

    def test_the_limit_ends_and_can_be_disabled(self):
        with patch('utils.ip_guard.time.time', return_value = 1000):
            self.assertEqual([self.failures.record('a') for _ in range(4)], [False, False, True, False])
            self.assertEqual(self.failures.retry_after('a'), 60)
        with patch('utils.ip_guard.time.time', return_value = 1060):
            self.assertEqual(self.failures.retry_after('a'), 0)
            self.assertFalse(self.failures.record('a'))
        disabled = ip_guard.AuthFailures(limit = 0)
        for _ in range(20):
            disabled.record('a')
        self.assertEqual(disabled.retry_after('a'), 0)


if __name__ == '__main__':
    unittest.main()
