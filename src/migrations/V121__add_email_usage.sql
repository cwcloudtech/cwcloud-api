-- Emails sent by the users (email API, contact forms...): one line per user and
-- per month (YYYY-MM, UTC), +1 per address in "to", "cc" or "bcc". Same schema on
-- every edition (ce/ee).
--   email_usage.data = {"<source>": <count>}  (email_api, admin_email_api, contact_form)
CREATE TABLE IF NOT EXISTS email_usage (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    month VARCHAR(7) NOT NULL,
    count INT NOT NULL DEFAULT 0,
    data jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_email_usage_user_month UNIQUE (user_id, month)
);

CREATE INDEX IF NOT EXISTS idx_email_usage_month ON email_usage (month);
