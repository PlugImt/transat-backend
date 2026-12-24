-- +goose Up
-- +goose StatementBegin
-- Trips people are looking for: they are told when somebody offers one that fits, or passes close enough to ask.
CREATE TABLE IF NOT EXISTS carpool_wishes
(
    id         UUID PRIMARY KEY          DEFAULT gen_random_uuid(),
    email      VARCHAR(100)     NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    from_label VARCHAR(200)     NOT NULL,
    from_city  VARCHAR(100)     NOT NULL,
    from_lat   DOUBLE PRECISION NOT NULL,
    from_lon   DOUBLE PRECISION NOT NULL,
    to_label   VARCHAR(200)     NOT NULL,
    to_city    VARCHAR(100)     NOT NULL,
    to_lat     DOUBLE PRECISION NOT NULL,
    to_lon     DOUBLE PRECISION NOT NULL,
    first_day  DATE             NOT NULL,
    last_day   DATE             NOT NULL,
    seats      SMALLINT         NOT NULL DEFAULT 1 CHECK (seats BETWEEN 1 AND 8),
    created_at TIMESTAMPTZ      NOT NULL DEFAULT now(),
    CHECK (last_day >= first_day)
);
CREATE INDEX IF NOT EXISTS idx_carpool_wishes_who ON carpool_wishes (email);
CREATE INDEX IF NOT EXISTS idx_carpool_wishes_days ON carpool_wishes (last_day);
-- A referent is one for the year, set in the team: an evening does not change it.
ALTER TABLE olimtpe_shift_people DROP COLUMN IF EXISTS is_referent;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE olimtpe_shift_people ADD COLUMN IF NOT EXISTS is_referent BOOLEAN NOT NULL DEFAULT false;
DROP TABLE IF EXISTS carpool_wishes;
-- +goose StatementEnd
