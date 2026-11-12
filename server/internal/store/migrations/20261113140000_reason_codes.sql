-- +goose Up
-- The outcome of a model's connection test as a code with its values, beside the Chinese sentence
-- in test_detail; the console words it in the user's language.
ALTER TABLE llm_models ADD COLUMN test_reason JSONB;

-- A document imported without a stated source used to get the word "导入". That is the absence of
-- a source, so it is stored as such and the console says "imported" in the user's language.
ALTER TABLE knowledge_documents ALTER COLUMN source SET DEFAULT '';
UPDATE knowledge_documents SET source = '' WHERE source = '导入';

-- +goose Down
UPDATE knowledge_documents SET source = '导入' WHERE source = '';
ALTER TABLE knowledge_documents ALTER COLUMN source SET DEFAULT '导入';
ALTER TABLE llm_models DROP COLUMN test_reason;
