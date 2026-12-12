-- dev_masked.invoices and dev_masked.invoice_lines select the new columns,
-- so the columns can't be dropped while the views exist. The repeatable
-- dev_masked.sql rebuilds the views on the next migrate run.
DROP VIEW IF EXISTS dev_masked.invoices;
DROP VIEW IF EXISTS dev_masked.invoice_lines;

DROP TRIGGER IF EXISTS invoice_credit_applications_within ON invoice_credit_applications;
DROP FUNCTION IF EXISTS invoice_credit_applications_within();
DROP TABLE IF EXISTS invoice_credit_applications;

DROP TRIGGER IF EXISTS invoices_credit_within_total ON invoices;
DROP FUNCTION IF EXISTS invoices_credit_within_total();
DROP INDEX IF EXISTS idx_invoices_credits_invoice;
-- Fails when a faktura has more than one live credit note; such data has
-- no place in the old model.
CREATE UNIQUE INDEX IF NOT EXISTS idx_invoices_credits_once
    ON invoices (credits_invoice_id)
    WHERE credits_invoice_id IS NOT NULL AND status <> 'voided';

DROP INDEX IF EXISTS idx_invoice_lines_credits_line;
ALTER TABLE invoice_lines DROP COLUMN IF EXISTS credits_line_id;
ALTER TABLE invoices DROP CONSTRAINT IF EXISTS invoices_credit_paid_back;
ALTER TABLE invoices DROP COLUMN IF EXISTS credit_paid_back_ore;
ALTER TABLE invoices DROP COLUMN IF EXISTS credit_paid_back_by;
ALTER TABLE invoices DROP COLUMN IF EXISTS credit_paid_back_at;
ALTER TABLE invoices DROP CONSTRAINT IF EXISTS invoices_credit_reason_is_linked;
ALTER TABLE invoices DROP COLUMN IF EXISTS credit_reason;
