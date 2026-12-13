ALTER TABLE suppliers DROP CONSTRAINT IF EXISTS suppliers_link_values;
ALTER TABLE suppliers DROP COLUMN IF EXISTS counterpart_match;
ALTER TABLE suppliers DROP COLUMN IF EXISTS bank_accounts;
