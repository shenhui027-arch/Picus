package knowledge

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/llm"
)

const indexRoundTimeout = 45 * time.Second

func participates() string {
	return `(d.repo_id IS NULL OR EXISTS (SELECT 1 FROM knowledge_repos r WHERE r.id = d.repo_id AND r.vector_enabled))`
}

type embeddingInput struct {
	key       []byte
	text      string
	tokens    int
	truncated bool
}

type embeddingTokenUsage struct {
	at     time.Time
	tokens int
}

func (m *Module) reserveEmbeddingTokens(tokens int) bool {
	m.tokenMu.Lock()
	defer m.tokenMu.Unlock()
	now := m.now()
	cutoff := now.Add(-time.Minute)
	for len(m.tokenUsage) > 0 && !m.tokenUsage[0].at.After(cutoff) {
		m.tokenUsage = m.tokenUsage[1:]
	}
	used := 0
	for _, usage := range m.tokenUsage {
		used += usage.tokens
	}
	if m.indexConfig.TokensPerMinute > 0 && used+tokens > m.indexConfig.TokensPerMinute {
		m.tokenRetryAt = now.Add(time.Minute)
		if len(m.tokenUsage) > 0 {
			m.tokenRetryAt = m.tokenUsage[0].at.Add(time.Minute)
		}
		return false
	}
	m.tokenRetryAt = time.Time{}
	m.tokenUsage = append(m.tokenUsage, embeddingTokenUsage{at: now, tokens: tokens})
	return true
}

func (m *Module) noteIndexFailure(err error) {
	kind, status := fmt.Sprintf("%T", err), 0
	var failure *llm.EmbedError
	if errors.As(err, &failure) {
		kind, status = failure.Kind.String(), failure.Status
	}
	message := "embedding " + kind
	if status != 0 {
		message += fmt.Sprintf(" (%d)", status)
	}
	now := m.now()
	m.indexFailure.Store(&indexError{Error: message, Count: 1, LastAt: &now})
	m.log.Error("knowledge embedding space creation or probe failed", "kind", kind, "status", status)
}

