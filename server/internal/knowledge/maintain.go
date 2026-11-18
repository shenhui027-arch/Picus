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
	Incomplete    bool  `json:"incomplete,omitempty"`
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
		if sp.State != "active" && sp.State != "building" {
			continue
		}
		check := checkResult{At: result.At}
		needsRebuild := false
		step := "collect_unused_vectors"
		err = func() error {
			check.Collected, err = collectIndexBatches(workCtx, conn, `
			DELETE FROM knowledge_embeddings WHERE space_id = $1 AND embed_key IN (
			 SELECT e.embed_key FROM knowledge_embeddings e WHERE e.space_id = $1
			  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
			                  WHERE c.embed_key = e.embed_key AND `+retainsVectors()+`)
			 LIMIT 5000)`, sp.ID, result.At.Add(-rollbackWindow))
			if err != nil {
				return fmt.Errorf("collect unused vectors: %w", err)
			}
			step = "collect_unused_embedding_failures"
			if _, err := collectIndexBatches(workCtx, conn, `
			DELETE FROM knowledge_embedding_failures WHERE space_id = $1 AND embed_key IN (
			 SELECT f.embed_key FROM knowledge_embedding_failures f WHERE f.space_id = $1
			  AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
			                  WHERE c.embed_key = f.embed_key AND `+participates()+`)
			 LIMIT 5000)`, sp.ID); err != nil {
				return fmt.Errorf("collect unused embedding failures: %w", err)
			}
			step = "remove_wrong_dimensions"
			check.BadDimensions, err = collectIndexBatches(workCtx, conn, `DELETE FROM knowledge_embeddings
			WHERE space_id = $1 AND embed_key IN (SELECT embed_key FROM knowledge_embeddings
			 WHERE space_id = $1 AND cardinality(embedding) <> $2 LIMIT 5000)`, sp.ID, sp.Dimensions)
			if err != nil {
				return fmt.Errorf("remove vectors with wrong dimensions: %w", err)
			}
			step = "inspect_vector_index"
			var valid bool
			if err := conn.QueryRow(workCtx, `SELECT EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass($1) AND indisvalid)`,
				fmt.Sprintf("knowledge_embeddings_space_%d", sp.ID)).Scan(&valid); err != nil {
				return fmt.Errorf("inspect vector index: %w", err)
			}
			if !valid {
				needsRebuild, check.IndexQueued = true, true
				if _, err := conn.Exec(workCtx, `UPDATE knowledge_embedding_spaces SET indexed_at = NULL WHERE id = $1`, sp.ID); err != nil {
					return err
				}
			}
			step = "sample_embedding_keys"
			check.KeyMismatches, err = m.sampleEmbeddingKeys(workCtx, conn, sp.ID)
			return err
		}()
		if err != nil {
			if workCtx.Err() == nil {
				return result, err
			}
			check.Incomplete = true
			m.log.Warn("knowledge index maintenance incomplete", "space_id", sp.ID, "step", step, "error", err)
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
		result.Incomplete = result.Incomplete || check.Incomplete
	}
	return result, nil
}

func collectIndexBatches(ctx context.Context, conn *pgxpool.Conn, query string, args ...any) (int64, error) {
	var collected int64
	for {
		if err := ctx.Err(); err != nil {
			return collected, err
		}
		// Each statement is its own transaction, retaining progress when the budget runs out.
		tag, err := conn.Exec(ctx, query, args...)
		if err != nil {
			return collected, err
		}
		collected += tag.RowsAffected()
		if tag.RowsAffected() < 5000 {
			return collected, nil
		}
	}
}

// Bounding each random seek to its own segment prevents sparse spaces from rescanning the
// remaining table. Small libraries are inspected fully, including gaps left by deleted chunks.
func (m *Module) sampleEmbeddingKeys(ctx context.Context, conn *pgxpool.Conn, spaceID int64) (int64, error) {
	var lo, hi, count int64
	if err := conn.QueryRow(ctx, `SELECT coalesce(min(id), 0), coalesce(max(id), 0),
		(SELECT count(*) FROM (SELECT 1 FROM knowledge_chunks LIMIT 101) limited)
		FROM knowledge_chunks`).Scan(&lo, &hi, &count); err != nil {
		return 0, fmt.Errorf("sample embedding keys: %w", err)
	}
	var starts, ends []int64
	limit := 100
	if count <= 100 {
		starts, ends = []int64{lo}, []int64{hi + 1}
	} else {
		limit = 1
		width, remainder := (hi-lo+1)/100, (hi-lo+1)%100
		for k := int64(0); k < 100; k++ {
			start := lo + width*k + remainder*k/100
			end := lo + width*(k+1) + remainder*(k+1)/100
			starts = append(starts, start+rand.Int64N(end-start))
			ends = append(ends, end)
		}
	}
	rows, err := conn.Query(ctx, `SELECT d.title, c.heading_path, c.content, c.embed_key
		FROM unnest($2::bigint[], $3::bigint[]) AS r(id, end_id)
		CROSS JOIN LATERAL (SELECT c.id, c.document_id, c.heading_path, c.content, c.embed_key
		  FROM knowledge_chunks c JOIN knowledge_embeddings e ON e.embed_key = c.embed_key AND e.space_id = $1
		 WHERE c.id >= r.id AND c.id < r.end_id ORDER BY c.id LIMIT $4) c
		JOIN knowledge_documents d ON d.id = c.document_id
		ORDER BY c.id`, spaceID, starts, ends, limit)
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
