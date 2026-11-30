"""Admin contact forms: the owner is picked by id (a JSON number from the UI)."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from controllers.admin import admin_contact_form as controller
from schemas.ContactForm import AdminContactFormSchema, AdminContactFormUpdateSchema


def _payload(**kwargs):
    values = {'name': 'form', 'mail_from': 'from@example.com', 'mail_to': 'to@example.com'}
    values.update(kwargs)
    return values


class TestAdminContactForm(unittest.TestCase):
    def test_the_owner_id_is_a_number(self):
        self.assertEqual(AdminContactFormSchema(**_payload(user_id = 12)).user_id, 12)
        self.assertEqual(AdminContactFormSchema(**_payload(user_id = "12")).user_id, 12)
        self.assertIsNone(AdminContactFormUpdateSchema(**_payload()).user_id)

    @patch('controllers.admin.admin_contact_form.User')
    def test_unknown_owner(self, user):
        user.getUserById.return_value = None
        response = controller.add_form(AdminContactFormSchema(**_payload(user_id = 99)), MagicMock())
        self.assertEqual(response.status_code, 404)

    @patch('controllers.admin.admin_contact_form.User')
    @patch('controllers.admin.admin_contact_form.ContactForm')
    def test_update_keeps_trusted_ips_and_changes_the_owner(self, form, user):
        form.findContactFormById.return_value = SimpleNamespace(user_id = 1, hash = 'abc')
        user.getUserById.return_value = SimpleNamespace(id = 2)
        db = MagicMock()
        payload = AdminContactFormUpdateSchema(**_payload(user_id = 2, trusted_ips = '1.2.3.4'))
        response = controller.update_form('f-1', payload, db)
        self.assertEqual(response.status_code, 200)
        form.updateOwner.assert_called_once_with('f-1', 2, db)
        form.updateInfo.assert_called_once_with('f-1', 'form-abc', 'from@example.com', 'to@example.com', '', '', '1.2.3.4', db)


if __name__ == '__main__':
    unittest.main()
