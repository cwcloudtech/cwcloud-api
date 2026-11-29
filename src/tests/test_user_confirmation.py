"""The confirmation link mailed at signup activates the account."""

import unittest
from datetime import datetime, timedelta
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from controllers import user as controller
from utils.jwt import jwt_decode, jwt_encode


def _token(hours = 1, **claims):
    data = {'exp': (datetime.now() + timedelta(hours = hours)).timestamp(), 'id': 7, 'email': 'bob@example.com'}
    data.update(claims)
    return jwt_encode(data)


class TestConfirmation(unittest.TestCase):
    def test_the_link_lasts_and_is_marked(self):
        link = controller.confirmation_link(SimpleNamespace(id = 7, email = 'bob@example.com'))
        data = jwt_decode(link.rsplit('/', 1)[1])
        self.assertEqual(data['purpose'], controller.CONFIRMATION_PURPOSE)
        self.assertGreater(data['exp'], (datetime.now() + timedelta(hours = controller.CONFIRMATION_TOKEN_TTL_HOURS - 1)).timestamp())

    @patch('controllers.user.Device')
    @patch('controllers.user.User')
    def test_a_valid_link_confirms(self, user, device):
        user.getUserByEmail.return_value = SimpleNamespace(id = 7, email = 'bob@example.com', confirmed = False)
        device.getUserLatestInactiveDevice.return_value = None
        response = controller.confirm_user_account(_token(purpose = controller.CONFIRMATION_PURPOSE), MagicMock())
        self.assertEqual(response.status_code, 200)
        user.updateConfirmation.assert_called_once_with(7, True, unittest.mock.ANY)

    @patch('controllers.user.User')
    def test_an_expired_link_can_be_asked_again(self, user):
        response = controller.confirm_user_account(_token(hours = -1, purpose = controller.CONFIRMATION_PURPOSE), MagicMock())
        self.assertEqual(response.status_code, 400)
        self.assertIn(b'confirmation_link_expired', response.body)
        user.updateConfirmation.assert_not_called()

    @patch('controllers.user.User')
    def test_another_token_does_not_confirm(self, user):
        response = controller.confirm_user_account(_token(purpose = 'reset_password'), MagicMock())
        self.assertEqual(response.status_code, 400)
        self.assertIn(b'invalid_jwt_token', response.body)
        user.updateConfirmation.assert_not_called()


if __name__ == '__main__':
    unittest.main()
