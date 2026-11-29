-- IP management (ported from uprodit) and the audit trail. Same schema on every
-- edition (ce/ee), the state lives in jsonb `data` columns:
--   ip_address.data      = {"geo": {...}, "ban": {"reason", "by", "at"}}  (banned <=> data ? 'ban')
--   ip_address_user.data = {"count": <distinct days the user was seen on this ip>}
--   audit_log.data       = {"method", "path", "route", "status", "ip", "cid", "email", "details"}
CREATE TABLE IF NOT EXISTS ip_address (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    ip VARCHAR(64) NOT NULL,
    data jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_ip_address_ip UNIQUE (ip)
);

CREATE INDEX IF NOT EXISTS idx_ip_address_banned ON ip_address ((data ? 'ban'));
CREATE INDEX IF NOT EXISTS idx_ip_address_updated_at ON ip_address (updated_at);

CREATE TABLE IF NOT EXISTS ip_address_user (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    ip VARCHAR(64) NOT NULL REFERENCES ip_address(ip) ON DELETE CASCADE,
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    data jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_ip_address_user UNIQUE (ip, user_id)
);

CREATE INDEX IF NOT EXISTS idx_ip_address_user_user_id ON ip_address_user (user_id);

CREATE TABLE IF NOT EXISTS audit_log (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id INT REFERENCES "user"(id) ON DELETE SET NULL,
    action VARCHAR(255) NOT NULL,
    data jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMP NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_log_created_at ON audit_log (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_log_user_id ON audit_log (user_id);
CREATE INDEX IF NOT EXISTS idx_audit_log_action ON audit_log (action);
