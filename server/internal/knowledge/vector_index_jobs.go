package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/jobs"
)

const vectorIndexLockKey = int64(0x5069637573566563)

type vectorIndexArgs struct {
	SpaceID int64 `json:"space_id"`
}

func (vectorIndexArgs) Kind() string { return "knowledge.vector_index" }

type vectorIndexWorker struct{ m *Module }

func (vectorIndexWorker) Timeout() time.Duration { return time.Hour }

func (m *Module) queueVectorIndex(ctx context.Context, id int64) error {
	if m.queue == nil {
		return nil
	}
	// Whether one is already waiting is the queue's to say (jobs.UnfinishedArgs), not this module's
	// to read from its table; the check and the insert share a transaction.
	tx, err := m.store.pool.Begin(ctx)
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

// PostgreSQL serializes concurrent builds on one table; failed lock attempts leave worker slots free.
func (m *Module) lockVectorDDL(ctx context.Context) (*pgxpool.Conn, bool, error) {
	conn, err := m.store.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, vectorIndexLockKey).Scan(&locked); err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Hijack().Close(closeCtx)
		return nil, false, err
	}
	if !locked {
		conn.Release()
		return nil, false, nil
	}
	return conn, true, nil
}

func (m *Module) unlockVectorDDL(conn *pgxpool.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var unlocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, vectorIndexLockKey).Scan(&unlocked); err != nil || !unlocked {
		_ = conn.Hijack().Close(ctx)
		return
	}
	conn.Release()
}

func (w vectorIndexWorker) Work(ctx context.Context, job *jobs.Job[vectorIndexArgs]) error {
	id := job.Args.SpaceID
	conn, locked, err := w.m.lockVectorDDL(ctx)
	if err != nil {
		return err
	}
	if !locked {
		return nil
	}
	defer w.m.unlockVectorDDL(conn)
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
	w.m.wakeIndexer()
	return nil
}
