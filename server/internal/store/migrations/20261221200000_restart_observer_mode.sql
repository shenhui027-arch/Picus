-- +goose Up
-- How the Edge watches a form ("journal" or "properties" for systemd); empty from an Edge too old to
-- report it, and for forms that have no mode.
ALTER TABLE restart_observers ADD COLUMN mode TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE restart_observers DROP COLUMN mode;
