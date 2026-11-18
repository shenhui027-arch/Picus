package knowledge

import (
	"context"
	"time"

	"picus/internal/config"
	"picus/internal/jobs"
	"picus/internal/llm"
)

// EmbeddingSource is the embedding default; *llm.Service is one.
type EmbeddingSource interface {
	Embedding(ctx context.Context) (llm.EmbeddingConfig, error)
	EmbeddingHost(ctx context.Context) (string, error)
	EmbeddingModel(ctx context.Context, id int64, dimensions int) (llm.EmbeddingConfig, error)
	Rerank(ctx context.Context) (llm.RerankConfig, error)
}

type IndexConfig = config.IndexConfig

type indexArgs struct{}

func (indexArgs) Kind() string { return "knowledge.index" }

type indexWorker struct{ m *Module }

func (m *Module) UseEmbeddings(models EmbeddingSource, queue *jobs.Queue, cfg IndexConfig) {
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 20 * time.Second
	}
	if cfg.RoundTimeout <= 0 {
		cfg.RoundTimeout = 45 * time.Second
	}
	m.models, m.queue, m.indexConfig = models, queue, cfg
	m.adaptiveBatch.Store(int64(max(1, cfg.Batch)))
	jobs.AddWorker[indexArgs](queue, indexWorker{m: m})
	jobs.AddWorker[rechunkArgs](queue, rechunkWorker{m: m})
	jobs.AddWorker[maintainArgs](queue, maintainWorker{m: m})
	jobs.AddWorker[vectorIndexArgs](queue, vectorIndexWorker{m: m})
	queue.AddPeriodic(5*time.Minute, indexArgs{})
	queue.AddPeriodic(24*time.Hour, maintainArgs{})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := queue.Insert(ctx, rechunkArgs{}, nil); err != nil {
		m.log.Error("queue repository document version update", "error", err)
	}
	m.wakeIndexer()
}

func (m *Module) WakeIndexer() { m.wakeIndexer() }

func (m *Module) wakeIndexer() {
	if m.queue == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.queue.Insert(ctx, indexArgs{}, nil); err != nil {
		m.log.Error("queue knowledge index", "error", err)
	}
}

func (w indexWorker) Work(ctx context.Context, _ *jobs.Job[indexArgs]) error {
	more, err := w.m.indexRound(ctx)
	if err != nil {
		return err
	}
	spaces, err := w.m.loadSpaces(ctx)
	if err != nil {
		return err
	}
	var paused *time.Time
	for _, sp := range spaces {
		if (sp.State == "active" || sp.State == "building") && sp.PausedUntil != nil && sp.PausedUntil.After(w.m.now()) &&
			(paused == nil || sp.PausedUntil.Before(*paused)) {
			paused = sp.PausedUntil
		}
	}
	if !more && paused == nil {
		return nil
	}
	var at time.Time
	if more {
		w.m.tokenMu.Lock()
		retryAt := w.m.tokenRetryAt
		w.m.tokenMu.Unlock()
		if retryAt.After(w.m.now()) {
			at = retryAt
		}
	} else if paused != nil {
		at = *paused
	}
	return w.m.queue.Insert(ctx, indexArgs{}, &jobs.InsertOpts{ScheduledAt: at})
}
