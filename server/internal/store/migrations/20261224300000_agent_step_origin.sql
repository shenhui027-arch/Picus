-- +goose Up
-- A reused step names the call it stands for so both steps refer to the same observation.
ALTER TABLE agent_steps ADD COLUMN origin TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN origin;
