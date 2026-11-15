-- +goose Up
-- The most a model may write in one answer, thinking included, in tokens; 0 when not known (the
-- service's own default then applies). It is sent as the answer's cap on every request.
ALTER TABLE llm_models ADD COLUMN max_output INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE llm_models DROP COLUMN max_output;
