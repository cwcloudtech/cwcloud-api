-- ai-instruct-12: a user's connections to other CWCloud API instances (tenants):
-- a name, the instance's API URL and an API token of that instance. The CWAI
-- agent's cwcloud_api tool can then call those instances on the user's behalf.
CREATE TABLE IF NOT EXISTS api_tenant (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    name VARCHAR(100) NOT NULL,
    url TEXT NOT NULL,
    token TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_api_tenant_name UNIQUE (user_id, name)
);

CREATE INDEX IF NOT EXISTS idx_api_tenant_user_id ON api_tenant(user_id);
