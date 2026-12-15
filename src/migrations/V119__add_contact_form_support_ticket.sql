-- Contact forms that also open a support ticket (and its GitLab issue) for each
-- request, besides the email. Only the admins switch it on or off. Off by default.
ALTER TABLE contact_form ADD COLUMN IF NOT EXISTS support_ticket BOOLEAN NOT NULL DEFAULT false;
