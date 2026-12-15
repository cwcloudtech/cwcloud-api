"""Discord notifications (log_msg) when tickets are opened, updated, replied to,
have their status changed or are deleted."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from controllers import support
from controllers.admin import admin_support


def _ticket(**kwargs):
    values = {'id': 7, 'user_id': 2, 'subject': 'Prompt fails', 'message': 'm', 'severity': 'low', 'selected_product': 'cwai', 'status': 'await agent', 'gitlab_issue_id': 3}
    values.update(kwargs)
    return SimpleNamespace(**values)


def _messages(log):
    return [c.args[1] for c in log.call_args_list]


class TestChanges(unittest.TestCase):
    def test_what_an_update_changes(self):
        payload = SimpleNamespace(severity = 'high', product = 'cwai', subject = 'New title', message = 'm')
        self.assertEqual(support.ticket_changes(_ticket(), payload), 'severity low -> high, subject')
        same = SimpleNamespace(severity = 'low', product = 'cwai', subject = 'Prompt fails', message = 'm')
        self.assertEqual(support.ticket_changes(_ticket(), same), 'no change')


class TestNotifications(unittest.TestCase):
    admin = SimpleNamespace(id = 1, email = 'admin@example.com', is_admin = True)

    @patch('controllers.support.log_msg')
    @patch('controllers.support.add_gitlab_issue_comment')
    @patch('controllers.support.SupportTicket')
    def test_a_user_updates_a_ticket(self, ticket_cls, comment, log):
        ticket_cls.getUserSupportTicket.return_value = _ticket()
        payload = SimpleNamespace(severity = 'high', product = 'cwai', subject = 'Prompt fails', message = 'more details')
        response = support.update_support_ticket(SimpleNamespace(id = 2, email = 'bob@example.com'), '7', payload, MagicMock())
        self.assertEqual(response.status_code, 200)
        self.assertIn('[Support] :pencil2: bob@example.com updated the support ticket #7 (severity low -> high, description): "Prompt fails"', _messages(log))

    @patch('controllers.admin.admin_support.log_msg')
    @patch('controllers.admin.admin_support.close_gitlab_issue')
    @patch('controllers.admin.admin_support.SupportTicketLog')
    @patch('controllers.admin.admin_support.SupportTicket')
    def test_an_admin_deletes_a_ticket(self, ticket_cls, logs, close, log):
        ticket_cls.getSupportTicket.return_value = _ticket()
        response = admin_support.delete_support_ticket(self.admin, '7', MagicMock())
        self.assertEqual(response.status_code, 200)
        self.assertIn('[Support] :wastebasket: the admin admin@example.com deleted the support ticket #7: "Prompt fails"', _messages(log))

    @patch('controllers.admin.admin_support.log_msg')
    @patch('controllers.admin.admin_support.close_gitlab_issue')
    @patch('controllers.admin.admin_support.reopen_gitlab_issue')
    @patch('controllers.admin.admin_support.SupportTicket')
    def test_an_admin_changes_the_status(self, ticket_cls, reopen, close, log):
        ticket_cls.getSupportTicket.return_value = _ticket()
        response = admin_support.reply_support_ticket(self.admin, '7', SimpleNamespace(message = '', status = 'closed'), MagicMock())
        self.assertEqual(response.status_code, 200)
        self.assertIn('[Support] :arrows_counterclockwise: the admin admin@example.com changed the status of the support ticket #7 (await agent -> closed): "Prompt fails"', _messages(log))

    @patch('controllers.admin.admin_support.log_msg')
    @patch('controllers.admin.admin_support.send_reply_to_customer_email')
    @patch('controllers.admin.admin_support.add_gitlab_issue_comment')
    @patch('controllers.admin.admin_support.User')
    @patch('controllers.admin.admin_support.SupportTicketLog')
    @patch('controllers.admin.admin_support.SupportTicket')
    def test_an_admin_replies(self, ticket_cls, logs, user, comment, mail, log):
        ticket_cls.getSupportTicket.return_value = _ticket()
        user.getUserById.return_value = SimpleNamespace(email = 'bob@example.com')
        with patch('controllers.admin.admin_support.json.dumps', return_value = '{}'):
            response = admin_support.reply_support_ticket(self.admin, '7', SimpleNamespace(message = 'Fixed', status = 'await agent'), MagicMock())
        self.assertEqual(response.status_code, 200)
        messages = _messages(log)
        self.assertIn('[Support] :speech_balloon: the admin admin@example.com replied to the support ticket #7 of bob@example.com: "Prompt fails"', messages)
        self.assertFalse(any(':arrows_counterclockwise:' in m for m in messages))


if __name__ == '__main__':
    unittest.main()
