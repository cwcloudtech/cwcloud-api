-- The user chooses one of the code harnests the administrators have added, instead of a fixed
-- type. The existing keys get the first one; without any, their owner has to choose it.
ALTER TABLE ai_code_harnest_key ADD COLUMN IF NOT EXISTS runner_id UUID REFERENCES ai_code_harnest_runner(id) ON DELETE SET NULL;

UPDATE ai_code_harnest_key SET runner_id = (SELECT id FROM ai_code_harnest_runner ORDER BY name LIMIT 1) WHERE runner_id IS NULL;

ALTER TABLE ai_code_harnest_key DROP COLUMN IF EXISTS harnest;

-- Like the subscriptions: a private code harnest is reserved to the administrators.
ALTER TABLE ai_code_harnest_runner ADD COLUMN IF NOT EXISTS private BOOLEAN NOT NULL DEFAULT FALSE;
