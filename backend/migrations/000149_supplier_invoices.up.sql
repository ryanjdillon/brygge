-- Supplier invoices (BRY-730, P-BRY-97). A record per invoice the club
-- pays: supplier, invoice number, dates, amount, KID, optional kWh and the
-- PDF. A confirmed match to an outgoing bank row books it through the
-- Tildel path (BRY-731) and links the bilag here.

-- The club's suppliers. account_code is the expense account a confirmed
-- invoice books to ('' until the treasurer sets it). parser_key names the
-- PDF parser that recognises the supplier's invoices ('' for none). No
-- supplier is seeded: each club adds its own (PLAT-1).
CREATE TABLE IF NOT EXISTS suppliers (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id      UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    parser_key   TEXT NOT NULL DEFAULT '',
    account_code TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'suppliers_values'
                   AND conrelid = 'suppliers'::regclass) THEN
    ALTER TABLE suppliers ADD CONSTRAINT suppliers_values CHECK (
      length(btrim(name)) BETWEEN 1 AND 100 AND name = btrim(name)
      AND length(parser_key) <= 40 AND length(account_code) <= 10
    );
  END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS idx_suppliers_club_name
    ON suppliers (club_id, lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS idx_suppliers_club_parser
    ON suppliers (club_id, parser_key) WHERE parser_key <> '';

CREATE TABLE IF NOT EXISTS supplier_invoices (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id            UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    -- NULL until the parser or the treasurer names the supplier. A
    -- supplier with invoices cannot be deleted (NO ACTION, so a club delete
    -- still cascades).
    supplier_id        UUID REFERENCES suppliers(id) ON DELETE NO ACTION,
    invoice_number     TEXT NOT NULL DEFAULT '',
    invoice_date       DATE,
    due_date           DATE,
    -- The usage period the invoice bills, when it names one.
    period_from        DATE,
    period_to          DATE,
    amount             NUMERIC(12,2),
    kid                TEXT NOT NULL DEFAULT '',
    kwh                NUMERIC(12,3),
    -- The PDF in the object store, under clubs/<club>/supplier-invoices/.
    pdf_key            TEXT NOT NULL,
    pdf_filename       TEXT NOT NULL,
    pdf_size           BIGINT NOT NULL,
    pdf_sha256         TEXT NOT NULL,
    -- parsed: the fields came from a parser; manual: a person typed them.
    parse_source       TEXT NOT NULL DEFAULT 'manual',
    parser_key         TEXT NOT NULL DEFAULT '',
    -- Set by a confirmed match (BRY-731): the bilag that books the invoice
    -- and the bank row that paid it.
    journal_entry_id   UUID REFERENCES journal_entries(id) ON DELETE SET NULL,
    bank_import_row_id UUID REFERENCES bank_import_rows(id) ON DELETE SET NULL,
    booked_at          TIMESTAMPTZ,
    booked_by          UUID REFERENCES users(id) ON DELETE SET NULL,
    created_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supplier_invoices_parse_source_check'
                   AND conrelid = 'supplier_invoices'::regclass) THEN
    ALTER TABLE supplier_invoices ADD CONSTRAINT supplier_invoices_parse_source_check
      CHECK (parse_source IN ('parsed', 'manual'));
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'supplier_invoices_values'
                   AND conrelid = 'supplier_invoices'::regclass) THEN
    ALTER TABLE supplier_invoices ADD CONSTRAINT supplier_invoices_values CHECK (
      (amount IS NULL OR amount > 0)
      AND (kwh IS NULL OR kwh > 0)
      AND (period_from IS NULL OR period_to IS NULL OR period_to >= period_from)
      AND length(invoice_number) <= 40 AND length(kid) <= 25
      AND pdf_size > 0
    );
  END IF;
END $$;

-- An invoice number is unique per supplier; the same PDF is stored once.
CREATE UNIQUE INDEX IF NOT EXISTS idx_supplier_invoices_number
    ON supplier_invoices (club_id, supplier_id, lower(invoice_number))
    WHERE supplier_id IS NOT NULL AND invoice_number <> '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_supplier_invoices_pdf
    ON supplier_invoices (club_id, pdf_sha256);
-- A bank row pays one supplier invoice.
CREATE UNIQUE INDEX IF NOT EXISTS idx_supplier_invoices_bank_row
    ON supplier_invoices (bank_import_row_id) WHERE bank_import_row_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_supplier_invoices_club_date
    ON supplier_invoices (club_id, invoice_date DESC);
CREATE INDEX IF NOT EXISTS idx_supplier_invoices_journal
    ON supplier_invoices (journal_entry_id) WHERE journal_entry_id IS NOT NULL;
