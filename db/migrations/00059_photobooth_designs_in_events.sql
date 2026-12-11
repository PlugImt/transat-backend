-- +goose Up
-- +goose StatementBegin
-- Every collage now belongs to an event of the collage studio, and the event's code is the only code its author
-- sees and types on a booth (the collages keep their own code, internal: the booths download each collage of an
-- event with it).
--
-- Collages filed without an event before this migration are gathered, per author, into new studio events named
-- "Mes collages" (then "Mes collages (2)", ...), at most 6 collages each (a booth's slots, MaxEventDesigns), oldest
-- first. Each new event is dated with the day its newest collage was last edited and takes, as its code, the code
-- of its oldest collage when no event uses it yet: an author who noted that code still finds their collages with
-- it. Expired collages without an event (nobody sees them any more, the daily purge deletes them) are deleted.
DELETE FROM photobooth_designs WHERE event_id IS NULL AND expires_at <= now();

DO $$
DECLARE
    alphabet CONSTANT TEXT := 'ABCDEFGHJKMNPQRSTUVWXYZ23456789';
    grp      RECORD;
    new_code TEXT;
    new_id   BIGINT;
    n        INT;
BEGIN
    FOR grp IN
        SELECT owner_email, chunk, array_agg(id ORDER BY created_at, id) AS ids,
               (array_agg(code ORDER BY created_at, id))[1] AS first_code,
               max(updated_at) AS last_edit
        FROM (SELECT id, code, owner_email, created_at, updated_at,
                     (row_number() OVER (PARTITION BY owner_email ORDER BY created_at, id) - 1) / 6 AS chunk
              FROM photobooth_designs WHERE event_id IS NULL) orphans
        GROUP BY owner_email, chunk
        ORDER BY owner_email, chunk
    LOOP
        new_code := grp.first_code;
        n := 0;
        WHILE EXISTS (SELECT 1 FROM photobooth_events WHERE code = new_code) LOOP
            n := n + 1;
            IF n > 50 THEN
                RAISE EXCEPTION 'no free event code for %', grp.owner_email;
            END IF;
            SELECT string_agg(substr(alphabet, 1 + floor(random() * length(alphabet))::int, 1), '')
            INTO new_code FROM generate_series(1, 6);
        END LOOP;

        INSERT INTO photobooth_events (name, event_date, created_by, source, code, approval_required)
        VALUES (CASE WHEN grp.chunk = 0 THEN 'Mes collages' ELSE 'Mes collages (' || (grp.chunk + 1) || ')' END,
                (grp.last_edit AT TIME ZONE 'Europe/Paris')::date, grp.owner_email, 'studio', new_code, TRUE)
        RETURNING id INTO new_id;

        UPDATE photobooth_designs SET event_id = new_id WHERE id = ANY (grp.ids);
    END LOOP;
END $$;

-- Deleting an event deletes its collages (the studio asks first; the booths keep the copy they have).
ALTER TABLE photobooth_designs DROP CONSTRAINT IF EXISTS photobooth_designs_event_id_fkey;
ALTER TABLE photobooth_designs
    ADD CONSTRAINT photobooth_designs_event_id_fkey FOREIGN KEY (event_id) REFERENCES photobooth_events (id) ON DELETE CASCADE,
    ALTER COLUMN event_id SET NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- The events made by the Up step stay (with their collages): the previous version of the server shows them too.
ALTER TABLE photobooth_designs DROP CONSTRAINT IF EXISTS photobooth_designs_event_id_fkey;
ALTER TABLE photobooth_designs
    ALTER COLUMN event_id DROP NOT NULL,
    ADD CONSTRAINT photobooth_designs_event_id_fkey FOREIGN KEY (event_id) REFERENCES photobooth_events (id) ON DELETE SET NULL;
-- +goose StatementEnd
