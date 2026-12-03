-- MCP servers (Model Context Protocol) managed by the admins, whose tools are
-- injected into the CWAI assistant of the users who can access them: the owner,
-- the users it's shared with, or every cwaiapi user when it's public (same model
-- as ai_adapter / ai_adapter_share).
CREATE TABLE IF NOT EXISTS ai_mcp_server (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    name VARCHAR(255) NOT NULL,
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    url TEXT NOT NULL,
    username VARCHAR,
    password VARCHAR,
    headers JSONB NOT NULL DEFAULT '[]'::jsonb,
    timeout INT NOT NULL DEFAULT 30,
    check_tls BOOLEAN NOT NULL DEFAULT TRUE,
    is_public BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_ai_mcp_server_name UNIQUE (name)
);

CREATE TABLE IF NOT EXISTS ai_mcp_server_share (
    server_id uuid NOT NULL REFERENCES ai_mcp_server(id) ON DELETE CASCADE,
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    PRIMARY KEY (server_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_ai_mcp_server_share_user_id ON ai_mcp_server_share(user_id);
