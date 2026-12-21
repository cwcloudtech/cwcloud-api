-- Marketing email campaigns (feature emailapi). Everything belongs to a user:
-- the mailing lists, their subscribers, the campaigns (one email to one or more
-- lists) and the sending settings. Starting a campaign queues one line per
-- recipient, sent spaced out by the API through the same way as the email API
-- (and its monthly quota). Same schema on every edition (ce/ee).
--   email_subscriber.status = subscribed | unsubscribed (link of every email) | bounced
--   email_subscriber.source = manual | import
--   email_campaign.status   = draft | scheduled | sending | paused | sent | cancelled
--   email_campaign.lists    = ["<email_list.id>", ...]
--   email_campaign_queue.status = pending | sent | failed | skipped
--   email_campaign_queue.next_at = no attempt before, attempted_at = the last one (what the limits count)
--   email_campaign_settings.data = {per_minute, per_hour, per_day, company, website, footer, banner_color, lang}
CREATE TABLE IF NOT EXISTS email_list (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    name VARCHAR(190) NOT NULL,
    description VARCHAR(500) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_email_list_user ON email_list (user_id);

CREATE TABLE IF NOT EXISTS email_subscriber (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    email VARCHAR(190) NOT NULL,
    first_name VARCHAR(120) NOT NULL DEFAULT '',
    last_name VARCHAR(120) NOT NULL DEFAULT '',
    status VARCHAR(16) NOT NULL DEFAULT 'subscribed',
    source VARCHAR(16) NOT NULL DEFAULT 'manual',
    token VARCHAR(64) NOT NULL,
    unsubscribed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_email_subscriber_user_email UNIQUE (user_id, email),
    CONSTRAINT unique_email_subscriber_token UNIQUE (token)
);

CREATE TABLE IF NOT EXISTS email_list_member (
    list_id uuid NOT NULL REFERENCES email_list(id) ON DELETE CASCADE,
    subscriber_id uuid NOT NULL REFERENCES email_subscriber(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (list_id, subscriber_id)
);

CREATE INDEX IF NOT EXISTS idx_email_list_member_subscriber ON email_list_member (subscriber_id);

CREATE TABLE IF NOT EXISTS email_campaign (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    name VARCHAR(190) NOT NULL DEFAULT '',
    from_email VARCHAR(190) NOT NULL DEFAULT '',
    from_name VARCHAR(190) NOT NULL DEFAULT '',
    reply_to VARCHAR(190) NOT NULL DEFAULT '',
    subject VARCHAR(255) NOT NULL DEFAULT '',
    preheader VARCHAR(255) NOT NULL DEFAULT '',
    heading VARCHAR(255) NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    lists jsonb NOT NULL DEFAULT '[]'::jsonb,
    status VARCHAR(16) NOT NULL DEFAULT 'draft',
    scheduled_at TIMESTAMPTZ,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_email_campaign_user ON email_campaign (user_id);
CREATE INDEX IF NOT EXISTS idx_email_campaign_status ON email_campaign (status, scheduled_at);

CREATE TABLE IF NOT EXISTS email_campaign_queue (
    id BIGSERIAL PRIMARY KEY,
    campaign_id uuid NOT NULL REFERENCES email_campaign(id) ON DELETE CASCADE,
    subscriber_id uuid NOT NULL REFERENCES email_subscriber(id) ON DELETE CASCADE,
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    email VARCHAR(190) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    attempts INT NOT NULL DEFAULT 0,
    next_at TIMESTAMPTZ,
    attempted_at TIMESTAMPTZ,
    error VARCHAR(500) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_email_campaign_queue_recipient UNIQUE (campaign_id, subscriber_id)
);

CREATE INDEX IF NOT EXISTS idx_email_campaign_queue_status ON email_campaign_queue (campaign_id, status);
CREATE INDEX IF NOT EXISTS idx_email_campaign_queue_attempted ON email_campaign_queue (user_id, attempted_at);
CREATE INDEX IF NOT EXISTS idx_email_campaign_queue_subscriber ON email_campaign_queue (subscriber_id);

CREATE TABLE IF NOT EXISTS email_campaign_attachment (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    campaign_id uuid NOT NULL REFERENCES email_campaign(id) ON DELETE CASCADE,
    file_name VARCHAR(190) NOT NULL,
    mime_type VARCHAR(120) NOT NULL,
    size BIGINT NOT NULL DEFAULT 0,
    data BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_email_campaign_attachment_campaign ON email_campaign_attachment (campaign_id);

CREATE TABLE IF NOT EXISTS email_campaign_settings (
    user_id INT PRIMARY KEY REFERENCES "user"(id) ON DELETE CASCADE,
    data jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
