-- +goose Up
ALTER TABLE llm_models ADD COLUMN input_limit_source TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_embedding_failures ADD COLUMN slow BOOLEAN NOT NULL DEFAULT false;
-- Slow retries remain visible in attempts without consuming the content abandonment budget.
ALTER TABLE knowledge_embedding_failures ADD COLUMN content_attempts INTEGER NOT NULL DEFAULT 0;
UPDATE knowledge_embedding_failures SET content_attempts = attempts;
-- created_at already exists in the vector migration; retain that original provenance.
ALTER TABLE knowledge_embeddings ADD COLUMN via_batch BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE knowledge_documents ADD COLUMN rechunk_failures INTEGER NOT NULL DEFAULT 0;
-- When the batch address last passed its check: what it wrote since is redone after a mismatch.
ALTER TABLE knowledge_embedding_spaces ADD COLUMN batch_checked_at TIMESTAMPTZ;
-- How each space's input limit was learnt, and since when a build has been left (its rollback window).
ALTER TABLE knowledge_embedding_spaces ADD COLUMN input_limit_source TEXT NOT NULL DEFAULT '';
ALTER TABLE knowledge_embedding_spaces ADD COLUMN abandoned_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE knowledge_embedding_spaces DROP COLUMN abandoned_at;
ALTER TABLE knowledge_embedding_spaces DROP COLUMN input_limit_source;
ALTER TABLE knowledge_embedding_spaces DROP COLUMN batch_checked_at;
ALTER TABLE knowledge_documents DROP COLUMN rechunk_failures;
ALTER TABLE knowledge_embeddings DROP COLUMN via_batch;
ALTER TABLE knowledge_embedding_failures DROP COLUMN content_attempts;
ALTER TABLE knowledge_embedding_failures DROP COLUMN slow;
ALTER TABLE llm_models DROP COLUMN input_limit_source;
