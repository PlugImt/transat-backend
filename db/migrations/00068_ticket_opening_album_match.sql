-- +goose Up
-- +goose StatementBegin
-- Tickets may open later, and may be sold elsewhere: url is then the link of the ticket office, given to nobody but
-- the organizers before opens_at. opening_notified_at: when the people interested were told it is open.
ALTER TABLE event_ticketing
    ADD COLUMN opens_at            TIMESTAMPTZ,
    ADD COLUMN url                 VARCHAR(500) NOT NULL DEFAULT '',
    ADD COLUMN opening_notified_at TIMESTAMPTZ;
-- Those already open are no news.
UPDATE event_ticketing SET opening_notified_at = now();
-- How sure the link made by itself between an event and its album is, in percent.
ALTER TABLE event_albums ADD COLUMN match SMALLINT;
-- The crowd level of the restaurant and the trips of an event are gone.
DROP TABLE IF EXISTS ru_crowd;
DROP TABLE IF EXISTS ru_visits;
ALTER TABLE carpool_trips DROP COLUMN IF EXISTS id_events;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE carpool_trips ADD COLUMN IF NOT EXISTS id_events INTEGER REFERENCES events (id_events) ON DELETE SET NULL;
CREATE TABLE IF NOT EXISTS ru_visits
(
    id         UUID PRIMARY KEY,
    entered_at TIMESTAMPTZ NOT NULL,
    left_at    TIMESTAMPTZ
);
CREATE TABLE IF NOT EXISTS ru_crowd
(
    day     DATE     NOT NULL,
    quarter SMALLINT NOT NULL CHECK (quarter BETWEEN 0 AND 95),
    people  INTEGER  NOT NULL,
    PRIMARY KEY (day, quarter)
);
ALTER TABLE event_albums DROP COLUMN IF EXISTS match;
ALTER TABLE event_ticketing DROP COLUMN IF EXISTS opening_notified_at, DROP COLUMN IF EXISTS url, DROP COLUMN IF EXISTS opens_at;
-- +goose StatementEnd
