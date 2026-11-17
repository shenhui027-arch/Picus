-- +goose Up
-- A tool call whose result the model was given only as the tool's one-sentence conclusion (nothing
-- wrong found, or no data): result holds that sentence and full_result the detail people see.
ALTER TABLE agent_steps ADD COLUMN concluded BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN concluded;
