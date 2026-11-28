-- A CWCloud API tenant can be shared by its owner with other users having the
-- cwaiapi flag: they can use it through the CWAI assistant, never see its token
-- nor edit it (same model as ai_adapter_share).
CREATE TABLE IF NOT EXISTS api_tenant_share (
    tenant_id uuid NOT NULL REFERENCES api_tenant(id) ON DELETE CASCADE,
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_api_tenant_share_user_id ON api_tenant_share(user_id);
