-- +goose Up
-- Collect keys for all repository documents, including those from offline sources.
-- +goose StatementBegin
CREATE TEMP TABLE repo_code_removed_embed_keys ON COMMIT DROP AS
SELECT DISTINCT c.embed_key
FROM knowledge_chunks AS c
JOIN knowledge_documents AS d ON d.id = c.document_id
WHERE d.repo_id IS NOT NULL AND c.embed_key IS NOT NULL;
-- +goose StatementEnd

DELETE FROM knowledge_documents WHERE repo_id IS NOT NULL;
DELETE FROM knowledge_repos WHERE offline;

-- Keep keys still used by any remaining chunk, across all spaces.
DELETE FROM knowledge_embeddings AS e
USING repo_code_removed_embed_keys AS removed
WHERE e.embed_key = removed.embed_key
  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks AS c WHERE c.embed_key = removed.embed_key);

DELETE FROM knowledge_embedding_failures AS f
USING repo_code_removed_embed_keys AS removed
WHERE f.embed_key = removed.embed_key
  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks AS c WHERE c.embed_key = removed.embed_key);

DROP TABLE knowledge_symbol_refs;
DROP TABLE knowledge_symbols;

ALTER TABLE knowledge_documents
    DROP COLUMN repo_path,
    DROP COLUMN repo_commit,
    DROP COLUMN repo_blob,
    DROP COLUMN repo_chunker,
    DROP COLUMN repo_chunker_version,
    DROP CONSTRAINT knowledge_documents_doc_type_check;
ALTER TABLE knowledge_documents ADD CONSTRAINT knowledge_documents_doc_type_check
    CHECK (doc_type IN ('sop', 'runbook', 'case', 'manual'));

ALTER TABLE knowledge_repos
    DROP COLUMN chunker_version,
    DROP COLUMN offline,
    DROP COLUMN vector_enabled,
    DROP COLUMN vector_disabled_at;

-- Reimport release notes and check published graphs on the next sync.
UPDATE knowledge_repos
SET stats = '{}',
    last_commit = '',
    notes_commit = '',
    force_compare = true,
    sync_requested = true;

-- +goose Down
ALTER TABLE knowledge_documents
    ADD COLUMN repo_path TEXT NOT NULL DEFAULT '',
    ADD COLUMN repo_commit TEXT NOT NULL DEFAULT '',
    ADD COLUMN repo_blob TEXT NOT NULL DEFAULT '',
    ADD COLUMN repo_chunker TEXT NOT NULL DEFAULT '',
    ADD COLUMN repo_chunker_version INTEGER NOT NULL DEFAULT 0,
    DROP CONSTRAINT knowledge_documents_doc_type_check;
ALTER TABLE knowledge_documents ADD CONSTRAINT knowledge_documents_doc_type_check
    CHECK (doc_type IN ('sop', 'runbook', 'case', 'manual', 'code'));

ALTER TABLE knowledge_repos
    ADD COLUMN chunker_version INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN offline BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN vector_enabled BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN vector_disabled_at TIMESTAMPTZ;

CREATE TABLE knowledge_symbols (
    document_id BIGINT NOT NULL REFERENCES knowledge_documents (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL,
    container   TEXT NOT NULL DEFAULT '',
    start_line  INTEGER NOT NULL,
    end_line    INTEGER NOT NULL
);
CREATE INDEX knowledge_symbols_name_idx ON knowledge_symbols (name);
CREATE INDEX knowledge_symbols_document_idx ON knowledge_symbols (document_id);

CREATE TABLE knowledge_symbol_refs (
    document_id BIGINT NOT NULL REFERENCES knowledge_documents (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    lines       INTEGER[] NOT NULL,
    PRIMARY KEY (name, document_id)
);
CREATE INDEX knowledge_symbol_refs_document_idx ON knowledge_symbol_refs (document_id);
