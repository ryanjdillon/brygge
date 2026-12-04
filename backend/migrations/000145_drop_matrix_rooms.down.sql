-- Restores matrix_rooms as 000001_init created it. The rows are not
-- restored.
CREATE TABLE IF NOT EXISTS matrix_rooms (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    club_id     UUID NOT NULL REFERENCES clubs(id) ON DELETE CASCADE,
    room_id     TEXT NOT NULL,
    name        TEXT NOT NULL,
    is_private  BOOLEAN NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_matrix_rooms_club_id ON matrix_rooms(club_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_matrix_rooms_room_id ON matrix_rooms(room_id);