// indexRound discovers its work from content, so a lost wakeup or a repeated job is harmless.
func (m *Module) indexRound(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, indexRoundTimeout)
	defer cancel()
	if support := m.vector.Load(); support == nil || !support.Available || m.models == nil {
		return false, nil
	}
	cfg, err := m.models.Embedding(ctx)
	if err != nil {
		return false, nil
	}
	conn, locked, err := m.lockIndex(ctx, false)
	if err != nil || !locked {
		return false, err
	}
	defer m.unlockIndex(conn)
	if err := m.reconcileSpaces(ctx, cfg); err != nil {
		m.noteIndexFailure(err)
		var embedErr *llm.EmbedError
		if errors.As(err, &embedErr) {
			return false, nil
		}
		return false, err
	}
	m.indexFailure.Store(nil)
	spaces, err := m.loadSpaces(ctx)
	if err != nil {
		return false, err
	}
	for _, sp := range spaces {
		if (sp.State != "active" && sp.State != "building") || !sameSnapshot(sp, cfg) ||
			(sp.PausedUntil != nil && sp.PausedUntil.After(m.now())) {
			continue
		}
		if sp.CheckedAt == nil || m.now().Sub(*sp.CheckedAt) >= fingerprintEvery {
			matches, err := m.checkFingerprint(ctx, sp, cfg)
			if err != nil {
				m.noteIndexFailure(err)
				var embedErr *llm.EmbedError
				if errors.As(err, &embedErr) {
					return false, nil
				}
				return false, err
			}
			if !matches {
				return true, nil
			}
		}
	}
	var selected *embeddingSpace
	var embedder llm.Embedder
	var fallback llm.Embedder
	for _, state := range []string{"active", "building"} {
		for i := range spaces {
			sp := &spaces[i]
			if sp.State != state || (sp.PausedUntil != nil && sp.PausedUntil.After(m.now())) {
				continue
			}
			spEmbedder, ok := m.embedderFor(ctx, *sp, cfg)
			if !ok {
				continue
			}
			counts, err := m.spaceCounts(ctx, sp.ID)
			if err != nil {
				return false, err
			}
			if counts.Pending > 0 {
				selected, embedder = sp, spEmbedder
				if spEmbedder == cfg.BatchEmbedder {
					fallback = cfg.Embedder
				}
				break
			}
		}
		if selected != nil {
			break
		}
	}
	var sp embeddingSpace
	var inputs []embeddingInput
	if selected != nil {
		sp = *selected
		inputs, err = m.pendingInputs(ctx, sp, m.indexConfig.Batch*m.indexConfig.Concurrency)
		if err != nil {
			return false, err
		}
	}
	var batches [][]embeddingInput
	for len(inputs) > 0 {
		n, tokens := 0, 0
		for n < len(inputs) && n < m.indexConfig.Batch {
			if n > 0 && tokens+inputs[n].tokens > 16000 {
				break
			}
			tokens += inputs[n].tokens
			n++
		}
		batches = append(batches, inputs[:n])
		inputs = inputs[n:]
	}
	var mu sync.Mutex
	stopped := false
	reserve := func(tokens int) bool {
		mu.Lock()
		defer mu.Unlock()
		if stopped || ctx.Err() != nil {
			return false
		}
		if !m.reserveEmbeddingTokens(tokens) {
			stopped = true
			return false
		}
		return true
	}
	for i := 0; i < len(batches) && ctx.Err() == nil; i += m.indexConfig.Concurrency {
		end := min(i+m.indexConfig.Concurrency, len(batches))
		var wg sync.WaitGroup
		var batchErr error
		for _, batch := range batches[i:end] {
			wg.Add(1)
			go func(batch []embeddingInput) {
				defer wg.Done()
				paused, err := m.embedBatch(ctx, sp, embedder, fallback, batch, reserve)
				mu.Lock()
				defer mu.Unlock()
				if paused || err != nil {
					stopped = true
				}
				if err != nil && batchErr == nil {
					batchErr = err
				}
			}(batch)
		}
		wg.Wait()
		if batchErr != nil {
			return false, batchErr
		}
		mu.Lock()
		stop := stopped
		mu.Unlock()
		if stop {
			break
		}
	}
	// A request may consume the last instant of the round; its result still has to be durable.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	spaces, err = m.loadSpaces(finishCtx)
	if err != nil {
		return false, err
	}
	more := false
	for _, current := range spaces {
		if current.State != "active" && current.State != "building" {
			continue
		}
		if _, ok := m.embedderFor(finishCtx, current, cfg); !ok {
			continue
		}
		counts, err := m.spaceCounts(finishCtx, current.ID)
		if err != nil {
			return false, err
		}
		if current.State == "active" && current.ActivatedAt == nil && counts.coverage() == 1 {
			if _, err := m.store.pool.Exec(finishCtx, `UPDATE knowledge_embedding_spaces SET activated_at = now() WHERE id = $1 AND activated_at IS NULL`, current.ID); err != nil {
				return false, err
			}
		}
		if counts.Pending > 0 && (current.PausedUntil == nil || !current.PausedUntil.After(m.now())) {
			more = true
		}
	}
	return more, nil
}

// embedderFor is what fills a space: the current configuration (its batch address when set) for
// a space of the current configuration, or, while a new model builds or after a rollback, the
// active space's own model, so that content imported meanwhile still reaches the space searched.
// A space neither applies to, or whose model is no longer usable, is not filled.
func (m *Module) embedderFor(ctx context.Context, sp embeddingSpace, cfg llm.EmbeddingConfig) (llm.Embedder, bool) {
	if sameSnapshot(sp, cfg) {
		if cfg.BatchEmbedder != nil && m.now().UnixNano() >= m.batchUnavailableUntil.Load() {
			return cfg.BatchEmbedder, true
		}
		return cfg.Embedder, true
	}
	if sp.State != "active" {
		return nil, false
	}
	own, err := m.configForSpace(ctx, sp, cfg)
	if err != nil {
		return nil, false
	}
	return own.Embedder, true
}

