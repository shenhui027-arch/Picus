-- +goose Up
-- A successful call can describe coverage without observing the target.
ALTER TABLE agent_steps ADD COLUMN observation TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN observation;
