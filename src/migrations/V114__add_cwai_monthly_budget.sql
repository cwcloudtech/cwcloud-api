-- CWAI monthly budget of a user, in the currency of the instance (PRICE_UNIT).
-- NULL means no limit; 100 by default, for the existing users too.
ALTER TABLE "user" ADD COLUMN IF NOT EXISTS cwai_monthly_budget NUMERIC(12, 2) DEFAULT 100;
