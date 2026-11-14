-- +goose Up
-- A Git repository the knowledge base reads from. Its text files become documents of type "code".
CREATE TABLE knowledge_repos (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name             TEXT NOT NULL UNIQUE,
    url              TEXT NOT NULL,
    branch           TEXT NOT NULL,
    token_sealed     BYTEA,                         -- sealed access token; NULL for an anonymous repository
    include_paths    TEXT[] NOT NULL DEFAULT '{}',  -- directory prefixes; empty means the whole repository
    exclude_paths    TEXT[] NOT NULL DEFAULT '{}',
    extensions       TEXT[] NOT NULL DEFAULT '{}',  -- extensions without the dot, and whole file names
    interval_minutes INTEGER NOT NULL DEFAULT 60,   -- 0 turns scheduled syncing off
    status           TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'ok', 'partial', 'failed')), -- outcome of the last sync
    sync_requested   BOOLEAN NOT NULL DEFAULT true,
    sync_started_at  TIMESTAMPTZ,                   -- set while a sync runs
    failures         INTEGER NOT NULL DEFAULT 0,   -- consecutive failed syncs
    next_sync_at     TIMESTAMPTZ,                   -- next scheduled sync; NULL means unscheduled
    last_attempt_at  TIMESTAMPTZ,
    last_synced_at   TIMESTAMPTZ,                   -- the last sync that ended ok or partial
    last_commit      TEXT NOT NULL DEFAULT '',      -- the commit the index reflects; emptied when the rules change
    error_code       TEXT NOT NULL DEFAULT '',
    error_detail     TEXT NOT NULL DEFAULT '',
    stats            JSONB NOT NULL DEFAULT '{}',
    created_by       TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE knowledge_documents DROP CONSTRAINT knowledge_documents_doc_type_check;
ALTER TABLE knowledge_documents ADD CONSTRAINT knowledge_documents_doc_type_check CHECK (doc_type IN ('sop', 'runbook', 'case', 'manual', 'code'));
ALTER TABLE knowledge_documents ADD COLUMN repo_id BIGINT REFERENCES knowledge_repos (id) ON DELETE CASCADE;
ALTER TABLE knowledge_documents ADD COLUMN repo_path TEXT NOT NULL DEFAULT '';   -- the file's path inside the repository
ALTER TABLE knowledge_documents ADD COLUMN repo_commit TEXT NOT NULL DEFAULT ''; -- the commit the file was last indexed at
ALTER TABLE knowledge_documents ADD COLUMN repo_blob TEXT NOT NULL DEFAULT '';   -- Git blob hash, tells a changed file from an unchanged one
CREATE INDEX knowledge_documents_repo_idx ON knowledge_documents (repo_id) WHERE repo_id IS NOT NULL;

-- Lines of the file a chunk covers, from 1; NULL for documents that are not repository files.
ALTER TABLE knowledge_chunks ADD COLUMN start_line INTEGER;
ALTER TABLE knowledge_chunks ADD COLUMN end_line INTEGER;

-- +goose Down
ALTER TABLE knowledge_chunks DROP COLUMN end_line;
ALTER TABLE knowledge_chunks DROP COLUMN start_line;
DELETE FROM knowledge_documents WHERE repo_id IS NOT NULL;
DROP INDEX knowledge_documents_repo_idx;
ALTER TABLE knowledge_documents DROP COLUMN repo_blob;
ALTER TABLE knowledge_documents DROP COLUMN repo_commit;
ALTER TABLE knowledge_documents DROP COLUMN repo_path;
ALTER TABLE knowledge_documents DROP COLUMN repo_id;
ALTER TABLE knowledge_documents DROP CONSTRAINT knowledge_documents_doc_type_check;
ALTER TABLE knowledge_documents ADD CONSTRAINT knowledge_documents_doc_type_check CHECK (doc_type IN ('sop', 'runbook', 'case', 'manual'));
DROP TABLE knowledge_repos;
