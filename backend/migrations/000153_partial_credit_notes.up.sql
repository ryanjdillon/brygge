-- Partial credit notes against a sent faktura, and credit carried to the
-- member's next faktura (BRY-749, ACC-21).
--
-- A credit note made from a faktura names it in credits_invoice_id, as a
-- full credit link does (BRY-342). Several credit notes can now credit one
-- faktura, each for part of it, so the "one live credit note per faktura"
-- index goes. In its place a trigger keeps what all credit notes credit
-- (linked ones and card-refund ones) at or below the faktura's total.

-- The reason the treasurer gave for a credit note made from a faktura. Set
-- only by that path: such a credit note is issued against its faktura and
-- is never unlinked or voided (ACC-9). Free text, so dev_masked hides it.
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS credit_reason TEXT;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'invoices_credit_reason_is_linked'
                     AND conrelid = 'invoices'::regclass) THEN
        ALTER TABLE invoices ADD CONSTRAINT invoices_credit_reason_is_linked
            CHECK (credit_reason IS NULL OR (credits_invoice_id IS NOT NULL AND total_amount < 0));
    END IF;
END $$;

-- Credit owed to the member that the club paid back from the bank
-- (BRY-749): when, by whom, and how much was left. Only a credit note made
-- from a faktura (credit_reason set) is credit owed to a member, and paying
-- it back closes the rest of its credit, so it is never deducted again.
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS credit_paid_back_at TIMESTAMPTZ;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS credit_paid_back_by UUID REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE invoices ADD COLUMN IF NOT EXISTS credit_paid_back_ore BIGINT;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'invoices_credit_paid_back'
                     AND conrelid = 'invoices'::regclass) THEN
        ALTER TABLE invoices ADD CONSTRAINT invoices_credit_paid_back
            CHECK (credit_paid_back_at IS NULL
                   OR (credit_reason IS NOT NULL AND credit_paid_back_ore IS NOT NULL AND credit_paid_back_ore > 0));
    END IF;
END $$;

-- The faktura line a credit note line credits. It limits each line of the
-- faktura to what is left of it.
ALTER TABLE invoice_lines ADD COLUMN IF NOT EXISTS credits_line_id UUID REFERENCES invoice_lines(id);
CREATE INDEX IF NOT EXISTS idx_invoice_lines_credits_line
    ON invoice_lines (credits_line_id) WHERE credits_line_id IS NOT NULL;

DROP INDEX IF EXISTS idx_invoices_credits_once;
CREATE INDEX IF NOT EXISTS idx_invoices_credits_invoice
    ON invoices (credits_invoice_id) WHERE credits_invoice_id IS NOT NULL;

-- What all live credit notes credit on a faktura can never be more than its
-- total. The trigger locks the faktura first, so two credit notes for the
-- same faktura are checked one after the other.
CREATE OR REPLACE FUNCTION invoices_credit_within_total() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    target_ore   BIGINT;
    credited_ore BIGINT;
BEGIN
    SELECT round(total_amount * 100)::bigint INTO target_ore
      FROM invoices WHERE id = NEW.credits_invoice_id FOR NO KEY UPDATE;
    SELECT COALESCE(SUM(round(-cn.total_amount * 100)), 0)::bigint INTO credited_ore
      FROM invoices cn
     WHERE cn.credits_invoice_id = NEW.credits_invoice_id AND cn.status <> 'voided';
    credited_ore := credited_ore + COALESCE((
        SELECT SUM(rd.amount_ore)
          FROM refund_documents rd
          JOIN invoices rcn ON rcn.id = rd.credit_invoice_id AND rcn.status <> 'voided'
         WHERE rd.invoice_id = NEW.credits_invoice_id AND rd.kind = 'credit'), 0);
    IF credited_ore > target_ore THEN
        RAISE EXCEPTION 'credit notes for faktura % credit % øre, more than its total % øre',
            NEW.credits_invoice_id, credited_ore, target_ore
            USING ERRCODE = '23514', CONSTRAINT = 'invoices_credit_within_total';
    END IF;
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS invoices_credit_within_total ON invoices;
CREATE TRIGGER invoices_credit_within_total
    AFTER INSERT OR UPDATE OF credits_invoice_id, status, total_amount ON invoices
    FOR EACH ROW
    WHEN (NEW.credits_invoice_id IS NOT NULL AND NEW.status <> 'voided')
    EXECUTE FUNCTION invoices_credit_within_total();

