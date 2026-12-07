-- +goose Up
-- +goose StatementBegin
-- Events can also be prepared on photobooth.transat.dev: a folder of collages with the event's settings. A booth
-- brings one in with its code (typed on the booth's home screen) and keeps it in step afterwards; the booths never
-- list them on their own, unlike the events prepared in the admin panel.
ALTER TABLE photobooth_events
    ADD COLUMN IF NOT EXISTS source            TEXT    NOT NULL DEFAULT 'panel' CHECK (source IN ('panel', 'studio')),
    ADD COLUMN IF NOT EXISTS code              TEXT    UNIQUE,
    -- Off: the booth's pictures go straight to the event's "Photobooth" folder, published in the gallery, instead
    -- of waiting for an approval in "photobooth_temp".
    ADD COLUMN IF NOT EXISTS approval_required BOOLEAN NOT NULL DEFAULT TRUE;
CREATE INDEX IF NOT EXISTS idx_photobooth_events_studio ON photobooth_events (created_by) WHERE source = 'studio';

-- A collage belongs to at most one event; deleting the event leaves its collages to their author.
ALTER TABLE photobooth_designs
    ADD COLUMN IF NOT EXISTS event_id BIGINT REFERENCES photobooth_events (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_photobooth_designs_event ON photobooth_designs (event_id) WHERE event_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_photobooth_designs_event;
ALTER TABLE photobooth_designs DROP COLUMN IF EXISTS event_id;
DROP INDEX IF EXISTS idx_photobooth_events_studio;
ALTER TABLE photobooth_events DROP COLUMN IF EXISTS approval_required, DROP COLUMN IF EXISTS code, DROP COLUMN IF EXISTS source;
-- +goose StatementEnd
