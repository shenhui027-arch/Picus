package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/jobs"
)

const vectorIndexLockKey = int64(0x5069637573566563)

type vectorIndexArgs struct {
	SpaceID int64 `json:"space_id"`
}

func (vectorIndexArgs) Kind() string { return "knowledge.vector_index" }

type vectorIndexWorker struct{ m *Module }

func (vectorIndexWorker) Timeout() time.Duration { return time.Hour }

func (m *Module) queueVectorIndex(ctx context.Context, conn *indexSession, id int64) error {
	if m.queue == nil {
		return nil
	}
	// Whether one is already waiting is the queue's to say (jobs.UnfinishedArgs), not this module's
	// to read from its table; the check and the insert share a transaction.
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	unfinished, err := m.queue.UnfinishedArgs(ctx, tx, (vectorIndexArgs{}).Kind())
	if err != nil {
		return err
	}
	for _, raw := range unfinished {
		var args vectorIndexArgs
		if json.Unmarshal(raw, &args) == nil && args.SpaceID == id {
			return nil
		}
	}
	if err := m.queue.InsertTx(ctx, tx, vectorIndexArgs{SpaceID: id}, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (w vectorIndexWorker) Work(ctx context.Context, job *jobs.Job[vectorIndexArgs]) error {
	id := job.Args.SpaceID
	indexed := false
	defer func() {
		if indexed {
			// The job insert needs the pool slot and may wake another round immediately.
			w.m.wakeIndexer()
		}
	}()
	// A long DDL job and an indexing round must not occupy both slots of a small pool.
	// Larger pools can still build the index while embeddings are being computed.
	if w.m.store.pool.Stat().MaxConns() <= 2 {
		select {
		case w.m.indexSlot <- struct{}{}:
			defer func() { <-w.m.indexSlot }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	conn, err := w.m.store.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	locked, err := tryAdvisoryLock(ctx, conn, vectorIndexLockKey)
	if err != nil || !locked {
		return err
	}
	defer releaseAdvisoryLock(conn, vectorIndexLockKey)
	sp, err := scanSpace(conn.QueryRow(ctx, `SELECT `+spaceColumns+` FROM knowledge_embedding_spaces WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var valid bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_index
		WHERE indexrelid = to_regclass($1) AND indisvalid)`, fmt.Sprintf("knowledge_embeddings_space_%d", id)).Scan(&valid); err != nil {
		return err
	}
	if !valid {
		// An interrupted concurrent build reserves the same name with an unusable index.
		if _, err := conn.Exec(ctx, fmt.Sprintf(`DROP INDEX CONCURRENTLY IF EXISTS knowledge_embeddings_space_%d`, id)); err != nil {
			return fmt.Errorf("drop invalid embedding index: %w", err)
		}
		if _, err := conn.Exec(ctx, vectorIndexSQL(sp)); err != nil {
			return fmt.Errorf("create embedding index: %w", err)
		}
	}
	// The recorded check says the rebuild happened only when this job did build (a new space's
	// first build has no check yet; a valid index found here was not rebuilt).
	if _, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces SET indexed_at = now(),
		last_check = CASE WHEN $2 THEN last_check - 'index_queued'
		  ELSE jsonb_set(last_check - 'index_queued', '{index_rebuilt}', 'true') END WHERE id = $1`, id, valid); err != nil {
		return err
	}
	w.m.searchStatus.Store(nil)
	indexed = true
	return nil
}
