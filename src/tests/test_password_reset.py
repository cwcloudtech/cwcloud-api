"""A password is only reset with the token of the link mailed to its user."""

import unittest
from datetime import datetime, timedelta
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from fastapi import FastAPI
from fastapi.testclient import TestClient

from controllers import user as controller
from database.postgres_db import get_db
from routes.user import api_user
from utils.jwt import jwt_encode
from utils.security import generate_token

EMAIL = 'user@example.com'
NEW_PASSWORD = 'An0ther!Passw0rd'  # nosec B105


class TestPasswordReset(unittest.TestCase):
    def setUp(self):
        self.users = {
            EMAIL: SimpleNamespace(id = 1, email = EMAIL, password = 'hash-1'),
            'other@example.com': SimpleNamespace(id = 2, email = 'other@example.com', password = None)
        }
        self.update = MagicMock(side_effect = lambda user_id, password, db: setattr(self.users[EMAIL], 'password', 'hash-2'))
        self.mail = MagicMock()
        for target, name, value in (
            (controller.User, 'getUserByEmail', lambda email, db: self.users.get(email)),
            (controller.User, 'updateUserPasswordAndConfirm', self.update),
            (controller, 'send_forget_password_email', self.mail)
        ):
            patcher = patch.object(target, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        app = FastAPI()
        app.include_router(api_user.router, prefix = '/v1/user')
        app.dependency_overrides[get_db] = lambda: MagicMock()
        self.client = TestClient(app)

    def mailed_token(self, email = EMAIL):
        self.assertEqual(self.client.post('/v1/user/forget-password', json = {'email': email}).status_code, 200)
        return self.mail.call_args.args[1].rsplit('/', 1)[1]

    def reset(self, **payload):
        response = self.client.post('/v1/user/reset-password', json = {'email': EMAIL, 'password': NEW_PASSWORD, **payload})
        return response.status_code, response.json()['i18n_code']

    def test_the_mailed_link_works_once(self):
        token = self.mailed_token()
        self.assertEqual(self.client.get(f'/v1/user/verify/{token}').json()['email'], EMAIL)
        self.assertEqual(self.reset(token = token), (200, 'user_updated'))
        self.assertEqual(self.update.call_args.args[:2], (1, NEW_PASSWORD))
        self.assertEqual(self.reset(token = token), (400, 'reset_link_invalid'))
        self.update.assert_called_once()

    def test_without_the_mailed_token(self):
        user = self.users[EMAIL]
        valid = {'id': 1, 'email': EMAIL, 'purpose': 'password_reset', 'version': controller._password_version(user)}
        refused = {
            'none': None,
            'empty': '',
            'garbage': 'abc.def.ghi',
            'device': generate_token(user),
            'session': jwt_encode({'id': 1, 'email': EMAIL, 'confirmed': True}),
            'confirmation': controller.confirmation_link(user).rsplit('/', 1)[1],
            'other user': self.mailed_token('other@example.com'),
            'expired': jwt_encode({**valid, 'exp': (datetime.now() - timedelta(minutes = 1)).timestamp()})
        }
        for name, token in refused.items():
            with self.subTest(name):
                self.assertEqual(self.reset(token = token), (400, 'reset_link_invalid'))
        self.assertEqual(self.reset(), (400, 'reset_link_invalid'))
        self.assertEqual(self.reset(email = 'nobody@example.com', token = self.mailed_token()), (400, 'reset_link_invalid'))
        self.update.assert_not_called()

    def test_an_account_without_a_password(self):
        token = self.mailed_token('other@example.com')
        self.assertEqual(self.reset(email = 'other@example.com', token = token), (200, 'user_updated'))


if __name__ == '__main__':
    unittest.main()
