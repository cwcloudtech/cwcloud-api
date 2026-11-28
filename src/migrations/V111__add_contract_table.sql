-- ai-instruct-15: the service contract a user signs to become billable. The sign
-- link mailed to the user carries `token`; the client's identity is a snapshot of
-- the invoice details at request time; `signature` is the drawn PNG (data URL).
CREATE TABLE IF NOT EXISTS contract (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    ref VARCHAR(50) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'pending',
    token VARCHAR(100) NOT NULL,
    client jsonb NOT NULL DEFAULT '{}'::jsonb,
    signature TEXT,
    signer_ip VARCHAR(100),
    signed_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    CONSTRAINT unique_contract_token UNIQUE (token),
    CONSTRAINT unique_contract_ref UNIQUE (ref)
);

CREATE INDEX IF NOT EXISTS idx_contract_user_id ON contract(user_id);