-- Credit from a credit note used to settle part of a faktura: the member's
-- next faktura, or the credited faktura itself when it was still unpaid.
-- It is no journal entry: the credit note's own entry (DR revenue / CR
-- 1500) already reduced the receivable, and the faktura's entry carries its
-- full revenue. An application to a voided faktura no longer counts, so the
-- credit is free again.
CREATE TABLE IF NOT EXISTS invoice_credit_applications (
    id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id        UUID        NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    credit_note_id UUID        NOT NULL REFERENCES invoices(id),
    invoice_id     UUID        NOT NULL REFERENCES invoices(id) ON DELETE CASCADE,
    amount_ore     BIGINT      NOT NULL,
    created_by     UUID        REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'invoice_credit_applications_amount'
                     AND conrelid = 'invoice_credit_applications'::regclass) THEN
        ALTER TABLE invoice_credit_applications ADD CONSTRAINT invoice_credit_applications_amount
            CHECK (amount_ore > 0);
    END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS idx_invoice_credit_applications_pair
    ON invoice_credit_applications (credit_note_id, invoice_id);
CREATE INDEX IF NOT EXISTS idx_invoice_credit_applications_invoice
    ON invoice_credit_applications (invoice_id);

-- An application uses at most what is left of its credit note, and settles
-- at most the faktura's total. Both rows are locked, credit note first.
CREATE OR REPLACE FUNCTION invoice_credit_applications_within() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    cn_total   NUMERIC;
    cn_status  TEXT;
    cn_club    UUID;
    cn_closed  BOOLEAN;
    inv_total  NUMERIC;
    inv_status TEXT;
    inv_club   UUID;
    used_ore   BIGINT;
    taken_ore  BIGINT;
BEGIN
    SELECT total_amount, status::text, club_id, credit_paid_back_at IS NOT NULL
      INTO cn_total, cn_status, cn_club, cn_closed
      FROM invoices WHERE id = NEW.credit_note_id FOR NO KEY UPDATE;
    SELECT total_amount, status::text, club_id INTO inv_total, inv_status, inv_club
      FROM invoices WHERE id = NEW.invoice_id FOR NO KEY UPDATE;
    IF cn_total >= 0 OR cn_status = 'voided' OR cn_closed OR inv_total <= 0 OR inv_status = 'voided'
       OR cn_club <> NEW.club_id OR inv_club <> NEW.club_id THEN
        RAISE EXCEPTION 'credit note % cannot settle faktura %', NEW.credit_note_id, NEW.invoice_id
            USING ERRCODE = '23514', CONSTRAINT = 'invoice_credit_applications_within';
    END IF;
    SELECT COALESCE(SUM(a.amount_ore), 0)::bigint INTO used_ore
      FROM invoice_credit_applications a
      JOIN invoices t ON t.id = a.invoice_id AND t.status <> 'voided'
     WHERE a.credit_note_id = NEW.credit_note_id;
    SELECT COALESCE(SUM(a.amount_ore), 0)::bigint INTO taken_ore
      FROM invoice_credit_applications a
      JOIN invoices c ON c.id = a.credit_note_id AND c.status <> 'voided'
     WHERE a.invoice_id = NEW.invoice_id;
    IF used_ore > round(-cn_total * 100) OR taken_ore > round(inv_total * 100) THEN
        RAISE EXCEPTION 'credit application of % øre is more than is left', NEW.amount_ore
            USING ERRCODE = '23514', CONSTRAINT = 'invoice_credit_applications_within';
    END IF;
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS invoice_credit_applications_within ON invoice_credit_applications;
CREATE TRIGGER invoice_credit_applications_within
    AFTER INSERT OR UPDATE ON invoice_credit_applications
    FOR EACH ROW
    EXECUTE FUNCTION invoice_credit_applications_within();

-- Ids, amounts and timestamps only, so the read-only dev role reads it raw.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'brygge_dev_ro') THEN
        EXECUTE 'GRANT SELECT ON invoice_credit_applications TO brygge_dev_ro';
    END IF;
END
$$;
