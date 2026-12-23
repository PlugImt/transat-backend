-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS polls
(
    id           SERIAL PRIMARY KEY,
    id_clubs     INTEGER      NOT NULL REFERENCES clubs (id_clubs) ON DELETE CASCADE,
    question     VARCHAR(200) NOT NULL,
    multiple     BOOLEAN      NOT NULL DEFAULT FALSE,
    -- Anonymous: nobody ever sees who voted what. The vote keeps its author so that it counts once and can change.
    anonymous    BOOLEAN      NOT NULL DEFAULT TRUE,
    members_only BOOLEAN      NOT NULL DEFAULT FALSE,
    closes_at    TIMESTAMPTZ  NOT NULL,
    created_by   VARCHAR(100) REFERENCES newf (email) ON DELETE SET NULL ON UPDATE CASCADE,
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_polls_club ON polls (id_clubs, closes_at);
CREATE TABLE IF NOT EXISTS poll_options
(
    id       SERIAL PRIMARY KEY,
    id_poll  INTEGER      NOT NULL REFERENCES polls (id) ON DELETE CASCADE,
    label    VARCHAR(100) NOT NULL,
    position INTEGER      NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_poll_options ON poll_options (id_poll, position);
CREATE TABLE IF NOT EXISTS poll_votes
(
    id_option INTEGER      NOT NULL REFERENCES poll_options (id) ON DELETE CASCADE,
    email     VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    voted_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
    PRIMARY KEY (id_option, email)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS predictions
(
    id          SERIAL PRIMARY KEY,
    -- NULL: asked by the administrators, for the whole school.
    id_clubs    INTEGER REFERENCES clubs (id_clubs) ON DELETE CASCADE,
    question    VARCHAR(200) NOT NULL,
    closes_at   TIMESTAMPTZ  NOT NULL,
    created_by  VARCHAR(100) REFERENCES newf (email) ON DELETE SET NULL ON UPDATE CASCADE,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT now(),
    -- The right answer, and what it was worth: the fewer people found it, the more points.
    result      INTEGER,
    points      INTEGER      NOT NULL DEFAULT 0,
    resolved_at TIMESTAMPTZ
);
CREATE TABLE IF NOT EXISTS prediction_options
(
    id            SERIAL PRIMARY KEY,
    id_prediction INTEGER      NOT NULL REFERENCES predictions (id) ON DELETE CASCADE,
    label         VARCHAR(100) NOT NULL,
    position      INTEGER      NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_prediction_options ON prediction_options (id_prediction, position);
ALTER TABLE predictions ADD CONSTRAINT predictions_result_fk FOREIGN KEY (result) REFERENCES prediction_options (id) ON DELETE SET NULL;
CREATE TABLE IF NOT EXISTS prediction_bets
(
    id_prediction INTEGER      NOT NULL REFERENCES predictions (id) ON DELETE CASCADE,
    email         VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    id_option     INTEGER      NOT NULL REFERENCES prediction_options (id) ON DELETE CASCADE,
    placed_at     TIMESTAMPTZ  NOT NULL DEFAULT now(),
    PRIMARY KEY (id_prediction, email)
);
INSERT INTO services (name) VALUES ('POLLS'), ('PREDICTIONS') ON CONFLICT (name) DO NOTHING;
INSERT INTO notifications (email, id_services)
SELECT n.email, s.id_services FROM newf n CROSS JOIN services s WHERE s.name IN ('POLLS', 'PREDICTIONS')
ON CONFLICT (email, id_services) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM services WHERE name IN ('POLLS', 'PREDICTIONS');
DROP TABLE IF EXISTS prediction_bets;
ALTER TABLE predictions DROP CONSTRAINT IF EXISTS predictions_result_fk;
DROP TABLE IF EXISTS prediction_options;
DROP TABLE IF EXISTS predictions;
DROP TABLE IF EXISTS poll_votes;
DROP TABLE IF EXISTS poll_options;
DROP TABLE IF EXISTS polls;
-- +goose StatementEnd
