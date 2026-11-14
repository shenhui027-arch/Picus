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
}

type IndexConfig = config.IndexConfig

type indexArgs struct{}

func (indexArgs) Kind() string { return "knowledge.index" }

type indexWorker struct{ m *Module }

func (m *Module) UseEmbeddings(models EmbeddingSource, queue *jobs.Queue, cfg IndexConfig) {
	m.models, m.queue, m.indexConfig = models, queue, cfg
	jobs.AddWorker[indexArgs](queue, indexWorker{m: m})
	jobs.AddWorker[rechunkArgs](queue, rechunkWorker{m: m})
	jobs.AddWorker[maintainArgs](queue, maintainWorker{m: m})
	queue.AddPeriodic(5*time.Minute, indexArgs{})
	queue.AddPeriodic(24*time.Hour, maintainArgs{})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := queue.Insert(ctx, rechunkArgs{}, nil); err != nil {
		m.log.Error("queue knowledge rechunk", "error", err)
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
	started := time.Now()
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
		if (sp.State == "active" || sp.State == "building") && sp.PausedUntil != nil && sp.PausedUntil.After(time.Now()) &&
			(paused == nil || sp.PausedUntil.Before(*paused)) {
			paused = sp.PausedUntil
		}
	}
	if !more && paused == nil {
		return nil
	}
	var at time.Time
	if !more && paused != nil {
		at = *paused
	}
	// Without a delay, immediately queuing another round would bypass the per-minute budget.
	if w.m.indexConfig.TokensPerMinute > 0 && at.Before(started.Add(time.Minute)) {
		at = started.Add(time.Minute)
	}
	return w.m.queue.Insert(ctx, indexArgs{}, &jobs.InsertOpts{ScheduledAt: at})
}
