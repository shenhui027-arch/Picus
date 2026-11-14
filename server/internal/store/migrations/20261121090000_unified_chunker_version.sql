-- +goose Up
ALTER TABLE knowledge_documents DROP COLUMN repo_chunker_version;
ALTER TABLE knowledge_repos DROP COLUMN chunker_version;

-- +goose Down
ALTER TABLE knowledge_documents ADD COLUMN repo_chunker_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE knowledge_repos ADD COLUMN chunker_version INTEGER NOT NULL DEFAULT 0;
