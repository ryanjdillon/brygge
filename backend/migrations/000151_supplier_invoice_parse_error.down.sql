ALTER TABLE supplier_invoices DROP CONSTRAINT IF EXISTS supplier_invoices_parse_error_check;
ALTER TABLE supplier_invoices DROP COLUMN IF EXISTS parse_error;
