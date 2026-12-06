-- Why a supplier invoice's PDF could not be read (BRY-731 review). The
-- text is read in a child process with a timeout and a memory limit; when
-- it fails the invoice waits for manual entry and the list says why.
-- '' = read (or no reading needed), no_text = a scan or a file the reader
-- cannot open, timeout = the child was killed after the timeout, failed =
-- the child died (its memory limit).
ALTER TABLE supplier_invoices ADD COLUMN IF NOT EXISTS parse_error TEXT NOT NULL DEFAULT '';

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supplier_invoices_parse_error_check'
                   AND conrelid = 'supplier_invoices'::regclass) THEN
    ALTER TABLE supplier_invoices ADD CONSTRAINT supplier_invoices_parse_error_check
      CHECK (parse_error IN ('', 'no_text', 'timeout', 'failed'));
  END IF;
END $$;
