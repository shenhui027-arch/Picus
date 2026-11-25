-- +goose Up
ALTER TABLE agent_steps ADD COLUMN tool_calls integer;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN tool_calls;
