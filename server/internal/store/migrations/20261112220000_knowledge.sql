-- +goose Up
-- vector is reserved for semantic search; no column uses a dimension or an index yet.
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE knowledge_documents (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title       TEXT NOT NULL,
    doc_type    TEXT NOT NULL CHECK (doc_type IN ('sop', 'runbook', 'case', 'manual')),
    format      TEXT NOT NULL CHECK (format IN ('markdown', 'text', 'docx', 'pdf')),
    source      TEXT NOT NULL DEFAULT '导入',
    owner       TEXT NOT NULL DEFAULT '',
    path        TEXT NOT NULL UNIQUE,          -- importing the same path again updates the document
    body        TEXT NOT NULL,                 -- Markdown for markdown/docx (front matter removed), plain text for text/pdf
    original    BYTEA NOT NULL,                -- the uploaded file as is
    size_bytes  INTEGER NOT NULL,
    sha256      TEXT NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL,          -- the document's own update time: front matter "updated", else the import time
    imported_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    imported_by TEXT NOT NULL
);

-- tsv holds lexemes cut by the application (whole Latin words plus their parts, CJK single
-- characters plus pairs), not by PostgreSQL's parser.
CREATE TABLE knowledge_chunks (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    document_id     BIGINT NOT NULL REFERENCES knowledge_documents (id) ON DELETE CASCADE,
    ordinal         INTEGER NOT NULL,            -- order inside the document, from 0
    heading         TEXT NOT NULL DEFAULT '',    -- section heading; empty for text, "第 N 页" for pdf
    section         INTEGER NOT NULL DEFAULT -1, -- index of the heading among all headings of the Markdown, -1 when none
    content         TEXT NOT NULL,               -- plain text with the Markdown syntax removed
    tsv             tsvector NOT NULL,
    embedding       vector,                      -- semantic search; NULL until a model is configured
    embedding_model TEXT,
    UNIQUE (document_id, ordinal)
);
CREATE INDEX knowledge_chunks_tsv ON knowledge_chunks USING gin (tsv);
-- Search reads tsv of every matching chunk for ts_rank. Kept in the row (compressed) rather than
-- in the TOAST table, a read is a decompression instead of a TOAST lookup: about three times
-- faster for a query matching thousands of chunks.
ALTER TABLE knowledge_chunks ALTER COLUMN tsv SET STORAGE MAIN;

-- +goose Down
DROP TABLE knowledge_chunks;
DROP TABLE knowledge_documents;
