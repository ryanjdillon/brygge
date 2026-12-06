-- Power outlets, their member assignments and the kWh each outlet used
-- (BRY-721, ACC-16). The harbor master enters usage from the havnesjef's
-- list; a billing round (BRY-722, migration 000148) bills it later.

CREATE TABLE IF NOT EXISTS power_outlets (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id        UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    -- The outlet's ID on the dock. A placeholder outlet has a generated
    -- label (U-001, U-002, ...) until the owner sets the real ID.
    label          TEXT NOT NULL,
    is_placeholder BOOLEAN NOT NULL DEFAULT false,
    note           TEXT NOT NULL DEFAULT '',
    active         BOOLEAN NOT NULL DEFAULT true,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_outlets_label_length'
                   AND conrelid = 'power_outlets'::regclass) THEN
    ALTER TABLE power_outlets ADD CONSTRAINT power_outlets_label_length
      CHECK (length(btrim(label)) BETWEEN 1 AND 40 AND label = btrim(label));
  END IF;
END $$;

-- A label is unique in the club, whatever its case.
CREATE UNIQUE INDEX IF NOT EXISTS idx_power_outlets_club_label
    ON power_outlets (club_id, lower(label));

CREATE TABLE IF NOT EXISTS power_outlet_assignments (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id     UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    outlet_id   UUID NOT NULL REFERENCES power_outlets(id) ON DELETE CASCADE,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    assigned_on DATE NOT NULL DEFAULT CURRENT_DATE,
    released_on DATE,
    created_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_outlet_assignments_dates'
                   AND conrelid = 'power_outlet_assignments'::regclass) THEN
    ALTER TABLE power_outlet_assignments ADD CONSTRAINT power_outlet_assignments_dates
      CHECK (released_on IS NULL OR released_on >= assigned_on);
  END IF;
END $$;

-- One active assignment per outlet.
CREATE UNIQUE INDEX IF NOT EXISTS idx_power_outlet_assignments_active
    ON power_outlet_assignments (outlet_id) WHERE released_on IS NULL;
CREATE INDEX IF NOT EXISTS idx_power_outlet_assignments_user
    ON power_outlet_assignments (club_id, user_id) WHERE released_on IS NULL;

CREATE TABLE IF NOT EXISTS power_usage (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id      UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    outlet_id    UUID NOT NULL REFERENCES power_outlets(id) ON DELETE RESTRICT,
    -- The member the outlet was assigned to when the row was entered; the
    -- row bills this member even after the outlet moves to someone else.
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    reading_date DATE NOT NULL,
    -- kWh used since the outlet's previous reading, as read. A faktura
    -- line bills it rounded to whole kWh.
    kwh          NUMERIC(12,3) NOT NULL,
    source       TEXT NOT NULL DEFAULT 'manual',
    note         TEXT NOT NULL DEFAULT '',
    entered_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    -- The faktura that billed the row; NULL while unbilled. Deleting a
    -- draft faktura frees its rows for the next round.
    invoice_id   UUID REFERENCES invoices(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_usage_kwh_positive'
                   AND conrelid = 'power_usage'::regclass) THEN
    ALTER TABLE power_usage ADD CONSTRAINT power_usage_kwh_positive CHECK (kwh > 0);
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'power_usage_source_check'
                   AND conrelid = 'power_usage'::regclass) THEN
    ALTER TABLE power_usage ADD CONSTRAINT power_usage_source_check
      CHECK (source IN ('manual', 'import', 'meter'));
  END IF;
END $$;

-- One reading per outlet and date: a second entry is a double entry.
CREATE UNIQUE INDEX IF NOT EXISTS idx_power_usage_outlet_date
    ON power_usage (outlet_id, reading_date);
CREATE INDEX IF NOT EXISTS idx_power_usage_unbilled
    ON power_usage (club_id, reading_date) WHERE invoice_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_power_usage_invoice
    ON power_usage (invoice_id) WHERE invoice_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_power_usage_user
    ON power_usage (club_id, user_id);
