-- +goose Up
-- +goose StatementBegin
-- The timetable of each user: the address of their ICS feed (school timetable export), kept on the account so it
-- follows them to a new phone or after signing in again. The apps fetch and read the feed themselves.
CREATE TABLE IF NOT EXISTS user_calendars (
    email      VARCHAR(100) PRIMARY KEY REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    url        TEXT        NOT NULL CHECK (char_length(url) BETWEEN 1 AND 2048),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS user_calendars;
-- +goose StatementEnd
