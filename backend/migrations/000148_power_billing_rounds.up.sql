-- Power billing rounds (BRY-722, ACC-16). The treasurer picks the club's
-- power cost for a period (ticked bank rows and manual entries), enters the
-- purchased kWh, and Brygge bills the unbilled usage as draft fakturas.

-- Per-club settings. The defaults bill at cost with no minimum and offer no
-- bank rows: no club inherits another club's choices (PLAT-1).
ALTER TABLE clubs ADD COLUMN IF NOT EXISTS power_markup_percent NUMERIC(6,2) NOT NULL DEFAULT 0;
ALTER TABLE clubs ADD COLUMN IF NOT EXISTS power_min_invoice_amount NUMERIC(12,2) NOT NULL DEFAULT 0;
ALTER TABLE clubs ADD COLUMN IF NOT EXISTS power_supplier_match TEXT NOT NULL DEFAULT '';

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'clubs_power_settings_range'
                   AND conrelid = 'clubs'::regclass) THEN
    ALTER TABLE clubs ADD CONSTRAINT clubs_power_settings_range CHECK (
      power_markup_percent >= 0 AND power_markup_percent <= 1000
      AND power_min_invoice_amount >= 0
      AND length(power_supplier_match) <= 100
    );
  END IF;
END $$;

CREATE TABLE IF NOT EXISTS power_billing_rounds (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id            UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    -- The cost period. The round bills every unbilled usage row with a
    -- reading date up to period_end; the start only bounds the cost.
    period_start       DATE NOT NULL,
    period_end         DATE NOT NULL,
    -- Cost entered by hand (on top of the ticked bank rows).
    manual_cost        NUMERIC(12,2) NOT NULL DEFAULT 0,
    manual_cost_note   TEXT NOT NULL DEFAULT '',
    purchased_kwh      NUMERIC(12,3),
    status             TEXT NOT NULL DEFAULT 'draft',
    -- Set when the round is issued, as the fakturas were computed.
    cost_total         NUMERIC(12,2),
    base_rate          NUMERIC(12,5),
    markup_percent     NUMERIC(6,2),
    unit_price         NUMERIC(12,2),
    min_invoice_amount NUMERIC(12,2),
    billed_kwh         INTEGER,
    invoice_count      INTEGER,
    due_date           DATE,
    issued_at          TIMESTAMPTZ,
    issued_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_billing_rounds_status_check'
                   AND conrelid = 'power_billing_rounds'::regclass) THEN
    ALTER TABLE power_billing_rounds ADD CONSTRAINT power_billing_rounds_status_check
      CHECK (status IN ('draft', 'issued'));
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_billing_rounds_values'
                   AND conrelid = 'power_billing_rounds'::regclass) THEN
    ALTER TABLE power_billing_rounds ADD CONSTRAINT power_billing_rounds_values CHECK (
      period_end >= period_start
      AND manual_cost >= 0
      AND (purchased_kwh IS NULL OR purchased_kwh > 0)
    );
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_billing_rounds_issued_complete'
                   AND conrelid = 'power_billing_rounds'::regclass) THEN
    ALTER TABLE power_billing_rounds ADD CONSTRAINT power_billing_rounds_issued_complete CHECK (
      status = 'draft'
      OR (issued_at IS NOT NULL AND unit_price IS NOT NULL AND base_rate IS NOT NULL
          AND cost_total IS NOT NULL AND purchased_kwh IS NOT NULL AND due_date IS NOT NULL)
    );
  END IF;
END $$;

-- One draft round per club at a time.
CREATE UNIQUE INDEX IF NOT EXISTS idx_power_billing_rounds_one_draft
    ON power_billing_rounds (club_id) WHERE status = 'draft';
CREATE INDEX IF NOT EXISTS idx_power_billing_rounds_club
    ON power_billing_rounds (club_id, period_end DESC);

-- The bank rows a round counts as its cost. A bank row counts in one round
-- only. The amount is the row's cost (a positive number) when it was ticked.
-- A counted bank row cannot be deleted (NO ACTION, so a club delete still
-- cascades): a re-import keeps it, so
-- the same payment never comes back under a new id and counts again.
CREATE TABLE IF NOT EXISTS power_billing_round_bank_rows (
    round_id    UUID NOT NULL REFERENCES power_billing_rounds(id) ON DELETE CASCADE,
    bank_row_id UUID NOT NULL REFERENCES bank_import_rows(id) ON DELETE NO ACTION,
    club_id     UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    amount      NUMERIC(12,2) NOT NULL,
    PRIMARY KEY (round_id, bank_row_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_power_billing_round_bank_rows_row
    ON power_billing_round_bank_rows (bank_row_id);

-- The round that billed a usage row, next to the faktura that did.
ALTER TABLE power_usage ADD COLUMN IF NOT EXISTS billing_round_id UUID
    REFERENCES power_billing_rounds(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS idx_power_usage_round
    ON power_usage (billing_round_id) WHERE billing_round_id IS NOT NULL;

-- Deleting a draft faktura sets power_usage.invoice_id to NULL (ON DELETE SET
-- NULL). This trigger clears billing_round_id with it, so the reading is
-- unbilled and belongs to no round; the next round bills it.
CREATE OR REPLACE FUNCTION power_usage_clear_round() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.billing_round_id := NULL;
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS power_usage_clear_round ON power_usage;
CREATE TRIGGER power_usage_clear_round
    BEFORE UPDATE OF invoice_id ON power_usage
    FOR EACH ROW
    WHEN (OLD.invoice_id IS NOT NULL AND NEW.invoice_id IS NULL)
    EXECUTE FUNCTION power_usage_clear_round();
