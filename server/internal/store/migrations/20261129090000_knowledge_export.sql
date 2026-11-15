-- +goose Up
ALTER TABLE knowledge_documents ADD COLUMN imported_from TEXT NOT NULL DEFAULT '';
CREATE INDEX knowledge_documents_imported_from ON knowledge_documents (imported_from) WHERE imported_from <> '';
ALTER TABLE knowledge_repos ADD COLUMN offline BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE knowledge_origin (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    id TEXT NOT NULL
);

CREATE TABLE knowledge_import_jobs (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    state TEXT NOT NULL CHECK (state IN ('checked', 'running', 'done', 'failed', 'cancelled', 'interrupted')),
    file TEXT NOT NULL DEFAULT '',
    pack_id TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT '',
    plan JSONB NOT NULL DEFAULT '{}',
    progress JSONB NOT NULL DEFAULT '{}',
    result JSONB NOT NULL DEFAULT '{}',
    error TEXT NOT NULL DEFAULT '',
    mirror BOOLEAN NOT NULL DEFAULT false,
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ
);
CREATE INDEX knowledge_import_jobs_checked ON knowledge_import_jobs (created_at) WHERE state = 'checked';

-- +goose Down
DROP TABLE knowledge_import_jobs;
DROP TABLE knowledge_origin;
ALTER TABLE knowledge_repos DROP COLUMN offline;
DROP INDEX knowledge_documents_imported_from;
ALTER TABLE knowledge_documents DROP COLUMN imported_from;
