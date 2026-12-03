-- +goose Up
ALTER TABLE incident_timeline ADD COLUMN observed_at timestamptz;
UPDATE incident_timeline SET observed_at = at;
ALTER TABLE incident_timeline
    ALTER COLUMN observed_at SET NOT NULL,
    ALTER COLUMN observed_at SET DEFAULT clock_timestamp(),
    ADD COLUMN previous_versions jsonb NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE incident_timeline DROP COLUMN previous_versions, DROP COLUMN observed_at;
