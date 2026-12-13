-- dev_masked.clubs selects the bank fee columns; the repeatable file rebuilds
-- the view after migrate, so drop it first here.
DROP VIEW IF EXISTS dev_masked.clubs;
ALTER TABLE clubs DROP CONSTRAINT IF EXISTS clubs_bank_fee_max_amount_range;
ALTER TABLE clubs DROP CONSTRAINT IF EXISTS clubs_bank_fee_pattern_len;
ALTER TABLE clubs DROP COLUMN IF EXISTS bank_fee_max_amount;
ALTER TABLE clubs DROP COLUMN IF EXISTS bank_fee_pattern;
ALTER TABLE clubs DROP COLUMN IF EXISTS bank_fee_auto_book;
