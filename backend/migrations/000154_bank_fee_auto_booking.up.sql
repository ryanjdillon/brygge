-- Automatic booking of bank fee rows to 7700 Bankgebyrer (BRY-764). Per club
-- and off by default: the club turns it on after its revisor accepts the bank
-- statement row as the documentation. The pass books an outgoing row with no
-- counterpart account, at most bank_fee_max_amount kr, whose description
-- matches bank_fee_pattern (a Go regular expression; the settings handler
-- compiles it before it writes). The pattern default is the fee text of
-- SpareBank 1 statements; a club with another bank sets its own before it
-- turns the pass on. No row is backfilled (PLAT-1).
ALTER TABLE clubs ADD COLUMN IF NOT EXISTS bank_fee_auto_book BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE clubs ADD COLUMN IF NOT EXISTS bank_fee_pattern TEXT NOT NULL DEFAULT '^Transgebyr';
ALTER TABLE clubs ADD COLUMN IF NOT EXISTS bank_fee_max_amount NUMERIC(12,2) NOT NULL DEFAULT 200;

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'clubs_bank_fee_pattern_len'
                   AND conrelid = 'clubs'::regclass) THEN
    ALTER TABLE clubs ADD CONSTRAINT clubs_bank_fee_pattern_len CHECK (
      length(btrim(bank_fee_pattern)) BETWEEN 1 AND 200
    );
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'clubs_bank_fee_max_amount_range'
                   AND conrelid = 'clubs'::regclass) THEN
    ALTER TABLE clubs ADD CONSTRAINT clubs_bank_fee_max_amount_range CHECK (
      bank_fee_max_amount > 0 AND bank_fee_max_amount <= 1000
    );
  END IF;
END $$;
