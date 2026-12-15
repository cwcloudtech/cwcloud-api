-- The upload date of the support ticket attachments: they're shown as messages of
-- the conversation, at that date. Empty for the files attached before.
ALTER TABLE support_ticket_attachment ADD COLUMN IF NOT EXISTS created_at VARCHAR(100);
