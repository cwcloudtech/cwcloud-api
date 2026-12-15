"""Contact forms that also open a support ticket: switched by the admins only,
the ticket goes to the form's owner (never to the account of the typed email)."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from fastapi import FastAPI
from fastapi.testclient import TestClient

from controllers import support
from controllers.admin import admin_contact_form as admin_controller
from database.postgres_db import get_db
from routes.contact_form import api_contact_request
from schemas.ContactForm import AdminContactFormSchema, AdminContactFormUpdateSchema, ContactFormSchema


def _payload(**kwargs):
    values = {'name': 'form', 'mail_from': 'from@example.com', 'mail_to': 'to@example.com'}
    values.update(kwargs)
    return values


class TestSwitch(unittest.TestCase):
    def test_off_by_default_and_not_in_the_users_schema(self):
        self.assertFalse(AdminContactFormSchema(**_payload(user_id = 1)).support_ticket)
        self.assertIsNone(AdminContactFormUpdateSchema(**_payload()).support_ticket)
        self.assertNotIn('support_ticket', ContactFormSchema(**_payload(support_ticket = True)).dict())

    @patch('controllers.admin.admin_contact_form.ContactForm')
    def test_the_admin_switches_it_with_the_put(self, form):
        form.findContactFormById.return_value = SimpleNamespace(user_id = 1, hash = 'abc')
        db = MagicMock()
        admin_controller.update_form('f-1', AdminContactFormUpdateSchema(**_payload(support_ticket = True)), db)
        form.updateSupportTicket.assert_called_once_with('f-1', True, db)
        form.updateSupportTicket.reset_mock()
        admin_controller.update_form('f-1', AdminContactFormUpdateSchema(**_payload()), db)
        form.updateSupportTicket.assert_not_called()

    @patch('controllers.admin.admin_contact_form.User')
    @patch('controllers.admin.admin_contact_form.ContactForm')
    def test_the_admin_creates_it_switched_on(self, form, user):
        user.getUserById.return_value = SimpleNamespace(id = 1)
        created = SimpleNamespace(name = 'form', id = 'f-1', save = MagicMock())
        form.return_value = created
        response = admin_controller.add_form(AdminContactFormSchema(**_payload(user_id = 1, support_ticket = True)), MagicMock())
        self.assertEqual(response.status_code, 201)
        self.assertIs(created.support_ticket, True)


class TestTicket(unittest.TestCase):
    @patch('controllers.support.add_gitlab_issue', return_value = 7)
    @patch('controllers.support.SupportTicket')
    @patch('controllers.support.User')
    def test_the_ticket_goes_to_the_forms_owner(self, user, ticket_cls, gitlab):
        user.getUserById.return_value = SimpleNamespace(id = 5)
        ticket = SimpleNamespace(id = 42, subject = 'Hello', save = MagicMock())
        ticket_cls.return_value = ticket
        form = SimpleNamespace(id = 'f-1', name = 'form-abc', user_id = 5)
        body = {'message': 'Need help', 'host': '1.2.3.4', 'firstname': 'Ada', 'name': 'L', 'phone': ''}
        self.assertEqual(support.open_contact_form_ticket(form, 'victim@example.com', 'Hello', body, MagicMock()), 42)
        user.getUserByEmailInsensitive.assert_not_called()
        kwargs = ticket_cls.call_args.kwargs
        self.assertEqual(kwargs['user_id'], 5)
        self.assertEqual(kwargs['selected_product'], 'contact form')
        self.assertIn('From: victim@example.com', kwargs['message'])
        self.assertIn('Need help', kwargs['message'])
        self.assertEqual(gitlab.call_args.args[1], 'victim@example.com')
        ticket_cls.attach_gitlab_issue.assert_called_once()

    @patch('controllers.support.add_gitlab_issue', side_effect = RuntimeError('gitlab down'))
    @patch('controllers.support.SupportTicket')
    @patch('controllers.support.User')
    def test_a_failure_doesnt_raise(self, user, ticket_cls, gitlab):
        user.getUserById.return_value = SimpleNamespace(id = 5)
        ticket_cls.return_value = SimpleNamespace(id = 42, subject = 's', save = MagicMock())
        form = SimpleNamespace(id = 'f-1', name = 'form-abc', user_id = 5)
        self.assertIsNone(support.open_contact_form_ticket(form, 'a@example.com', 's', {'message': 'm'}, MagicMock()))


class TestTicketHtml(unittest.TestCase):
    @patch('controllers.support.add_gitlab_issue', return_value = 7)
    @patch('controllers.support.SupportTicket')
    @patch('controllers.support.User')
    def test_an_html_message_becomes_markdown(self, user, ticket_cls, gitlab):
        user.getUserById.return_value = SimpleNamespace(id = 5)
        ticket_cls.return_value = SimpleNamespace(id = 42, subject = 's', save = MagicMock())
        form = SimpleNamespace(id = 'f-1', name = 'form-abc', user_id = 5)
        support.open_contact_form_ticket(form, 'a@example.com', 's', {'message': '<p>Hello <b>team</b></p>'}, MagicMock())
        message = ticket_cls.call_args.kwargs['message']
        self.assertIn('Hello **team**', message)
        self.assertNotIn('<p>', message)
        self.assertIn('Hello **team**', gitlab.call_args.args[3])


class TestContactRequest(unittest.TestCase):
    def setUp(self):
        app = FastAPI()
        app.include_router(api_contact_request.router, prefix = '/v1/contact')
        app.dependency_overrides[get_db] = lambda: MagicMock()
        self.client = TestClient(app)
        self.request = {'id': '3fa85f64-5717-4562-b3fc-2c963f66afa6', 'email': 'a@example.com', 'subject': 's', 'message': 'm'}

    def _send(self, support_ticket, result = None, status_code = 200):
        form = SimpleNamespace(id = 'f-1', name = 'form-abc', user_id = 5, trusted_ips = '', mail_from = 'f@example.com', mail_to = 't@example.com', copyright_name = '', logo_url = '', support_ticket = support_ticket)
        with patch('routes.contact_form.api_contact_request.get_form_by_id', return_value = form), \
             patch('routes.contact_form.api_contact_request.send_contact_form_request', return_value = result or {'status': True}), \
             patch('routes.contact_form.api_contact_request.open_contact_form_ticket') as ticket:
            response = self.client.post('/v1/contact', json = self.request)
        self.assertEqual(response.status_code, status_code)
        return ticket

    def test_the_email_and_the_ticket_when_switched_on(self):
        self.assertEqual(self._send(True).call_count, 1)

    def test_the_email_only_when_switched_off(self):
        self._send(False).assert_not_called()

    def test_no_ticket_when_the_email_isnt_sent(self):
        spam = {'status': 'ko', 'i18n_code': 'spam', 'http_code': 400, 'error': 'Body is detected as spam', 'cid': 'c'}
        self._send(True, spam, 400).assert_not_called()
        limited = {'status': 'ko', 'i18n_code': 'cf_rate_limiting', 'http_code': 429, 'error': 'rate limit', 'cid': 'c'}
        self._send(True, limited, 429).assert_not_called()
        failed = {'status': 'ko', 'i18n_code': 'mail_failed', 'http_code': 500, 'error': 'smtp down', 'cid': 'c'}
        self._send(True, failed, 500).assert_not_called()
        self._send(True, {'status': 'ok', 'disabled': True, 'response': 'Email third part is disabled'}).assert_not_called()
        self.assertEqual(self._send(True, {'status': 'ok'}).call_count, 1)


if __name__ == '__main__':
    unittest.main()
