-- Every cwaiapi user can have their own MCP servers, like their AI adapters: the
-- name is unique per owner.
ALTER TABLE ai_mcp_server DROP CONSTRAINT IF EXISTS unique_ai_mcp_server_name;
ALTER TABLE ai_mcp_server ADD CONSTRAINT unique_ai_mcp_server_name UNIQUE (name, user_id);

-- The users who accepted the tools of somebody else's MCP server in their assistant
-- (needed when its owner isn't an admin).
CREATE TABLE IF NOT EXISTS ai_mcp_server_activation (
    server_id uuid NOT NULL REFERENCES ai_mcp_server(id) ON DELETE CASCADE,
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    PRIMARY KEY (server_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_ai_mcp_server_activation_user_id ON ai_mcp_server_activation(user_id);
