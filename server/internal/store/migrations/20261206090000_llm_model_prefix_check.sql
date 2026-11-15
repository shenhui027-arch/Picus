-- +goose Up
-- Whether the model checks the prefix of the thinking it is sent back, as the administrator set it;
-- NULL follows the table of known models.
ALTER TABLE llm_models ADD COLUMN prefix_check BOOLEAN;

-- +goose Down
ALTER TABLE llm_models DROP COLUMN prefix_check;
