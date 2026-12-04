-- The Matrix forum and the Dendrite homeserver are removed (BRY-704,
-- PLAT-5). matrix_rooms was the forum's only table; no code reads it and
-- nothing references it. It is not granted to brygge_dev_ro and has no
-- dev_masked view. DROP TABLE also drops its two indexes.
DROP TABLE IF EXISTS matrix_rooms;
