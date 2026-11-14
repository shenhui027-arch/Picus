-- +goose Up
-- Vectors for semantic search. Nothing here needs the pgvector extension: vectors are stored as
-- REAL[], and the knowledge module creates the extension and one HNSW index per space at run time
-- when the database has it. Without it the tables stay empty and search is keyword-only.

-- A space is one snapshot of the embedding model's configuration: a change of model,
-- dimensions or input format is a new space. Origins can change after a matching fingerprint probe.
-- At most one is active (searched); besides it, one may
-- be building (a new model being filled in) or retired (the one switched away from, kept to switch
-- back to for 7 days).
CREATE TABLE knowledge_embedding_spaces (
    id                   BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    model_id             BIGINT,                -- llm_models.id when the space was made; provenance only
    provider_host        TEXT NOT NULL,
    model                TEXT NOT NULL,
    dimensions           INTEGER NOT NULL CHECK (dimensions BETWEEN 1 AND 4000),
    request_dimensions   INTEGER NOT NULL DEFAULT 0, -- sent as "dimensions" when not 0
    max_input_tokens     INTEGER NOT NULL,
    query_prefix         TEXT NOT NULL DEFAULT '',
    document_prefix      TEXT NOT NULL DEFAULT '',
    input_version        INTEGER NOT NULL,      -- how the text sent for a chunk is put together
    fingerprint          REAL[] NOT NULL,       -- vectors of fixed probe texts, concatenated
    state                TEXT NOT NULL CHECK (state IN ('building', 'active', 'retired')),
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    indexed_at           TIMESTAMPTZ,           -- the HNSW index was built
    activated_at         TIMESTAMPTZ,
    retired_at           TIMESTAMPTZ,
    checked_at           TIMESTAMPTZ,           -- last fingerprint check
    fingerprint_mismatch_at TIMESTAMPTZ,        -- a mismatch is reported, never an automatic deletion
    fingerprint_min_cosine  REAL,
    paused_until         TIMESTAMPTZ,           -- the service asked to wait (429) or cannot be reached
    unreachable_since    TIMESTAMPTZ,
    embedded_tokens      BIGINT NOT NULL DEFAULT 0,
    requests             BIGINT NOT NULL DEFAULT 0,
    last_error           TEXT NOT NULL DEFAULT '',
    last_error_at        TIMESTAMPTZ,
    last_check           JSONB
);
CREATE UNIQUE INDEX knowledge_embedding_spaces_one_active ON knowledge_embedding_spaces ((true)) WHERE state = 'active';

-- Vectors are addressed by content: embed_key hashes the version, title, heading path and body;
-- model prefixes belong to the space snapshot. A chunk
-- whose text changes gets a new key, so an old vector can never stand for new text; a chunk deleted
-- and rebuilt with the same text finds its vector again. No foreign key to the chunks for that reason:
-- search reaches vectors through the chunks, and vectors no chunk uses are deleted in the same
-- transaction as chunk removal, with daily collection as a fallback.
CREATE TABLE knowledge_embeddings (
    space_id   BIGINT NOT NULL REFERENCES knowledge_embedding_spaces (id) ON DELETE CASCADE,
    embed_key  BYTEA NOT NULL,
    embedding  REAL[] NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (space_id, embed_key)
);
CREATE INDEX knowledge_embeddings_embed_key ON knowledge_embeddings (embed_key);

CREATE TABLE knowledge_embedding_failures (
    space_id        BIGINT NOT NULL REFERENCES knowledge_embedding_spaces (id) ON DELETE CASCADE,
    embed_key       BYTEA NOT NULL,
    attempts        INTEGER NOT NULL,
    last_error      TEXT NOT NULL,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    gave_up         BOOLEAN NOT NULL DEFAULT FALSE,
    too_long        BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (space_id, embed_key)
);
CREATE INDEX knowledge_embedding_failures_embed_key ON knowledge_embedding_failures (embed_key);

-- heading_path is the chain of headings above a chunk (document title excluded), " › " between;
-- embed_key is NULL for a chunk with no text of its own, which is not embedded.
ALTER TABLE knowledge_chunks
    ADD COLUMN heading_path TEXT NOT NULL DEFAULT '',
    ADD COLUMN embed_key    BYTEA;
CREATE INDEX knowledge_chunks_embed_key ON knowledge_chunks (embed_key) WHERE embed_key IS NOT NULL;

-- chunker_version is the version of the chunking rules a document's chunks were cut with; documents
-- cut by older rules are cut again in the background from their original file.
ALTER TABLE knowledge_documents ADD COLUMN chunker_version INTEGER NOT NULL DEFAULT 0;

-- Repository code can contain credentials, so sending it to an embedding service is opt-in.
ALTER TABLE knowledge_repos
    ADD COLUMN vector_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN vector_disabled_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE knowledge_repos DROP COLUMN vector_enabled, DROP COLUMN vector_disabled_at;
ALTER TABLE knowledge_documents DROP COLUMN chunker_version;
DROP INDEX knowledge_chunks_embed_key;
ALTER TABLE knowledge_chunks DROP COLUMN heading_path, DROP COLUMN embed_key;
DROP TABLE knowledge_embedding_failures;
DROP TABLE knowledge_embeddings;
DROP TABLE knowledge_embedding_spaces;
