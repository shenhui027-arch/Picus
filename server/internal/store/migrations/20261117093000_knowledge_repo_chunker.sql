-- +goose Up
-- How a repository file was cut: 'syntax' (at declarations), 'markdown' (at headings), 'lines', or
-- 'syntax_failed' (a parser exists but the file did not parse, so by lines).
ALTER TABLE knowledge_documents ADD COLUMN repo_chunker TEXT NOT NULL DEFAULT '';
-- The version of the cutting the source's index was built with (repoChunkerVersion): a sync with a
-- newer one cuts every file again. 0 for sources indexed before cutting by syntax; sync them now.
ALTER TABLE knowledge_repos ADD COLUMN chunker_version INTEGER NOT NULL DEFAULT 0;
UPDATE knowledge_repos SET sync_requested = true;

-- +goose Down
ALTER TABLE knowledge_repos DROP COLUMN chunker_version;
ALTER TABLE knowledge_documents DROP COLUMN repo_chunker;
