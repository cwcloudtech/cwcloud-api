-- Order of the external adapters in the lists of models, after the AI subscriptions.
-- The existing ones keep the order they had: alphabetical.
ALTER TABLE ai_adapter ADD COLUMN IF NOT EXISTS position INT NOT NULL DEFAULT 0;

UPDATE ai_adapter a SET position = o.position
FROM (SELECT id, row_number() OVER (ORDER BY name, id) - 1 AS position FROM ai_adapter) o
WHERE a.id = o.id;
