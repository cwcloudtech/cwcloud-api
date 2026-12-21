"""Emails counted per user and per month: +1 per to/cc/bcc address, given back
when the sending fails."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from fastapi import FastAPI
from fastapi.testclient import TestClient

from database.postgres_db import get_db
from middleware.auth_guard import admin_required, get_current_active_user
from middleware.emailapi_guard import emailapi_required
from routes.admin.email import api_admin_email
from routes.contact_form import api_contact_request
from routes.email import api_email
from utils import email_usage

USER = SimpleNamespace(id = 5, email = 'bob@example.com', is_admin = False)


def usage_db(count = 1):
    db = MagicMock()
    db.execute.return_value.first.return_value = (count,)
    return db


def updates(db):
    """(added or removed, params) of each update of the count."""
    return [('add' if c.args[0] is email_usage._ADD else 'remove', c.args[1]) for c in db.execute.call_args_list]


class TestCountRecipients(unittest.TestCase):
    def test_one_per_address(self):
        self.assertEqual(email_usage.count_recipients({'to': ['a@x.fr', 'b@x.fr'], 'cc': ['c@x.fr'], 'bcc': ['d@x.fr', 'e@x.fr']}), 5)
        self.assertEqual(email_usage.count_recipients({'to': 'a@x.fr; b@x.fr', 'cc': None}), 2)

    def test_an_address_is_mailed_once(self):
        self.assertEqual(email_usage.count_recipients({'to': ['a@x.fr'], 'cc': ['A@x.fr'], 'bcc': ['a@x.fr', 'b@x.fr']}), 2)

    def test_the_default_recipient(self):
        self.assertEqual(email_usage.count_recipients({'to': None}), 1)


class TestSendAndCount(unittest.TestCase):
    def _send(self, db, send):
        return email_usage.send_and_count(USER, {'to': ['a@x.fr', 'b@x.fr']}, email_usage.SOURCE_EMAIL_API, db, send)

    def test_sent(self):
        db = usage_db(12)
        with patch('utils.email_usage.add_to_counter') as counter, patch('utils.email_usage.set_gauge') as gauge:
            self.assertEqual(self._send(db, lambda: {'status': 'ok'}), {'status': 'ok'})
        self.assertEqual([(kind, p['user_id'], p['nb'], p['source']) for kind, p in updates(db)], [('add', 5, 2, 'email_api')])
        counter.assert_called_once_with(email_usage._emails_sent, 2, {'source': 'email_api', 'user_email': 'bob@example.com'})
        self.assertEqual(gauge.call_args.args[1], 12)

    def test_given_back_when_it_fails(self):
        for result in ({'status': 'ko'}, {'status': 'ok', 'disabled': True}):
            db = usage_db()
            self._send(db, lambda result = result: result)
            self.assertEqual([kind for kind, _ in updates(db)], ['add', 'remove'])

    def test_given_back_when_it_raises(self):
        db = usage_db()
        with self.assertRaises(RuntimeError):
            self._send(db, MagicMock(side_effect = RuntimeError('smtp')))
        self.assertEqual([kind for kind, _ in updates(db)], ['add', 'remove'])

    def test_sent_even_if_it_cant_be_counted(self):
        db = MagicMock()
        db.execute.side_effect = RuntimeError('db down')
        self.assertEqual(self._send(db, lambda: {'status': 'ok'}), {'status': 'ok'})
        db.rollback.assert_called_once()


class TestRoutes(unittest.TestCase):
    def setUp(self):
        self.db = usage_db()
        app = FastAPI()
        app.include_router(api_email.router, prefix = '/email')
        app.include_router(api_admin_email.router, prefix = '/admin/email')
        app.include_router(api_contact_request.router, prefix = '/contactreq')
        app.dependency_overrides[get_db] = lambda: self.db
        for guard in (get_current_active_user, emailapi_required, admin_required):
            app.dependency_overrides[guard] = lambda: USER
        self.client = TestClient(app)
        self.email = {'from': 'bob@example.com', 'to': 'a@example.com,b@example.com', 'cc': 'c@example.com', 'subject': 's', 'content': 'c'}

    def test_the_email_apis(self):
        for path, module, source in (('/email', 'routes.email.api_email', 'email_api'), ('/admin/email', 'routes.admin.email.api_admin_email', 'admin_email_api')):
            self.db.reset_mock()
            with patch(module + '.EMAIL_ADAPTER') as adapter, patch(module + '.track_log'):
                adapter.return_value.is_disabled.return_value = False
                adapter.return_value.send.return_value = {'status': 'ok'}
                response = self.client.post(path, json = self.email)
            self.assertEqual(response.json(), {'status': 'ok'})
            self.assertEqual([(kind, p['nb'], p['source']) for kind, p in updates(self.db)], [('add', 3, source)])

    def test_the_contact_form_counts_on_its_owner(self):
        form = SimpleNamespace(id = 'f-1', name = 'form', user_id = 5, trusted_ips = '', mail_from = 'f@example.com', mail_to = 't@example.com', copyright_name = '', logo_url = '', support_ticket = False)
        with patch('routes.contact_form.api_contact_request.get_form_by_id', return_value = form), \
             patch('routes.contact_form.api_contact_request.User') as user, \
             patch('routes.contact_form.api_contact_request.send_contact_form_request', return_value = {'status': 'ok'}):
            user.getUserById.return_value = USER
            response = self.client.post('/contactreq', json = {'id': '3fa85f64-5717-4562-b3fc-2c963f66afa6', 'email': 'a@example.com', 'subject': 's', 'message': 'm'})
        self.assertEqual(response.status_code, 200)
        self.assertEqual([(kind, p['user_id'], p['nb'], p['source']) for kind, p in updates(self.db)], [('add', 5, 1, 'contact_form')])


if __name__ == '__main__':
    unittest.main()
