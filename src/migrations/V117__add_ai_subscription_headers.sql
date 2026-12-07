-- Optional extra HTTP headers of the AI subscriptions (global/ai-instruct-2):
-- [{"name": "...", "value": "..."}], sent with every request to the model API
-- (a gateway or proxy header, a tenant or tracing header...).
ALTER TABLE ai_subscription ADD COLUMN IF NOT EXISTS headers JSONB NOT NULL DEFAULT '[]'::jsonb;
