-- male, female or '' (unknown): the {civility} and {gender} variables of the marketing campaigns
ALTER TABLE email_subscriber ADD COLUMN IF NOT EXISTS gender VARCHAR(16) NOT NULL DEFAULT '';
