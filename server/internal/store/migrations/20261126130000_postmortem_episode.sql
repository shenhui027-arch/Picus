-- +goose Up
ALTER TABLE postmortems ADD COLUMN episode_id bigint REFERENCES incident_episodes(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE postmortems DROP COLUMN episode_id;
