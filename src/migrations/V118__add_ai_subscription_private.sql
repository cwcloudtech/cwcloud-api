-- Private AI subscriptions: reserved to the admins (hidden from the other cwaiapi
-- users and refused with a 403 when they prompt through it). Public by default.
ALTER TABLE ai_subscription ADD COLUMN IF NOT EXISTS private BOOLEAN NOT NULL DEFAULT false;
