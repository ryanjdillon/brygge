-- dev_masked.clubs selects faktura_accent_color; the repeatable file rebuilds
-- the view after migrate, so drop it first here.
DROP VIEW IF EXISTS dev_masked.clubs;
ALTER TABLE clubs DROP CONSTRAINT IF EXISTS clubs_faktura_accent_color_hex;
ALTER TABLE clubs DROP COLUMN IF EXISTS faktura_accent_color;
