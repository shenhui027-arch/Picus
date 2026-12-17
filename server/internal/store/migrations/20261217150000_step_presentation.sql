-- +goose Up
-- Keep the server's evidence separate from the model's arguments and its result budget.
ALTER TABLE agent_steps ADD COLUMN presentation jsonb;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN presentation;