func (m *Module) pendingInputs(ctx context.Context, sp embeddingSpace, limit int) ([]embeddingInput, error) {
	rows, err := m.store.pool.Query(ctx, `
		SELECT k.embed_key, input.title, input.heading_path, input.content FROM (
		  SELECT c.embed_key, max(d.imported_at) AS imported_at
		    FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		   WHERE c.embed_key IS NOT NULL AND `+participates()+`
		     AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings e WHERE e.space_id = $1 AND e.embed_key = c.embed_key)
		     AND NOT EXISTS (SELECT 1 FROM knowledge_embedding_failures f WHERE f.space_id = $1 AND f.embed_key = c.embed_key
		                       AND (f.gave_up OR f.next_attempt_at > now()))
		   GROUP BY c.embed_key ORDER BY max(d.imported_at) DESC, c.embed_key LIMIT $2) k
		CROSS JOIN LATERAL (
		  SELECT d.title, c.heading_path, c.content
		    FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		   WHERE c.embed_key = k.embed_key AND `+participates()+`
		   LIMIT 1) input
		ORDER BY k.imported_at DESC, k.embed_key`, sp.ID, limit)
	if err != nil {
		return nil, fmt.Errorf("load pending embeddings: %w", err)
	}
	defer rows.Close()
	var inputs []embeddingInput
	for rows.Next() {
		var input embeddingInput
		var title, heading, content string
		if err := rows.Scan(&input.key, &title, &heading, &content); err != nil {
			return nil, err
		}
		// One unusually large chunk must still fit the limit of an entire request.
		input.text, input.truncated = fitInput(sp.DocumentPrefix+embedInput(title, heading, content), min(sp.MaxInputTokens, 16000))
		input.tokens = estimateTokens(input.text)
		inputs = append(inputs, input)
	}
	return inputs, rows.Err()
}

func (m *Module) embedBatch(ctx context.Context, sp embeddingSpace, embedder, fallback llm.Embedder, inputs []embeddingInput, reserve func(int) bool) (bool, error) {
	if fallback != nil && m.now().UnixNano() < m.batchUnavailableUntil.Load() {
		embedder, fallback = fallback, nil
	}
	texts := make([]string, len(inputs))
	estimated := 0
	for i, input := range inputs {
		texts[i] = input.text
		estimated += input.tokens
	}
	if !reserve(estimated) {
		return false, nil
	}
	// The round's deadline is also each request's remaining budget.
	vectors, tokens, err := embedder.Embed(ctx, texts)
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer recordCancel()
	if ctx.Err() != nil {
		return true, m.recordSpaceError(recordCtx, sp.ID,
			fmt.Sprintf("一批 %d 条在 45 秒内没有算完，请调小 PICUS_KNOWLEDGE_EMBED_BATCH", len(inputs)))
	}
	if errors.Is(err, context.Canceled) {
		return false, nil
	}
	var embedErr *llm.EmbedError
	errors.As(err, &embedErr)
	dimensionMismatch := false
	if embedErr != nil && embedErr.Kind == llm.EmbedUnreachable && fallback != nil {
		m.batchUnavailableUntil.Store(m.now().Add(5 * time.Minute).UnixNano())
		if err := m.recordSpaceError(recordCtx, sp.ID, "批量地址不可用，已改用主地址"); err != nil {
			return true, err
		}
		return m.embedBatch(ctx, sp, fallback, nil, inputs, reserve)
	}
	if err == nil {
		for _, vector := range vectors {
			if len(vector) != sp.Dimensions {
				dimensionMismatch = true
				embedErr = &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "vector dimensions do not match the space"}
				break
			}
			if !normalizeVector(vector) {
				embedErr = &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "vector cannot be normalized"}
				break
			}
		}
	}
	if embedErr != nil {
		embedErr = indexServiceFailure(embedErr)
	}
	if embedErr != nil && embedErr.Kind == llm.EmbedRejected && len(inputs) > 1 {
		mid := len(inputs) / 2
		paused, err := m.embedBatch(ctx, sp, embedder, fallback, inputs[:mid], reserve)
		if paused || err != nil {
			return paused, err
		}
		return m.embedBatch(ctx, sp, embedder, fallback, inputs[mid:], reserve)
	}
	if embedErr != nil {
		if embedErr.Kind == llm.EmbedUnreachable || embedErr.Kind == llm.EmbedRateLimited {
			return true, m.recordSpaceFailure(recordCtx, sp.ID, embedErr, dimensionMismatch)
		}
		return false, m.recordInputFailures(recordCtx, sp.ID, inputs, embedErr, dimensionMismatch)
	}
	return false, m.saveEmbeddings(recordCtx, sp.ID, inputs, vectors, tokens)
}

