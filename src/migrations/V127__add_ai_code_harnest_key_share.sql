-- The subscription key of a code harnest can be shared by its owner with other cwaiapi users:
-- they can prompt with it, never see the key nor edit it (same model as ai_adapter_share).
CREATE TABLE IF NOT EXISTS ai_code_harnest_key_share (
    key_id UUID NOT NULL REFERENCES ai_code_harnest_key(id) ON DELETE CASCADE,
    user_id INT NOT NULL REFERENCES "user"(id) ON DELETE CASCADE,
    created_at TIMESTAMP NOT NULL DEFAULT NOW(),
    PRIMARY KEY (key_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_ai_code_harnest_key_share_user_id ON ai_code_harnest_key_share(user_id);
