DROP VIEW IF EXISTS dev_masked.clubs;
ALTER TABLE power_usage DROP COLUMN IF EXISTS billing_round_id;
DROP TABLE IF EXISTS power_billing_round_bank_rows;
DROP TABLE IF EXISTS power_billing_rounds;
ALTER TABLE clubs DROP CONSTRAINT IF EXISTS clubs_power_settings_range;
ALTER TABLE clubs DROP COLUMN IF EXISTS power_supplier_match;
ALTER TABLE clubs DROP COLUMN IF EXISTS power_min_invoice_amount;
ALTER TABLE clubs DROP COLUMN IF EXISTS power_markup_percent;
