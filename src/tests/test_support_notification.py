"""The Discord notification of a new support ticket gives its title."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from controllers import support as controller


class TestTicketTitle(unittest.TestCase):
    def test_one_line_capped_and_no_mass_mention(self):
        self.assertEqual(controller.ticket_title("  My  instance\nis down "), '"My instance is down"')
        self.assertNotIn("@everyone", controller.ticket_title("@everyone help"))
        self.assertNotIn("@here", controller.ticket_title("ping @here"))
        self.assertTrue(controller.ticket_title("x" * 500).endswith('..."'))
        self.assertEqual(controller.ticket_title(None), '""')


class TestNewTicketNotification(unittest.TestCase):
    @patch('controllers.support.log_msg')
    @patch('controllers.support.add_gitlab_issue', return_value = 42)
    @patch('controllers.support.SupportTicket')
    def test_the_notification_gives_the_title(self, ticket, gitlab, log):
        saved = MagicMock(id = 7)
        ticket.return_value = saved
        payload = SimpleNamespace(severity = 'high', product = 'cwai', subject = 'Prompt fails', message = 'm',
                                  dict = lambda: {'severity': 'high', 'product': 'cwai', 'subject': 'Prompt fails', 'message': 'm'})
        with patch('controllers.support.json.dumps', return_value = '{}'):
            response = controller.add_support_ticket(SimpleNamespace(id = 1, email = 'bob@example.com'), payload, MagicMock())
        self.assertEqual(response.status_code, 201)
        messages = [c.args for c in log.call_args_list]
        self.assertIn(('INFO', '[Support] :ticket: bob@example.com opened the support ticket #7 (high severity, product cwai): "Prompt fails"'), messages)


if __name__ == '__main__':
    unittest.main()
