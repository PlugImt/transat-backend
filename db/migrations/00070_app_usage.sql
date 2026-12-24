-- +goose Up
-- +goose StatementBegin
-- How long the app was open, per person and per day, worked out from the requests (see handlers/wrapped/usage.go).
-- Only its owner ever sees a line of it; the campus only gets totals.
CREATE TABLE IF NOT EXISTS app_usage
(
    email   VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    day     DATE         NOT NULL,
    seconds INTEGER      NOT NULL,
    -- The hour, in Paris, at which the app was opened each time.
    hours   SMALLINT[]   NOT NULL,
    PRIMARY KEY (email, day)
);
CREATE INDEX IF NOT EXISTS idx_app_usage_day ON app_usage (day);
-- Lines are only ever added, in order: a BRIN index stays tiny and finds a period at once.
CREATE INDEX IF NOT EXISTS idx_request_statistics_received ON request_statistics USING brin (request_received);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_request_statistics_received;
DROP TABLE IF EXISTS app_usage;
-- +goose StatementEnd
