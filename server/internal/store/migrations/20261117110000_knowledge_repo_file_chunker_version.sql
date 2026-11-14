-- +goose Up
-- The repoChunkerVersion each repository file was cut with. A sync after an upgrade cuts again only
-- the files of an older version, so one cut short by its time limit or a restart keeps its progress.
-- Every file cut so far was cut with version 1, the first.
ALTER TABLE knowledge_documents ADD COLUMN repo_chunker_version INTEGER NOT NULL DEFAULT 0;
UPDATE knowledge_documents SET repo_chunker_version = 1 WHERE repo_chunker <> '';

-- +goose Down
ALTER TABLE knowledge_documents DROP COLUMN repo_chunker_version;
