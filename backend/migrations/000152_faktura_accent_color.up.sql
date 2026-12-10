-- The faktura PDF's accent colour (BRY-741): the bar beside the payment
-- summary. NULL means Brygge harbour teal (finance.DefaultAccentColor), so no
-- club inherits another club's colour (PLAT-1). Stored as lower-case
-- "#rrggbb"; the settings handler normalises before it writes.
ALTER TABLE clubs ADD COLUMN IF NOT EXISTS faktura_accent_color TEXT;

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'clubs_faktura_accent_color_hex'
                   AND conrelid = 'clubs'::regclass) THEN
    ALTER TABLE clubs ADD CONSTRAINT clubs_faktura_accent_color_hex CHECK (
      faktura_accent_color IS NULL OR faktura_accent_color ~ '^#[0-9a-f]{6}$'
    );
  END IF;
END $$;
