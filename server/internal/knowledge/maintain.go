package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/jobs"
)

type maintainArgs struct{}

func (maintainArgs) Kind() string { return "knowledge.maintain" }

type maintainWorker struct{ m *Module }

func (w maintainWorker) Work(ctx context.Context, _ *jobs.Job[maintainArgs]) error {
	_, err := w.m.maintain(ctx)
	return err
}

type checkResult struct {
	At            time.Time `json:"at"`
	Collected     int64     `json:"collected"`
	BadDimensions int64     `json:"bad_dimensions"`
	IndexRebuilt  bool      `json:"index_rebuilt"`
	// IndexQueued: the index was found unusable and its rebuild queued (a job of its own, which
	// sets IndexRebuilt on the recorded check when done).
	IndexQueued   bool  `json:"index_queued"`
	KeyMismatches int64 `json:"key_mismatches"`
}

// Disabled sources retain reusable vectors for the same window as retired spaces.
func retainsVectors() string {
	return `(` + participates() + ` OR EXISTS (SELECT 1 FROM knowledge_repos r
		WHERE r.id = d.repo_id AND r.vector_disabled_at > $2))`
}

func (m *Module) maintain(ctx context.Context) (checkResult, error) {
	return m.maintainWithActor(ctx, "")
}

func (m *Module) maintainWithActor(ctx context.Context, actor string) (checkResult, error) {
	result := checkResult{At: m.now()}
	conn, locked, err := m.lockIndex(ctx, actor != "")
	if err != nil {
		return result, err
	}
	if !locked {
		return result, nil
	}
	defer m.unlockIndex(conn)
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	spaces, err := m.loadSpaces(ctx)
	if err != nil {
		return result, err
	}
	// Collection commits one batch at a time, so record the requested action before its first write.
	if actor != "" {
		if err := auth.AuditIn(ctx, conn, actor, "knowledge.index.check", "knowledge index"); err != nil {
			return result, fmt.Errorf("audit index maintenance: %w", err)
		}
	}
	// Keep time for the result write after collection or sampling exhausts the inspection budget.
	workCtx, stopWork := context.WithTimeout(ctx, 35*time.Second)
	defer stopWork()
	for _, sp := range spaces {
		if workCtx.Err() != nil {
			break
		}
		if sp.State != "active" && sp.State != "building" {
			continue
		}
		check := checkResult{At: result.At}
		needsRebuild := false
		check.Collected, err = collectIndexBatches(workCtx, conn, `
			DELETE FROM knowledge_embeddings WHERE space_id = $1 AND embed_key IN (
			 SELECT e.embed_key FROM knowledge_embeddings e WHERE e.space_id = $1
			  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
			                  WHERE c.embed_key = e.embed_key AND `+retainsVectors()+`)
			 LIMIT 5000)`, sp.ID, result.At.Add(-rollbackWindow))
		if err != nil {
			return result, fmt.Errorf("collect unused vectors: %w", err)
		}
		if _, err := collectIndexBatches(workCtx, conn, `
			DELETE FROM knowledge_embedding_failures WHERE space_id = $1 AND embed_key IN (
			 SELECT f.embed_key FROM knowledge_embedding_failures f WHERE f.space_id = $1
			  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
			                  WHERE c.embed_key = f.embed_key AND `+participates()+`)
			 LIMIT 5000)`, sp.ID); err != nil {
			return result, fmt.Errorf("collect unused embedding failures: %w", err)
		}
		check.BadDimensions, err = collectIndexBatches(workCtx, conn, `DELETE FROM knowledge_embeddings
			WHERE space_id = $1 AND embed_key IN (SELECT embed_key FROM knowledge_embeddings
			 WHERE space_id = $1 AND cardinality(embedding) <> $2 LIMIT 5000)`, sp.ID, sp.Dimensions)
		if err != nil {
			return result, fmt.Errorf("remove vectors with wrong dimensions: %w", err)
		}
		if workCtx.Err() == nil {
			var valid bool
			if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass($1) AND indisvalid)`,
				fmt.Sprintf("knowledge_embeddings_space_%d", sp.ID)).Scan(&valid); err != nil {
				return result, fmt.Errorf("inspect vector index: %w", err)
			}
			if !valid {
				needsRebuild, check.IndexQueued = true, true
				if _, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces SET indexed_at = NULL WHERE id = $1`, sp.ID); err != nil {
					return result, err
				}
			}
			check.KeyMismatches, err = m.sampleEmbeddingKeys(workCtx, conn, sp.ID)
			if err != nil && workCtx.Err() == nil {
				return result, err
			}
		}
		raw, err := json.Marshal(check)
		if err != nil {
			return result, fmt.Errorf("encode index maintenance: %w", err)
		}
		if _, err := m.store.pool.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_check = $2 WHERE id = $1`, sp.ID, raw); err != nil {
			return result, fmt.Errorf("record index maintenance: %w", err)
		}
		if needsRebuild {
			if err := m.queueVectorIndex(ctx, sp.ID); err != nil {
				return result, fmt.Errorf("queue vector index repair: %w", err)
			}
		}
		result.Collected += check.Collected
		result.IndexQueued = result.IndexQueued || check.IndexQueued
		result.BadDimensions += check.BadDimensions
		result.KeyMismatches += check.KeyMismatches
	}
	return result, nil
}

func collectIndexBatches(ctx context.Context, conn *pgxpool.Conn, query string, args ...any) (int64, error) {
	var collected int64
	for ctx.Err() == nil {
		// Each statement is its own transaction, retaining progress when the budget runs out.
		tag, err := conn.Exec(ctx, query, args...)
		if err != nil {
			if ctx.Err() != nil {
				return collected, nil
			}
			return collected, err
		}
		collected += tag.RowsAffected()
		if tag.RowsAffected() < 5000 {
			break
		}
	}
	return collected, nil
}

// sampleEmbeddingKeys checks up to 100 chunks spread over the whole primary key: the first chunk
// with a vector at or after each of 100 random ids, every chunk when there are no more ids than
// that. The cost does not grow with the library, a small library is sampled at all (a page sample,
// TABLESAMPLE SYSTEM, often reads none of a few thousand rows), and the sample is not one run of
// neighbouring chunks from the same few documents.
func (m *Module) sampleEmbeddingKeys(ctx context.Context, conn *pgxpool.Conn, spaceID int64) (int64, error) {
	var lo, hi int64
	if err := conn.QueryRow(ctx, `SELECT coalesce(min(id), 0), coalesce(max(id), 0) FROM knowledge_chunks`).Scan(&lo, &hi); err != nil {
		return 0, fmt.Errorf("sample embedding keys: %w", err)
	}
	var starts []int64
	if hi-lo < 100 {
		for id := lo; id <= hi; id++ {
			starts = append(starts, id)
		}
	} else {
		for range 100 {
			starts = append(starts, lo+rand.Int64N(hi-lo+1))
		}
	}
	rows, err := conn.Query(ctx, `SELECT DISTINCT ON (c.id) d.title, c.heading_path, c.content, c.embed_key
		FROM unnest($2::bigint[]) AS r(id)
		CROSS JOIN LATERAL (SELECT c.id, c.document_id, c.heading_path, c.content, c.embed_key
		  FROM knowledge_chunks c JOIN knowledge_embeddings e ON e.embed_key = c.embed_key AND e.space_id = $1
		 WHERE c.id >= r.id ORDER BY c.id LIMIT 1) c
		JOIN knowledge_documents d ON d.id = c.document_id
		ORDER BY c.id`, spaceID, starts)
	if err != nil {
		return 0, fmt.Errorf("sample embedding keys: %w", err)
	}
	defer rows.Close()
	var mismatches int64
	for rows.Next() {
		var title, heading, content string
		var key []byte
		if err := rows.Scan(&title, &heading, &content, &key); err != nil {
			return mismatches, fmt.Errorf("scan embedding key sample: %w", err)
		}
		if !bytes.Equal(key, embedKey(title, heading, content)) {
			mismatches++
		}
	}
	return mismatches, rows.Err()
}
