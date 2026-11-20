-- +goose Up
-- A line the platform writes carries a code and its parameters, which the console words in the
-- reader's language; text keeps only what people or monitoring wrote (a note, an alert's summary).
-- Lines written before this keep their Chinese text and have no code.
ALTER TABLE incident_timeline ADD COLUMN code TEXT NOT NULL DEFAULT '';
ALTER TABLE incident_timeline ADD COLUMN params JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE incident_timeline DROP COLUMN params;
ALTER TABLE incident_timeline DROP COLUMN code;