func indexServiceFailure(failure *llm.EmbedError) *llm.EmbedError {
	if failure.Kind == llm.EmbedRejected {
		switch failure.Status {
		case 401, 403, 404, 405, 407:
		default:
			if failure.Status < 300 || failure.Status >= 400 {
				return failure
			}
		}
		copy := *failure
		copy.Kind = llm.EmbedUnreachable
		return &copy
	}
	return failure
}

func (m *Module) recordSpaceError(ctx context.Context, spaceID int64, message string) error {
	_, err := m.store.pool.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_error = $2, last_error_at = now() WHERE id = $1`, spaceID, message)
	return err
}

func (m *Module) saveEmbeddings(ctx context.Context, spaceID int64, inputs []embeddingInput, vectors [][]float32, tokens int) error {
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	batch := &pgx.Batch{}
	keys := make([][]byte, len(inputs))
	for i, input := range inputs {
		keys[i] = input.key
		batch.Queue(`INSERT INTO knowledge_embeddings (space_id, embed_key, embedding, truncated)
			VALUES ($1, $2, $3::real[], $4) ON CONFLICT DO NOTHING`, spaceID, input.key, vectors[i], input.truncated)
	}
	results := tx.SendBatch(ctx, batch)
	if err := results.Close(); err != nil {
		return fmt.Errorf("save embeddings: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_embedding_failures WHERE space_id = $1 AND embed_key = ANY($2::bytea[])`, spaceID, keys); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET requests = requests + 1, embedded_tokens = embedded_tokens + $2,
		checked_at = CASE WHEN unreachable_since IS NOT NULL THEN NULL ELSE checked_at END,
		paused_until = CASE WHEN unreachable_since IS NOT NULL THEN NULL ELSE paused_until END, unreachable_since = NULL
		WHERE id = $1`, spaceID, tokens); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (m *Module) recordInputFailures(ctx context.Context, spaceID int64, inputs []embeddingInput, failure *llm.EmbedError, dimensionMismatch bool) error {
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	batch := &pgx.Batch{}
	for _, input := range inputs {
		batch.Queue(`INSERT INTO knowledge_embedding_failures (space_id, embed_key, attempts, last_error, next_attempt_at, gave_up)
			VALUES ($1, $2, 1, $3, now() + interval '30 seconds', false)
			ON CONFLICT (space_id, embed_key) DO UPDATE SET
			  attempts = knowledge_embedding_failures.attempts + 1,
			  last_error = EXCLUDED.last_error,
			  next_attempt_at = now() + LEAST(interval '30 minutes', interval '30 seconds' * power(2, LEAST(knowledge_embedding_failures.attempts, 6))),
			  gave_up = knowledge_embedding_failures.attempts + 1 >= 5`, spaceID, input.key, failure.Error())
	}
	results := tx.SendBatch(ctx, batch)
	if err := results.Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_error = $2, last_error_at = now(),
		checked_at = CASE WHEN $3 THEN NULL ELSE checked_at END WHERE id = $1`, spaceID, failure.Error(), dimensionMismatch); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (m *Module) recordSpaceFailure(ctx context.Context, spaceID int64, failure *llm.EmbedError, dimensionMismatch bool) error {
	pause := time.Duration(0)
	if failure.Kind == llm.EmbedUnreachable {
		pause = 5 * time.Minute
	} else if failure.Kind == llm.EmbedRateLimited {
		pause = failure.RetryAfter
		if pause <= 0 {
			pause = time.Minute
		}
	}
	_, err := m.store.pool.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_error = $2, last_error_at = now(),
		paused_until = CASE WHEN $3::double precision > 0 THEN now() + make_interval(secs => $3) ELSE paused_until END,
		unreachable_since = CASE WHEN $4 THEN COALESCE(unreachable_since, now()) WHEN $5 THEN NULL ELSE unreachable_since END,
		checked_at = CASE WHEN $6 THEN NULL ELSE checked_at END WHERE id = $1`,
		spaceID, failure.Error(), pause.Seconds(), failure.Kind == llm.EmbedUnreachable, failure.Kind == llm.EmbedRateLimited, dimensionMismatch)
	return err
}
