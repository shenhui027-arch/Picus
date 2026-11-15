-- +goose Up
-- How many times a model step was sent again after a passing failure or an empty answer, so the
-- console can say so in the reader's language. 0 for every other step and for steps from before.
ALTER TABLE agent_steps ADD COLUMN retries INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN retries;
