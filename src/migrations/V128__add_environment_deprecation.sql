-- An environment can be deprecated, in favor of another one or not.
ALTER TABLE environment ADD COLUMN IF NOT EXISTS is_deprecated BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE environment ADD COLUMN IF NOT EXISTS replacement_id INT REFERENCES environment(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_environment_replacement_id ON environment(replacement_id);
