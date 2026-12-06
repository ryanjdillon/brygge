-- Supplier invoices as a power billing round's cost and purchased kWh
-- (BRY-737, ACC-16). The treasurer ticks the supplier invoices (BRY-730)
-- whose usage period overlaps the round's cost period; the round counts
-- their amounts as cost and, unless a purchased kWh is typed, their kWh as
-- the purchased kWh.

-- The invoices a round counts. An invoice counts in one round only. The
-- amount and kWh are the invoice's when it was ticked. A counted invoice
-- cannot be deleted (NO ACTION, so a club delete still cascades).
CREATE TABLE IF NOT EXISTS power_billing_round_supplier_invoices (
    round_id   UUID NOT NULL REFERENCES power_billing_rounds(id) ON DELETE CASCADE,
    invoice_id UUID NOT NULL REFERENCES supplier_invoices(id) ON DELETE NO ACTION,
    club_id    UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    amount     NUMERIC(12,2) NOT NULL,
    kwh        NUMERIC(12,3),
    PRIMARY KEY (round_id, invoice_id)
);

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_billing_round_supplier_invoices_values'
                   AND conrelid = 'power_billing_round_supplier_invoices'::regclass) THEN
    ALTER TABLE power_billing_round_supplier_invoices ADD CONSTRAINT power_billing_round_supplier_invoices_values
      CHECK (amount > 0 AND (kwh IS NULL OR kwh > 0));
  END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS idx_power_billing_round_supplier_invoices_invoice
    ON power_billing_round_supplier_invoices (invoice_id);
