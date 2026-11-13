-- +goose Up
ALTER TABLE agent_steps ADD COLUMN full_result TEXT;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN full_result;
