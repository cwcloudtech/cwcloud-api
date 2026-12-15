"""Support ticket attachments: the upload date and the uploader, so that the
conversation shows each one as a message (an image is previewed); the files
attached before the date was recorded keep an empty one."""

import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from controllers import support


class TestAttachmentsJson(unittest.TestCase):
    @patch('controllers.support.User')
    @patch('controllers.support.SupportTicketAttachment')
    def test_type_date_and_uploader(self, attachment_cls, user):
        attachment_cls.getAttachmentsByTicketId.return_value = [
            SimpleNamespace(id = 1, name = 'shot.png', mime_type = 'image/png', created_at = '2026-12-16T10:00:00', user_id = 2),
            SimpleNamespace(id = 2, name = 'old.log', mime_type = 'text/plain', created_at = None, user_id = 2),
            SimpleNamespace(id = 3, name = 'fix.pdf', mime_type = 'application/pdf', created_at = '2026-12-16T11:00:00', user_id = 1),
        ]
        users = {1: SimpleNamespace(id = 1, email = 'admin@example.com', is_admin = True), 2: SimpleNamespace(id = 2, email = 'bob@example.com', is_admin = False)}
        user.getUserById.side_effect = lambda user_id, db: users.get(user_id)
        result = support.attachments_json(SimpleNamespace(id = 2, is_admin = False), 7, MagicMock())
        self.assertEqual(result[0], {'id': 1, 'name': 'shot.png', 'mime_type': 'image/png', 'created_at': '2026-12-16T10:00:00',
                                     'user': {'id': 2, 'email': 'bob@example.com', 'is_admin': False}, 'has_rights': True})
        self.assertIsNone(result[1]['created_at'])
        self.assertEqual(result[2]['user'], {'id': 1, 'email': 'admin@example.com', 'is_admin': True})
        self.assertFalse(result[2]['has_rights'])
        self.assertEqual(user.getUserById.call_count, 2)


class TestUpload(unittest.TestCase):
    @patch('controllers.support.log_msg')
    @patch('controllers.support.upload_to_attachment_bucket', return_value = {'status': 'ok'})
    @patch('controllers.support.SupportTicketAttachment')
    @patch('controllers.support.SupportTicket')
    def test_the_upload_date_and_the_notification(self, ticket_cls, attachment_cls, upload, log):
        ticket_cls.getUserSupportTicket.return_value = SimpleNamespace(id = 7, subject = 'Instance down')
        file = SimpleNamespace(filename = 'shot.png', content_type = 'image/png', file = MagicMock(read = lambda: b'png'))
        with patch('controllers.support.open', create = True), patch('controllers.support.os.makedirs'):
            response = support.attach_file_to_ticket_by_id(SimpleNamespace(id = 2, email = 'bob@example.com', is_admin = False), '7', [file], MagicMock())
        self.assertEqual(response.status_code, 200)
        self.assertRegex(attachment_cls.call_args.kwargs['created_at'], r'^\d{4}-\d{2}-\d{2}T')
        self.assertIn('[Support] :paperclip: bob@example.com attached the file "shot.png" to the support ticket #7: "Instance down"', [c.args[1] for c in log.call_args_list])


if __name__ == '__main__':
    unittest.main()
