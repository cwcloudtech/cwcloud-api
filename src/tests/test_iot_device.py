"""The public creation of a device: nothing happens without an existing object type,
and the confirmation token is only mailed."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from fastapi import FastAPI
from fastapi.testclient import TestClient

from controllers.iot import device as controller
from database.postgres_db import get_db
from middleware.auth_guard import get_current_not_mandatory_user
from routes.iot import api_device

KNOWN = '1111111a-1111-4111-8111-111111111111'
UNKNOWN = '22222222-2222-4222-8222-222222222222'


class TestDeviceCreation(unittest.TestCase):
    def setUp(self):
        self.users = {'user@example.com': SimpleNamespace(id = 7, email = 'user@example.com')}
        self.caller = None
        self.db = MagicMock()
        self.actions = MagicMock()
        self.actions.create_customer.return_value = {'id': 'cus_1'}

        def save(user, db):
            user.id = 8
            self.users[user.email] = user
            self.actions.save(user.email)

        patches = [
            patch.object(controller.ObjectType, 'findById', lambda object_type_id, db: object() if object_type_id.lower() == KNOWN else None),
            patch.object(controller.User, 'getUserByEmail', lambda email, db: self.users.get(email)),
            patch.object(controller.User, 'save', save),
            patch.object(controller.User, 'updateConfirmation', self.actions.confirm),
            patch.object(controller.Device, 'activateDevice', self.actions.activate)
        ] + [patch.object(controller, name, getattr(self.actions, name)) for name in (
            'create_customer', 'create_gitlab_user', 'send_device_confirmation_email',
            'send_user_and_device_confirmation_email', 'send_user_confirmation_email_without_activation_link'
        ) if hasattr(controller, name)]
        for patcher in patches:
            patcher.start()
            self.addCleanup(patcher.stop)
        app = FastAPI()
        app.include_router(api_device.router, prefix = '/v1/iot')
        app.dependency_overrides[get_db] = lambda: self.db
        app.dependency_overrides[get_current_not_mandatory_user] = lambda: self.caller
        self.client = TestClient(app)

    def create(self, object_type, email):
        response = self.client.post('/v1/iot/device', json = {'typeobject_id': object_type, 'username': email})
        return response.status_code, response.json()

    def test_nothing_happens_without_the_object_type(self):
        for object_type in (UNKNOWN, 'not-an-uuid', ''):
            for email in ('user@example.com', 'new@example.com'):
                with self.subTest(object_type = object_type, email = email):
                    status, body = self.create(object_type, email)
                    self.assertEqual((status, body['i18n_code']), (404, 'typeobject_not_found'))
        self.assertEqual(self.actions.mock_calls, [])
        self.db.add.assert_not_called()

    def test_the_token_is_only_mailed(self):
        for email, mail in (('user@example.com', self.actions.send_device_confirmation_email), ('new@example.com', self.actions.send_user_and_device_confirmation_email)):
            status, body = self.create(KNOWN, email)
            self.assertEqual((status, body['i18n_code']), (201, 'device_created'))
            self.assertNotIn('token', body)
            mail.assert_called_once()
            self.assertTrue(any('confirmation/' in str(arg) for arg in mail.call_args.args))
        self.actions.save.assert_called_once_with('new@example.com')

    def test_an_admin_adds_an_active_device(self):
        self.caller = SimpleNamespace(is_admin = True)
        self.assertEqual(self.create(KNOWN.upper(), 'user@example.com')[0], 201)
        self.actions.activate.assert_called_once()
        self.actions.send_device_confirmation_email.assert_not_called()


if __name__ == '__main__':
    unittest.main()
