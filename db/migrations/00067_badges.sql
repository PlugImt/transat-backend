-- +goose Up
-- +goose StatementBegin
-- Badges reached, with their best level: one keeps a badge even when what earned it is deleted later.
CREATE TABLE IF NOT EXISTS user_badges
(
    email       VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    badge       VARCHAR(30)  NOT NULL,
    level       SMALLINT     NOT NULL CHECK (level BETWEEN 1 AND 3),
    unlocked_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
    -- The level whose unlocking the person has already been shown.
    seen_level  SMALLINT     NOT NULL DEFAULT 0,
    PRIMARY KEY (email, badge)
);
-- Badges put forward on the profile, in order. NULL: never chosen, the best ones show.
ALTER TABLE user_profiles ADD COLUMN IF NOT EXISTS featured_badges TEXT[];
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE user_profiles DROP COLUMN IF EXISTS featured_badges;
DROP TABLE IF EXISTS user_badges;
-- +goose StatementEnd
