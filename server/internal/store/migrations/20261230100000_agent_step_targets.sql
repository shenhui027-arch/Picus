-- +goose Up
-- Targets are nullable because a call may not know what it observed.
ALTER TABLE agent_steps ADD COLUMN targets JSONB;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN targets;
