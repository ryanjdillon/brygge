-- Link Tildel's outgoing bank rows to a supplier (BRY-762). bank_accounts are
-- the supplier's creditor account numbers, digits only; a row whose
-- to_account has the same digits belongs to the supplier. counterpart_match
-- is a case-blind piece of text that the row's counterpart contains, used
-- when no account number matches ('' for none). The treasurer enters both;
-- nothing is seeded (PLAT-1).
ALTER TABLE suppliers ADD COLUMN IF NOT EXISTS bank_accounts TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE suppliers ADD COLUMN IF NOT EXISTS counterpart_match TEXT NOT NULL DEFAULT '';

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'suppliers_link_values'
                   AND conrelid = 'suppliers'::regclass) THEN
    ALTER TABLE suppliers ADD CONSTRAINT suppliers_link_values CHECK (
      cardinality(bank_accounts) <= 10
      -- array_to_string drops NULLs and an empty element reads as no
      -- element, so both are refused on their own.
      AND array_position(bank_accounts, NULL) IS NULL
      AND NOT ('' = ANY(bank_accounts))
      AND array_to_string(bank_accounts, ',') ~ '^([0-9]{6,34}(,[0-9]{6,34})*)?$'
      AND length(counterpart_match) <= 100
      AND counterpart_match = btrim(counterpart_match)
    );
  END IF;
END $$;
