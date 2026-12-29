package knowledge

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/config"
	"picus/internal/jobs"
	"picus/internal/llm"
)

func smallIndexPool(t *testing.T, size int32) *Module {
	t.Helper()
	base := testDatabase.Pool(t)
	cfg := base.Config()
	cfg.MaxConns, cfg.MinConns, cfg.MinIdleConns = size, 0, 0
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	clearIndex := func() {
		if _, err := base.Exec(context.Background(), `TRUNCATE knowledge_embedding_spaces, knowledge_documents, jobs, audit_log CASCADE`); err != nil {
			t.Fatal(err)
		}
	}
	clearIndex()
	t.Cleanup(clearIndex)
	t.Cleanup(pool.Close)
	m := New(pool, nil, config.Defaults(), discardLog())
	m.queue = jobs.New(pool, discardLog())
	return m
}

func TestIndexSingleConnection(t *testing.T) {
	m := smallIndexPool(t, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pool := m.store.pool
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO knowledge_embedding_spaces
		(provider_host, model, dimensions, max_input_tokens, input_version, fingerprint, state)
		VALUES ('test', 'local', 2, 512, 1, '{1,0}', 'active') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO knowledge_embedding_failures
		(space_id, embed_key, attempts, last_error, next_attempt_at, gave_up)
		VALUES ($1, 'abandoned', 5, 'failed', now(), true), ($1, 'later', 1, 'wait', now(), false)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO knowledge_embeddings (space_id, embed_key, embedding)
		VALUES ($1, 'orphan', '{0,1}')`, id); err != nil {
		t.Fatal(err)
	}

	// A rejected retry rolls back and must leave both the pool slot and lock usable.
	missing := id + 1
	var problem *userError
	if err := m.retryIndex(ctx, "admin", &missing); !errors.As(err, &problem) || problem.code != "knowledge.index_not_ready" {
		t.Fatalf("missing space: %v", err)
	}
	if err := m.retryIndex(ctx, "admin", &id); err != nil {
		t.Fatal(err)
	}
	var abandoned, remaining, audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE gave_up), count(*),
		(SELECT count(*) FROM audit_log WHERE action = 'knowledge.index.retry') FROM knowledge_embedding_failures`).
		Scan(&abandoned, &remaining, &audits); err != nil || abandoned != 0 || remaining != 1 || audits != 1 {
		t.Fatalf("retry: abandoned=%d remaining=%d audits=%d err=%v", abandoned, remaining, audits, err)
	}
	check, err := m.maintainWithActor(ctx, "admin")
	if err != nil || check.Collected != 1 || !check.IndexQueued || check.Incomplete {
		t.Fatalf("manual maintenance: %+v, %v", check, err)
	}
	if _, err := m.maintain(ctx); err != nil {
		t.Fatal(err)
	}
	var recorded bool
	var repairs int
	if err := pool.QueryRow(ctx, `SELECT (last_check->>'index_queued')::boolean,
		(SELECT count(*) FROM jobs WHERE kind = 'knowledge.vector_index'),
		(SELECT count(*) FROM audit_log WHERE action = 'knowledge.index.check')
		FROM knowledge_embedding_spaces WHERE id = $1`, id).Scan(&recorded, &repairs, &audits); err != nil || !recorded || repairs != 1 || audits != 1 {
		t.Fatalf("maintenance: recorded=%v repairs=%d audits=%d err=%v", recorded, repairs, audits, err)
	}

	// The production model source and the nested DDL lock also use this session.
	m.models = llm.New(pool, nil, nil, discardLog())
	conn, _, err := m.lockIndex(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer m.unlockIndex(conn)
	dimensions := 2
	if _, err := m.embeddingConfig(ctx, conn, -1, &dimensions); !errors.Is(err, llm.ErrNoModel) {
		t.Fatalf("missing model: %v", err)
	}
	if err := conn.deleteSpace(ctx, id); err != nil {
		t.Fatal(err)
	}
	if spaces, err := loadSpaces(ctx, conn); err != nil || len(spaces) != 0 {
		t.Fatalf("after removal: %d spaces, %v", len(spaces), err)
	}
}

func TestIndexWaitersLeavePageReads(t *testing.T) {
	m := smallIndexPool(t, 2)
	// A second module shares the pool and contends at PostgreSQL, outside the first module's gate.
	other := New(m.store.pool, nil, config.Defaults(), discardLog())
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	holder, _, err := m.lockIndex(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if holder != nil {
			m.unlockIndex(holder)
		}
	}()
	if conn, locked, err := other.lockIndex(ctx, false); err != nil || locked {
		if locked {
			other.unlockIndex(conn)
		}
		t.Fatalf("background lock: locked=%v err=%v", locked, err)
	}
	const waiters = 7
	started := make(chan struct{}, waiters)
	done := make(chan error, waiters)
	for i := range waiters - 1 {
		module := []*Module{m, other}[i%2]
		go func() {
			started <- struct{}{}
			done <- module.retryIndex(ctx, "admin", nil)
		}()
	}
	go func() {
		started <- struct{}{}
		done <- (vectorIndexWorker{m: m}).Work(ctx, &jobs.Job[vectorIndexArgs]{Args: vectorIndexArgs{SpaceID: -1}})
	}()
	for range waiters {
		<-started
	}
	readCtx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	for range 2 {
		if _, err := m.indexStatus(readCtx); err != nil {
			t.Fatalf("page read while retries waited: %v", err)
		}
	}
	select {
	case err := <-done:
		t.Fatalf("writer passed the held lock: %v", err)
	default:
	}
	m.unlockIndex(holder)
	holder = nil
	for range waiters {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// The three one-input requests must overlap. Each successful answer writes a full
// transaction before the next one may use the same PostgreSQL connection.
type concurrentIndexEmbedder struct {
	calls atomic.Int32
	ready chan struct{}
}

func (e *concurrentIndexEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, int, error) {
	if len(texts) == 1 {
		if e.calls.Add(1) == 3 {
			close(e.ready)
		}
		select {
		case <-e.ready:
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
	return (&countingEmbedder{}).Embed(ctx, texts)
}

func TestIndexConcurrentBatchesOnOneConnection(t *testing.T) {
	m := smallIndexPool(t, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	// Exercise storage and queueing only. No HNSW job or external service runs in this test.
	m.vector.Store(&vectorSupport{Available: true})
	embedder := &concurrentIndexEmbedder{ready: make(chan struct{})}
	models := &fakeModels{cfg: llm.EmbeddingConfig{ModelID: 1, Model: "local", Host: "test", MaxInputTokens: 512, Embedder: embedder}}
	m.UseEmbeddings(models, m.queue, IndexConfig{Concurrency: 3, Batch: 1, RequestTimeout: 2 * time.Second, RoundTimeout: 12 * time.Second})
	if _, _, err := m.store.save(ctx, newDocument{
		title: "Index", docType: "runbook", format: "markdown", path: "parallel.md", body: "one two three",
		original: []byte("one two three"), sha256: strings.Repeat("c", 64), updatedAt: time.Now(), importedBy: "admin",
		chunks: []chunk{{content: "one"}, {content: "two"}, {content: "three"}},
	}); err != nil {
		t.Fatal(err)
	}
	if more, err := m.indexRound(ctx); err != nil || more {
		t.Fatalf("index round: more=%v err=%v", more, err)
	}
	status, err := m.indexStatus(ctx)
	if err != nil || len(status.Spaces) != 1 || status.Spaces[0].Counts.Indexed != 3 ||
		status.Spaces[0].Requests != 3 || status.Spaces[0].ActivatedAt == nil || embedder.calls.Load() != 3 {
		t.Fatalf("indexed spaces: %+v, requests=%d err=%v", status.Spaces, embedder.calls.Load(), err)
	}
}
