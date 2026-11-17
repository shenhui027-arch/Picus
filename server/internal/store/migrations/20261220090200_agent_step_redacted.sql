-- +goose Up
-- How many credentials were masked in what a tool returned, before the model read it and before it
-- was stored (package redact); the console shows it on the step.
ALTER TABLE agent_steps ADD COLUMN redacted INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN redacted;
