-- +goose Up
-- +goose StatementBegin
-- Collages designed by users on photobooth.transat.dev. A booth fetches one with its 6-character code, typed in
-- its admin panel; nothing is reviewed in between. Every design is deleted a year after it was created.
CREATE TABLE IF NOT EXISTS photobooth_designs (
    id              BIGSERIAL PRIMARY KEY,
    code            TEXT        NOT NULL UNIQUE,
    owner_email     TEXT        NOT NULL,
    name            TEXT        NOT NULL,
    preset          TEXT        NOT NULL DEFAULT '',
    document        JSONB       NOT NULL,
    revision        INT         NOT NULL DEFAULT 1,
    preview_jpeg    BYTEA,
    applied_count   INT         NOT NULL DEFAULT 0,
    last_applied_at TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at      TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_photobooth_designs_owner ON photobooth_designs (owner_email, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_photobooth_designs_expiry ON photobooth_designs (expires_at);

-- The pictures of a design: backgrounds, overlays, stickers and its texts drawn as images.
CREATE TABLE IF NOT EXISTS photobooth_design_assets (
    id         BIGSERIAL PRIMARY KEY,
    design_id  BIGINT      NOT NULL REFERENCES photobooth_designs (id) ON DELETE CASCADE,
    mime       TEXT        NOT NULL,
    sha256     TEXT        NOT NULL,
    width      INT         NOT NULL,
    height     INT         NOT NULL,
    data       BYTEA       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_photobooth_design_assets_design ON photobooth_design_assets (design_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS photobooth_design_assets;
DROP TABLE IF EXISTS photobooth_designs;
-- +goose StatementEnd
