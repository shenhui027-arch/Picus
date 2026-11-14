package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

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
	KeyMismatches int64     `json:"key_mismatches"`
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
	tx, err := conn.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("begin index maintenance: %w", err)
	}
	defer tx.Rollback(ctx)
	var rebuild []embeddingSpace
	for _, sp := range spaces {
		if sp.State != "active" && sp.State != "building" {
			continue
		}
		check := checkResult{At: result.At}
		tag, err := tx.Exec(ctx, `
			DELETE FROM knowledge_embeddings e WHERE e.space_id = $1
			 AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
			                 WHERE c.embed_key = e.embed_key AND `+retainsVectors()+`)`, sp.ID, result.At.Add(-rollbackWindow))
		if err != nil {
			return result, fmt.Errorf("collect unused vectors: %w", err)
		}
		check.Collected = tag.RowsAffected()
		if _, err := tx.Exec(ctx, `
			DELETE FROM knowledge_embedding_failures f WHERE f.space_id = $1
			 AND NOT EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
			                 WHERE c.embed_key = f.embed_key AND `+participates()+`)`, sp.ID); err != nil {
			return result, fmt.Errorf("collect unused embedding failures: %w", err)
		}
		tag, err = tx.Exec(ctx, `DELETE FROM knowledge_embeddings WHERE space_id = $1 AND cardinality(embedding) <> $2`, sp.ID, sp.Dimensions)
		if err != nil {
			return result, fmt.Errorf("remove vectors with wrong dimensions: %w", err)
		}
		check.BadDimensions = tag.RowsAffected()
		var valid bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass($1) AND indisvalid)`,
			fmt.Sprintf("knowledge_embeddings_space_%d", sp.ID)).Scan(&valid); err != nil {
			return result, fmt.Errorf("inspect vector index: %w", err)
		}
		if !valid {
			sp.IndexedAt = nil
			rebuild = append(rebuild, sp)
		}
		rows, err := tx.Query(ctx, `
			SELECT d.title, c.heading_path, c.content, c.embed_key
			  FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
			  JOIN knowledge_embeddings e ON e.embed_key = c.embed_key AND e.space_id = $1
			 ORDER BY random() LIMIT 100`, sp.ID)
		if err != nil {
			return result, fmt.Errorf("sample embedding keys: %w", err)
		}
		for rows.Next() {
			var title, heading, content string
			var key []byte
			if err := rows.Scan(&title, &heading, &content, &key); err != nil {
				rows.Close()
				return result, fmt.Errorf("scan embedding key sample: %w", err)
			}
			if !bytes.Equal(key, embedKey(title, heading, content)) {
				check.KeyMismatches++
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return result, fmt.Errorf("sample embedding keys: %w", err)
		}
		rows.Close()
		raw, err := json.Marshal(check)
		if err != nil {
			return result, fmt.Errorf("encode index maintenance: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_check = $2,
			indexed_at = CASE WHEN $3 THEN NULL ELSE indexed_at END WHERE id = $1`, sp.ID, raw, !valid); err != nil {
			return result, fmt.Errorf("record index maintenance: %w", err)
		}
		result.Collected += check.Collected
		result.BadDimensions += check.BadDimensions
		result.KeyMismatches += check.KeyMismatches
	}
	if actor != "" {
		if err := auth.AuditIn(ctx, tx, actor, "knowledge.index.check", "knowledge index"); err != nil {
			return result, fmt.Errorf("audit index maintenance: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("commit index maintenance: %w", err)
	}
	for _, sp := range rebuild {
		// Concurrent DDL runs after the cleanup and audit transaction has committed.
		if err := m.createVectorIndex(ctx, sp); err != nil {
			return result, fmt.Errorf("rebuild vector index: %w", err)
		}
		result.IndexRebuilt = true
		if _, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces
			SET last_check = jsonb_set(last_check, '{index_rebuilt}', 'true') WHERE id = $1`, sp.ID); err != nil {
			return result, fmt.Errorf("record repaired vector index: %w", err)
		}
	}
	return result, nil
}
