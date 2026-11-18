package knowledge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/jobs"
)

type rechunkArgs struct{}

func (rechunkArgs) Kind() string { return "knowledge.rechunk" }

type rechunkWorker struct{ m *Module }

func (w rechunkWorker) Work(ctx context.Context, _ *jobs.Job[rechunkArgs]) error {
	runCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	for runCtx.Err() == nil {
		found, err := w.m.rechunkDocument(runCtx)
		if err != nil {
			if runCtx.Err() != nil && ctx.Err() == nil {
				break
			}
			return err
		}
		if !found {
			break
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	w.m.wakeIndexer()
	var more bool
	if err := w.m.store.pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM knowledge_documents
		WHERE repo_id IS NOT NULL AND chunker_version < $1)`, chunkerVersion).Scan(&more); err != nil {
		return fmt.Errorf("check remaining repository version updates: %w", err)
	}
	if more {
		return w.m.queue.Insert(ctx, rechunkArgs{}, nil)
	}
	return nil
}

// Repository sync owns the chunks. Only advance the document version here.
func (m *Module) rechunkDocument(ctx context.Context) (bool, error) {
	var id int64
	var sha string
	err := m.store.pool.QueryRow(ctx, `
		SELECT id, sha256 FROM knowledge_documents
		WHERE repo_id IS NOT NULL AND chunker_version < $1 ORDER BY id LIMIT 1`, chunkerVersion).
		Scan(&id, &sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load repository document for version update: %w", err)
	}
	if _, err := m.store.pool.Exec(ctx, `UPDATE knowledge_documents SET chunker_version = $3
		WHERE id = $1 AND sha256 = $2 AND chunker_version < $3`, id, sha, chunkerVersion); err != nil {
		return true, fmt.Errorf("update repository document version: %w", err)
	}
	return true, nil
}
