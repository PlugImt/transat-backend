-- +goose Up
-- +goose StatementBegin
-- Tickets of an event, switched on by its organizers. private_key (ECDSA P-256, PKCS#8) signs the QR codes: the
-- people at the door check them with the public key alone, without network.
CREATE TABLE IF NOT EXISTS event_ticketing
(
    id_events   INTEGER PRIMARY KEY REFERENCES events (id_events) ON DELETE CASCADE,
    capacity    INTEGER CHECK (capacity IS NULL OR capacity > 0),
    closes_at   TIMESTAMPTZ,
    waitlist    BOOLEAN     NOT NULL DEFAULT TRUE,
    enabled     BOOLEAN     NOT NULL DEFAULT TRUE,
    private_key BYTEA       NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS event_tickets
(
    id         UUID PRIMARY KEY      DEFAULT gen_random_uuid(),
    id_events  INTEGER      NOT NULL REFERENCES events (id_events) ON DELETE CASCADE,
    email      VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    status     TEXT         NOT NULL CHECK (status IN ('valid', 'waiting')),
    created_at TIMESTAMPTZ  NOT NULL DEFAULT clock_timestamp(),
    scanned_at TIMESTAMPTZ,
    scanned_by VARCHAR(100) REFERENCES newf (email) ON DELETE SET NULL ON UPDATE CASCADE,
    UNIQUE (id_events, email)
);
CREATE INDEX IF NOT EXISTS idx_event_tickets_queue ON event_tickets (id_events, status, created_at);
CREATE TABLE IF NOT EXISTS event_scanners
(
    id_events INTEGER      NOT NULL REFERENCES events (id_events) ON DELETE CASCADE,
    email     VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    PRIMARY KEY (id_events, email)
);
-- +goose StatementEnd
-- +goose StatementBegin
-- Photo album of an event. No row: the album is guessed from the date and the name. album_id NULL: the organizers
-- said that none of the guesses is right. notified_at: when the people interested were told, once.
CREATE TABLE IF NOT EXISTS event_albums
(
    id_events   INTEGER PRIMARY KEY REFERENCES events (id_events) ON DELETE CASCADE,
    album_id    INTEGER REFERENCES photo_albums (id_photo_albums) ON DELETE CASCADE,
    source      TEXT        NOT NULL CHECK (source IN ('auto', 'manual')),
    notified_at TIMESTAMPTZ,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO services (name) VALUES ('EVENT_PHOTOS') ON CONFLICT (name) DO NOTHING;
-- On for everybody: it only concerns events they said they were interested in.
INSERT INTO notifications (email, id_services)
SELECT n.email, s.id_services FROM newf n CROSS JOIN services s WHERE s.name = 'EVENT_PHOTOS'
ON CONFLICT (email, id_services) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM services WHERE name = 'EVENT_PHOTOS';
DROP TABLE IF EXISTS event_albums;
DROP TABLE IF EXISTS event_scanners;
DROP TABLE IF EXISTS event_tickets;
DROP TABLE IF EXISTS event_ticketing;
-- +goose StatementEnd
