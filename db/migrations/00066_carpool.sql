-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS carpool_trips
(
    id           UUID PRIMARY KEY      DEFAULT gen_random_uuid(),
    driver       VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    departs_at   TIMESTAMPTZ  NOT NULL,
    seats        SMALLINT     NOT NULL CHECK (seats BETWEEN 1 AND 8),
    -- Share of the costs asked per passenger, in cents: indicative, never paid through Transat.
    price        INTEGER      NOT NULL DEFAULT 0 CHECK (price >= 0),
    luggage      TEXT         NOT NULL DEFAULT 'small' CHECK (luggage IN ('none', 'small', 'large')),
    note         VARCHAR(300) NOT NULL DEFAULT '',
    id_events    INTEGER REFERENCES events (id_events) ON DELETE SET NULL,
    -- Trips made at once from a weekly plan.
    series       UUID,
    distance     INTEGER      NOT NULL DEFAULT 0,
    duration     INTEGER      NOT NULL DEFAULT 0,
    -- Encoded polyline, precision 5. Emptied with the addresses a month after the trip.
    route        TEXT         NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT now(),
    cancelled_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_carpool_trips_when ON carpool_trips (departs_at);
CREATE INDEX IF NOT EXISTS idx_carpool_trips_driver ON carpool_trips (driver, departs_at);
-- Start, stops on the way and arrival, in order.
CREATE TABLE IF NOT EXISTS carpool_places
(
    id_trip  UUID             NOT NULL REFERENCES carpool_trips (id) ON DELETE CASCADE,
    position SMALLINT         NOT NULL,
    label    VARCHAR(200)     NOT NULL,
    city     VARCHAR(100)     NOT NULL,
    lat      DOUBLE PRECISION NOT NULL,
    lon      DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (id_trip, position)
);
CREATE TABLE IF NOT EXISTS carpool_requests
(
    id         UUID PRIMARY KEY      DEFAULT gen_random_uuid(),
    id_trip    UUID         NOT NULL REFERENCES carpool_trips (id) ON DELETE CASCADE,
    email      VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    seats      SMALLINT     NOT NULL DEFAULT 1 CHECK (seats BETWEEN 1 AND 8),
    message    VARCHAR(300) NOT NULL DEFAULT '',
    status     TEXT         NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'refused')),
    created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
    UNIQUE (id_trip, email)
);
CREATE INDEX IF NOT EXISTS idx_carpool_requests_who ON carpool_requests (email);
CREATE TABLE IF NOT EXISTS carpool_reports
(
    id         SERIAL PRIMARY KEY,
    reporter   VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    reported   VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    id_trip    UUID REFERENCES carpool_trips (id) ON DELETE SET NULL,
    reason     VARCHAR(1000) NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
    handled_at TIMESTAMPTZ
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS carpool_reports;
DROP TABLE IF EXISTS carpool_requests;
DROP TABLE IF EXISTS carpool_places;
DROP TABLE IF EXISTS carpool_trips;
-- +goose StatementEnd
