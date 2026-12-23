-- +goose Up
-- +goose StatementBegin
-- OL'IMT'PE, the student team against sexual and gender-based violence (VSS): a new team every year.
-- Its referents answer the phone at any time; the other members have a duty (communication, events...).
CREATE TABLE IF NOT EXISTS olimtpe_team
(
    email       VARCHAR(100) PRIMARY KEY REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    is_referent BOOLEAN      NOT NULL DEFAULT false,
    duty        VARCHAR(60)  NOT NULL DEFAULT '',
    -- The number the person agreed to show here; never copied from their account.
    phone       VARCHAR(20)  NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT now()
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS olimtpe_contacts
(
    id       SERIAL PRIMARY KEY,
    section  VARCHAR(12)  NOT NULL CHECK (section IN ('school', 'external', 'emergency')),
    name     VARCHAR(120) NOT NULL,
    details  VARCHAR(200) NOT NULL DEFAULT '',
    phone    VARCHAR(20)  NOT NULL DEFAULT '',
    email    VARCHAR(100) NOT NULL DEFAULT '',
    address  VARCHAR(200) NOT NULL DEFAULT '',
    position INTEGER      NOT NULL DEFAULT 0
);
-- +goose StatementEnd
-- +goose StatementBegin
-- Public services only: the people to contact at the school are entered in the app, not in this public repository.
INSERT INTO olimtpe_contacts (section, name, phone, address, position)
VALUES ('external', 'Maison des services universitaires de Nantes', '02 40 37 10 50', '110 boulevard Michelet, 44000 Nantes', 10),
       ('emergency', 'CHU de Nantes', '02 40 08 33 33', 'Hôtel-Dieu, 1 place Alexis Ricordeau, 44000 Nantes', 10),
       ('emergency', 'Urgences gynécologie-obstétrique de Nantes', '02 40 08 32 17', '38 boulevard Jean-Monnet, 44000 Nantes', 20);
-- +goose StatementEnd
-- +goose StatementBegin
-- Who is on duty at an event, by time slot shared by several people (21h-23h, 23h-1h...).
CREATE TABLE IF NOT EXISTS olimtpe_shifts
(
    id        SERIAL PRIMARY KEY,
    id_events INTEGER     NOT NULL REFERENCES events (id_events) ON DELETE CASCADE,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at   TIMESTAMPTZ NOT NULL,
    CHECK (ends_at > starts_at)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_olimtpe_shifts_event ON olimtpe_shifts (id_events, starts_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS olimtpe_shift_people
(
    id_shift    INTEGER      NOT NULL REFERENCES olimtpe_shifts (id) ON DELETE CASCADE,
    email       VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    is_referent BOOLEAN      NOT NULL DEFAULT false,
    PRIMARY KEY (id_shift, email)
);
-- +goose StatementEnd
-- +goose StatementBegin
-- A report. An anonymous one never has an email: the database itself refuses it.
CREATE TABLE IF NOT EXISTS olimtpe_reports
(
    id         UUID PRIMARY KEY     DEFAULT gen_random_uuid(),
    -- SHA-256 of the random key kept on the reporter's phone: it opens the conversation, and says nothing about them.
    key_hash   BYTEA       NOT NULL UNIQUE,
    anonymous  BOOLEAN     NOT NULL,
    email      VARCHAR(100) REFERENCES newf (email) ON DELETE SET NULL ON UPDATE CASCADE,
    urgent     BOOLEAN     NOT NULL DEFAULT false,
    kind       VARCHAR(10) NOT NULL CHECK (kind IN ('victim', 'witness', 'other')),
    place      VARCHAR(200) NOT NULL DEFAULT '',
    message    TEXT        NOT NULL DEFAULT '',
    phone      VARCHAR(20) NOT NULL DEFAULT '',
    id_events  INTEGER REFERENCES events (id_events) ON DELETE SET NULL,
    status     VARCHAR(12) NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'in_progress', 'closed')),
    seen_at    TIMESTAMPTZ,
    reminders  SMALLINT    NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at  TIMESTAMPTZ,
    CHECK (NOT anonymous OR email IS NULL)
);
-- +goose StatementEnd
-- +goose StatementBegin
-- Who may read a report, fixed when it is sent. excluded: the reporter asked that this person never sees it.
CREATE TABLE IF NOT EXISTS olimtpe_report_recipients
(
    id_report UUID         NOT NULL REFERENCES olimtpe_reports (id) ON DELETE CASCADE,
    email     VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    excluded  BOOLEAN      NOT NULL DEFAULT false,
    PRIMARY KEY (id_report, email)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS olimtpe_report_messages
(
    id         BIGSERIAL PRIMARY KEY,
    id_report  UUID        NOT NULL REFERENCES olimtpe_reports (id) ON DELETE CASCADE,
    from_team  BOOLEAN     NOT NULL,
    -- Only for the team's answers.
    author     VARCHAR(100) REFERENCES newf (email) ON DELETE SET NULL ON UPDATE CASCADE,
    body       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (from_team OR author IS NULL)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_olimtpe_messages_report ON olimtpe_report_messages (id_report, id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS olimtpe_report_messages, olimtpe_report_recipients, olimtpe_reports,
    olimtpe_shift_people, olimtpe_shifts, olimtpe_contacts, olimtpe_team;
-- +goose StatementEnd
