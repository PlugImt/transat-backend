-- +goose Up
-- +goose StatementBegin
-- Optional details a user may add to their public profile.
ALTER TABLE user_profiles
    ADD COLUMN IF NOT EXISTS pronouns     VARCHAR(30) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS hometown     VARCHAR(60) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS accent_color VARCHAR(7)  NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS socials      JSONB       NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS prompts      JSONB       NOT NULL DEFAULT '[]';
-- +goose StatementEnd
-- +goose StatementBegin
-- Title of a person in a club or association ("Président", "Trésorière"...), set by the club's respos.
CREATE TABLE IF NOT EXISTS club_titles
(
    email      VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    id_clubs   INTEGER      NOT NULL REFERENCES clubs (id_clubs) ON DELETE CASCADE,
    title      VARCHAR(60)  NOT NULL CHECK (length(btrim(title)) BETWEEN 1 AND 60),
    updated_at TIMESTAMPTZ  NOT NULL DEFAULT now(),
    PRIMARY KEY (email, id_clubs)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS club_titles;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE user_profiles
    DROP COLUMN IF EXISTS prompts,
    DROP COLUMN IF EXISTS socials,
    DROP COLUMN IF EXISTS accent_color,
    DROP COLUMN IF EXISTS hometown,
    DROP COLUMN IF EXISTS pronouns;
-- +goose StatementEnd
