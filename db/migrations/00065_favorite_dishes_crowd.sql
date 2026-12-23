-- +goose Up
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS restaurant_favorites
(
    email                  VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    id_restaurant_articles INTEGER      NOT NULL REFERENCES restaurant_articles (id_restaurant_articles) ON DELETE CASCADE,
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT now(),
    PRIMARY KEY (email, id_restaurant_articles)
);
-- One alert a day per person, even when the menu is corrected afterwards.
CREATE TABLE IF NOT EXISTS restaurant_favorite_alerts
(
    email VARCHAR(100) NOT NULL REFERENCES newf (email) ON DELETE CASCADE ON UPDATE CASCADE,
    day   DATE         NOT NULL,
    PRIMARY KEY (email, day)
);
INSERT INTO services (name) VALUES ('FAVORITE_DISH') ON CONFLICT (name) DO NOTHING;
INSERT INTO notifications (email, id_services)
SELECT n.email, s.id_services FROM newf n CROSS JOIN services s WHERE s.name = 'FAVORITE_DISH'
ON CONFLICT (email, id_services) DO NOTHING;
-- +goose StatementEnd
-- +goose StatementBegin
-- How busy the restaurant is, from phones that agreed to say "somebody came in" and "somebody left". A visit is a
-- random number made for that visit only: no account, no phone, no position, and it is deleted the next day.
CREATE TABLE IF NOT EXISTS ru_visits
(
    id         UUID PRIMARY KEY,
    entered_at TIMESTAMPTZ NOT NULL,
    left_at    TIMESTAMPTZ
);
-- The most people at once in each quarter of an hour: only counts, kept to know the usual rhythm.
CREATE TABLE IF NOT EXISTS ru_crowd
(
    day     DATE     NOT NULL,
    quarter SMALLINT NOT NULL CHECK (quarter BETWEEN 0 AND 95),
    people  INTEGER  NOT NULL,
    PRIMARY KEY (day, quarter)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS ru_crowd;
DROP TABLE IF EXISTS ru_visits;
DELETE FROM services WHERE name = 'FAVORITE_DISH';
DROP TABLE IF EXISTS restaurant_favorite_alerts;
DROP TABLE IF EXISTS restaurant_favorites;
-- +goose StatementEnd
