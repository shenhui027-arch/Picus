package knowledge

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Old keys are checked after replacement chunks are inserted, preserving shared content.
// A running pack import pins vectors until its documents have made their references.
func deleteUnreferenced(ctx context.Context, tx pgx.Tx, keys [][]byte) error {
	if len(keys) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_embeddings e
		WHERE e.embed_key = ANY($1::bytea[])
		  AND NOT EXISTS (SELECT 1 FROM knowledge_import_jobs WHERE state = 'running')
		  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c WHERE c.embed_key = e.embed_key)`, keys); err != nil {
		return fmt.Errorf("delete unreferenced embeddings: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_embedding_failures f
		WHERE f.embed_key = ANY($1::bytea[])
		  AND NOT EXISTS (SELECT 1 FROM knowledge_import_jobs WHERE state = 'running')
		  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c WHERE c.embed_key = f.embed_key)`, keys); err != nil {
		return fmt.Errorf("delete unreferenced embedding failures: %w", err)
	}
	return nil
}
