-- Application settings an admin changes from the UI (one jsonb document per key).
-- `default_features`: the feature flags switched on when a user signs the
-- service contract (ee), on top of `billable`.
CREATE TABLE IF NOT EXISTS app_setting (
    key VARCHAR(100) PRIMARY KEY,
    data jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMP NOT NULL DEFAULT NOW()
);

INSERT INTO app_setting (key, data)
VALUES ('default_features', '{"daasapi": true, "faasapi": true, "cwaiapi": true, "k8sapi": false, "emailapi": false, "iotapi": false, "monitorapi": false, "storageapi": false}'::jsonb)
ON CONFLICT (key) DO NOTHING;
