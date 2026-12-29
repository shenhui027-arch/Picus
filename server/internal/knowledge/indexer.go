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

type embeddingInput struct {
	key     []byte
	text    string
	tokens  int
	timeout time.Duration
}

type embeddingTokenUsage struct {
	at     time.Time
	tokens int
}

func (m *Module) embeddingBatchSize() int {
	for {
		size := m.adaptiveBatch.Load()
		if size > 0 {
			return int(size)
		}
		configured := int64(max(1, m.indexConfig.Batch))
		if m.adaptiveBatch.CompareAndSwap(size, configured) {
			return int(configured)
		}
	}
}

func (m *Module) resizeEmbeddingBatch(grow bool) int {
	for {
		size := m.embeddingBatchSize()
		next := max(1, size/2)
		if grow {
			next = min(max(1, m.indexConfig.Batch), size*2)
		}
		if m.adaptiveBatch.CompareAndSwap(int64(size), int64(next)) {
			return next
		}
	}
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
	code, params := parseSpaceError(message)
	if code == "" || code == "embedding_failed" {
		code, params = "input_failed", nil
	}
	now := m.now()
	m.indexFailure.Store(&indexError{
		Error: message, ErrorCode: "knowledge.index_" + code, ErrorParams: params, Count: 1, LastAt: &now,
	})
	m.log.Error("knowledge embedding space creation or probe failed", "kind", kind, "status", status)
}

// indexRound discovers its work from content, so a lost wakeup or a repeated job is harmless.
func (m *Module) indexRound(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, m.indexConfig.RoundTimeout)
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
	if err := m.reconcileSpaces(ctx, conn, cfg); err != nil {
		m.noteIndexFailure(err)
		var embedErr *llm.EmbedError
		if errors.As(err, &embedErr) {
			return false, nil
		}
		return false, err
	}
	m.indexFailure.Store(nil)
	spaces, err := loadSpaces(ctx, conn)
	if err != nil {
		return false, err
	}
	for _, sp := range spaces {
		if (sp.State != "active" && sp.State != "building") ||
			(sp.State == "building" && (!sameSnapshot(sp, cfg) || !sameProvider(sp, cfg))) ||
			(sp.PausedUntil != nil && sp.PausedUntil.After(m.now())) {
			continue
		}
		spaceCfg, err := m.configForSpace(ctx, conn, sp, cfg)
		if err != nil {
			continue
		}
		if sp.CheckedAt == nil || m.now().Sub(*sp.CheckedAt) >= fingerprintEvery {
			_, err := m.checkFingerprint(ctx, conn, sp, spaceCfg)
			if err != nil {
				m.noteIndexFailure(err)
				var embedErr *llm.EmbedError
				if errors.As(err, &embedErr) {
					return false, nil
				}
				return false, err
			}
		}
		// Quarantine expiry must retry batch verification even when no inputs are pending.
		if err := m.checkBatchFingerprint(ctx, conn, sp, spaceCfg, false); err != nil {
			return false, err
		}
	}
	// Probes can change a space's mismatch or pause marker before any new vectors are written.
	spaces, err = loadSpaces(ctx, conn)
	if err != nil {
		return false, err
	}
	var selected *embeddingSpace
	var embedder llm.Embedder
	var fallback llm.Embedder
	batchHost := "" // of the batch address in use, when there is one
	for _, state := range []string{"active", "building"} {
		for i := range spaces {
			sp := &spaces[i]
			if sp.State != state || (sp.PausedUntil != nil && sp.PausedUntil.After(m.now())) {
				continue
			}
			spEmbedder, ok := m.embedderFor(ctx, conn, *sp, cfg)
			if !ok {
				continue
			}
			counts, err := indexSourceCounts(ctx, conn, sp.ID, "")
			if err != nil {
				return false, err
			}
			if counts.work() {
				selected, embedder = sp, spEmbedder
				if spEmbedder == cfg.BatchEmbedder {
					fallback, batchHost = cfg.Embedder, cfg.BatchHost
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
	batchSize := m.embeddingBatchSize()
	if selected != nil {
		sp = *selected
		inputs, err = m.pendingInputs(ctx, conn, sp, batchSize*m.indexConfig.Concurrency)
		if err != nil {
			return false, err
		}
	}
	var batches [][]embeddingInput
	batchTokens := 16000
	if quota := m.indexConfig.TokensPerMinute; quota > 0 {
		batchTokens = min(batchTokens, quota)
	}
	for len(inputs) > 0 {
		n, tokens := 1, inputs[0].tokens
		for inputs[0].timeout == 0 && n < len(inputs) && n < batchSize {
			if inputs[n].timeout > 0 || tokens+inputs[n].tokens > batchTokens {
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
				paused, err := m.embedBatch(ctx, conn, sp, embedder, fallback, batchHost, batch, reserve)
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
	spaces, err = loadSpaces(finishCtx, conn)
	if err != nil {
		return false, err
	}
	more := false
	for _, current := range spaces {
		if current.State != "active" && current.State != "building" {
			continue
		}
		if _, ok := m.embedderFor(finishCtx, conn, current, cfg); !ok {
			continue
		}
		counts, err := indexSourceCounts(finishCtx, conn, current.ID, "")
		if err != nil {
			return false, err
		}
		if current.State == "active" && current.ActivatedAt == nil && counts.settled() {
			if _, err := conn.Exec(finishCtx, `UPDATE knowledge_embedding_spaces SET activated_at = now() WHERE id = $1 AND activated_at IS NULL`, current.ID); err != nil {
				return false, err
			}
		}
		if counts.work() && (current.PausedUntil == nil || !current.PausedUntil.After(m.now())) {
			more = true
		}
	}
	return more, nil
}

// embedderFor is what fills a space: the current configuration (its batch address when set) for
// a space of the current configuration, or, while a new model builds or after a rollback, the
// active space's own model, so that content imported meanwhile still reaches the space searched.
// A space neither applies to, or whose model is no longer usable, is not filled.
func (m *Module) embedderFor(ctx context.Context, conn *indexSession, sp embeddingSpace, cfg llm.EmbeddingConfig) (llm.Embedder, bool) {
	if (sp.State != "active" && sp.State != "building") || sp.FingerprintMismatchAt != nil {
		return nil, false
	}
	if sameSnapshot(sp, cfg) && sameProvider(sp, cfg) {
		if cfg.BatchEmbedder != nil && m.now().UnixNano() >= m.batchUnavailableUntil.Load(cfg.BatchHost) {
			return cfg.BatchEmbedder, true
		}
		return cfg.Embedder, true
	}
	if sp.State != "active" {
		return nil, false
	}
	own, err := m.configForSpace(ctx, conn, sp, cfg)
	if err != nil {
		return nil, false
	}
	return own.Embedder, true
}

func (m *Module) pendingInputs(ctx context.Context, conn *indexSession, sp embeddingSpace, limit int) ([]embeddingInput, error) {
	rows, err := conn.Query(ctx, `
		SELECT k.embed_key, input.title, input.heading_path, input.content, slow.last_error FROM (
		  SELECT c.embed_key, max(d.imported_at) AS imported_at
		    FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		   WHERE c.embed_key IS NOT NULL
		     AND NOT EXISTS (SELECT 1 FROM knowledge_embeddings e WHERE e.space_id = $1 AND e.embed_key = c.embed_key)
		     AND NOT EXISTS (SELECT 1 FROM knowledge_embedding_failures f WHERE f.space_id = $1 AND f.embed_key = c.embed_key
		                       AND ((f.gave_up AND NOT f.slow) OR f.next_attempt_at > now()))
		   GROUP BY c.embed_key ORDER BY max(d.imported_at) DESC, c.embed_key LIMIT $2) k
		CROSS JOIN LATERAL (
		  SELECT d.title, c.heading_path, c.content
		    FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		   WHERE c.embed_key = k.embed_key
		   LIMIT 1) input
		LEFT JOIN knowledge_embedding_failures slow ON slow.space_id = $1 AND slow.embed_key = k.embed_key AND slow.slow
		ORDER BY k.imported_at DESC, k.embed_key`, sp.ID, limit)
	if err != nil {
		return nil, fmt.Errorf("load pending embeddings: %w", err)
	}
	defer rows.Close()
	var inputs []embeddingInput
	var tooLong, overQuota []embeddingInput
	quota := m.indexConfig.TokensPerMinute
	for rows.Next() {
		var input embeddingInput
		var title, heading, content string
		var slowError *string
		if err := rows.Scan(&input.key, &title, &heading, &content, &slowError); err != nil {
			return nil, err
		}
		input.text = sp.DocumentPrefix + embedInput(title, heading, content)
		input.tokens = estimateTokens(input.text)
		if tokenUpperBound(input.text) > sp.MaxInputTokens {
			tooLong = append(tooLong, input)
			continue
		}
		if quota > 0 && input.tokens > quota {
			overQuota = append(overQuota, input)
			continue
		}
		if slowError != nil {
			// The slow record already contains the previous timeout and is cleared on success.
			var seconds float64
			if _, err := fmt.Sscanf(*slowError, "嵌入服务处理这一段超过 %g 秒", &seconds); err == nil {
				input.timeout = min(2*time.Duration(seconds*float64(time.Second)),
					2*m.indexConfig.RequestTimeout, m.indexConfig.RoundTimeout-5*time.Second)
			}
		}
		inputs = append(inputs, input)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(tooLong) == 0 && len(overQuota) == 0 {
		return inputs, nil
	}
	// Finish reading before persisting failures on the same session.
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if len(tooLong) > 0 {
		if err := conn.recordTooLongInputs(recordCtx, sp, tooLong); err != nil {
			return nil, err
		}
	}
	if len(overQuota) > 0 {
		failure := &llm.EmbedError{Kind: llm.EmbedRejected, Detail: fmt.Sprintf("单段估算 token 数超过每分钟额度 %d token，请调高额度后重试", quota)}
		if err := conn.recordInputFailures(recordCtx, sp.ID, overQuota, failure, false, true); err != nil {
			return nil, err
		}
	}
	return inputs, nil
}

func (m *Module) embedBatch(ctx context.Context, conn *indexSession, sp embeddingSpace, embedder, fallback llm.Embedder, batchHost string, inputs []embeddingInput, reserve func(int) bool) (bool, error) {
	if ctx.Err() != nil {
		return true, nil
	}
	timeout := m.indexConfig.RequestTimeout
	slowRetried := len(inputs) == 1 && inputs[0].timeout > timeout
	if slowRetried {
		timeout = inputs[0].timeout
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < max(m.indexConfig.RequestTimeout+5*time.Second, timeout) {
		// Late batches must keep their own timeout, rather than blaming the content for round overhead.
		return true, nil
	}
	if fallback != nil && m.now().UnixNano() < m.batchUnavailableUntil.Load(batchHost) {
		embedder, fallback = fallback, nil
	}
	texts := make([]string, len(inputs))
	estimated := 0
	for i, input := range inputs {
		texts[i] = input.text
		estimated += input.tokens
	}
	var embedErr *llm.EmbedError
	var triedTimeout time.Duration
	dimensionMismatch := false
	slow := false
	for retries := 0; ; retries++ {
		if !reserve(estimated) {
			if embedErr == nil {
				return false, nil
			}
			break
		}
		slow = false
		triedTimeout = timeout
		started := time.Now()
		requestCtx, requestCancel := context.WithTimeout(ctx, timeout)
		vectors, tokens, err := embedder.Embed(requestCtx, texts)
		requestCancel()
		elapsed := time.Since(started)
		embedErr = nil
		errors.As(err, &embedErr)
		if err == nil {
			if len(vectors) != len(inputs) {
				embedErr = &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "嵌入服务返回的向量数量与输入不一致"}
			} else {
				embedErr, dimensionMismatch = validateEmbeddingResult(vectors, sp.Dimensions)
			}
			if embedErr == nil {
				// A usable answer must survive even if the round expired while it arrived.
				recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if err := conn.saveEmbeddings(recordCtx, sp.ID, inputs, vectors, tokens, fallback != nil); err != nil {
					return false, err
				}
				if elapsed < 15*time.Second {
					m.resizeEmbeddingBatch(true)
				}
				return false, nil
			}
		}
		if ctx.Err() != nil {
			return true, nil
		}
		if errors.Is(err, context.Canceled) {
			return false, nil
		}
		if embedErr == nil {
			// Embedders promise *EmbedError; anything else is treated as the service failing.
			embedErr = &llm.EmbedError{Kind: llm.EmbedServer, Detail: "嵌入请求失败"}
		}
		embedErr = indexServiceFailure(embedErr)
		healthy := false
		if !dimensionMismatch && (embedErr.Kind == llm.EmbedServer || embedErr.Kind == llm.EmbedMalformed || embedErr.Kind == llm.EmbedTimeout) {
			// A short known-good input separates an unavailable service from a bad content batch.
			probeCtx, cancel := context.WithTimeout(ctx, m.indexConfig.RequestTimeout)
			probeVectors, _, probeErr := embedder.Embed(probeCtx, llm.ProbeTexts[:1])
			cancel()
			if roundErr := ctx.Err(); roundErr != nil {
				if roundErr == context.DeadlineExceeded && triedTimeout > m.indexConfig.RequestTimeout && embedErr.Kind == llm.EmbedTimeout {
					slow = true
					break
				}
				return true, nil
			}
			var probeFailure *llm.EmbedError
			if probeErr == nil {
				if len(probeVectors) != 1 {
					probeFailure = &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "嵌入服务返回的探测向量数量不正确"}
				} else {
					probeFailure, dimensionMismatch = validateEmbeddingResult(probeVectors, sp.Dimensions)
				}
			}
			if dimensionMismatch {
				embedErr = probeFailure
			} else if probeErr != nil || probeFailure != nil {
				failure := *embedErr
				failure.Kind = llm.EmbedUnreachable
				// Keep the primary fallback available when only the batch host failed its probe.
				embedErr = &failure
			} else {
				healthy = true
				if len(inputs) > 1 {
					m.resizeEmbeddingBatch(false)
				}
			}
		}
		if !healthy || len(inputs) != 1 {
			break
		}
		nextTimeout := m.indexConfig.RequestTimeout
		if embedErr.Kind == llm.EmbedTimeout {
			slow = true
			if slowRetried || retries >= 2 {
				break
			}
			nextTimeout *= 2
		} else {
			slow = false
			if retries >= 2 {
				break
			}
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < nextTimeout+5*time.Second {
			break
		}
		if slow {
			slowRetried = true
		}
		timeout = nextTimeout
	}
	if slow {
		embedErr = &llm.EmbedError{Kind: llm.EmbedTimeout, Detail: fmt.Sprintf("嵌入服务处理这一段超过 %g 秒，服务过慢（不是内容问题），稍后自动重试", triedTimeout.Seconds())}
	}
	recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer recordCancel()
	if dimensionMismatch {
		return true, conn.recordSpaceFailure(recordCtx, sp.ID, embedErr, true)
	}
	if embedErr.Kind == llm.EmbedUnreachable && fallback != nil {
		m.batchUnavailableUntil.Store(batchHost, m.now().Add(5*time.Minute).UnixNano())
		if err := conn.recordSpaceError(recordCtx, sp.ID, spaceErrBatchFallback); err != nil {
			return true, err
		}
		// These tokens were already counted against the budget for the batch address.
		counted := false
		again := func(tokens int) bool {
			if !counted {
				counted = true
				return true
			}
			return reserve(tokens)
		}
		return m.embedBatch(ctx, conn, sp, fallback, nil, batchHost, inputs, again)
	}
	if embedErr.Kind == llm.EmbedUnreachable || embedErr.Kind == llm.EmbedRateLimited {
		return true, conn.recordSpaceFailure(recordCtx, sp.ID, embedErr, false)
	}
	if len(inputs) > 1 {
		mid := len(inputs) / 2
		paused, err := m.embedBatch(ctx, conn, sp, embedder, fallback, batchHost, inputs[:mid], reserve)
		if paused || err != nil {
			return paused, err
		}
		return m.embedBatch(ctx, conn, sp, embedder, fallback, batchHost, inputs[mid:], reserve)
	}
	return ctx.Err() != nil, conn.recordInputFailures(recordCtx, sp.ID, inputs, embedErr, slow, false)
}

func validateEmbeddingResult(vectors [][]float32, dimensions int) (*llm.EmbedError, bool) {
	for _, vector := range vectors {
		if len(vector) != dimensions {
			return &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "嵌入服务返回的向量维度与索引空间不一致"}, true
		}
		if !normalizeVector(vector) {
			return &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "嵌入服务返回了无效向量"}, false
		}
	}
	return nil, false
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

func (conn *indexSession) recordSpaceError(ctx context.Context, spaceID int64, message string) error {
	conn.writes.Lock()
	defer conn.writes.Unlock()
	// Cleanup must remain resumable while primary-address indexing reports other errors.
	_, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_error = $2, last_error_at = now()
		WHERE id = $1 AND last_error <> $3`, spaceID, message, batchCleanupPendingMessage)
	return err
}

func (conn *indexSession) saveEmbeddings(ctx context.Context, spaceID int64, inputs []embeddingInput, vectors [][]float32, tokens int, viaBatch bool) error {
	conn.writes.Lock()
	defer conn.writes.Unlock()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	batch := &pgx.Batch{}
	keys := make([][]byte, len(inputs))
	for i, input := range inputs {
		keys[i] = input.key
		batch.Queue(`INSERT INTO knowledge_embeddings (space_id, embed_key, embedding, via_batch)
			SELECT $1, $2, $3::real[], $4
			 WHERE EXISTS (SELECT 1 FROM knowledge_chunks WHERE embed_key = $2)
			ON CONFLICT DO NOTHING`, spaceID, input.key, vectors[i], viaBatch)
	}
	results := tx.SendBatch(ctx, batch)
	if err := results.Close(); err != nil {
		return fmt.Errorf("save embeddings: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_embedding_failures WHERE space_id = $1 AND embed_key = ANY($2::bytea[])`, spaceID, keys); err != nil {
		return err
	}
	// A batch written means the service answers: its earlier trouble ("embedding ...", the text of an
	// llm.EmbedError) is no longer the space's state. Notices in other words (an inconsistent batch
	// address, a pending cleanup) stay; chunks still failing keep their own records. A rate limit
	// still in force stays, pause and message both: a batch sent before the 429 may land after it,
	// and must not send every worker back to a service that asked to wait. Only the pause of an
	// unreachable service ends here, since it has answered.
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET requests = requests + 1, embedded_tokens = embedded_tokens + $2,
		checked_at = CASE WHEN unreachable_since IS NOT NULL THEN NULL ELSE checked_at END,
		last_error_at = CASE WHEN last_error LIKE 'embedding %' AND NOT (last_error LIKE 'embedding rate_limited%' AND paused_until IS NOT NULL AND paused_until > now())
			THEN NULL ELSE last_error_at END,
		last_error = CASE WHEN last_error LIKE 'embedding %' AND NOT (last_error LIKE 'embedding rate_limited%' AND paused_until IS NOT NULL AND paused_until > now())
			THEN '' ELSE last_error END,
		paused_until = CASE WHEN unreachable_since IS NOT NULL THEN NULL ELSE paused_until END, unreachable_since = NULL
		WHERE id = $1`, spaceID, tokens); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (conn *indexSession) recordInputFailures(ctx context.Context, spaceID int64, inputs []embeddingInput, failure *llm.EmbedError, slow, gaveUp bool) error {
	conn.writes.Lock()
	defer conn.writes.Unlock()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// pendingInputs reads the actual timeout back from the slow diagnostic. Other
	// failures keep the embedding kind, status and detail in the EmbedError format.
	message := failure.Detail
	if !slow {
		message = failure.Error()
	}
	batch := &pgx.Batch{}
	for _, input := range inputs {
		batch.Queue(`INSERT INTO knowledge_embedding_failures (space_id, embed_key, attempts, content_attempts, last_error, next_attempt_at, gave_up, slow)
			VALUES ($1, $2, 1, CASE WHEN $4 OR $5 THEN 0 ELSE 1 END, $3, now() + interval '30 seconds', $5, $4)
			ON CONFLICT (space_id, embed_key) DO UPDATE SET
			  attempts = knowledge_embedding_failures.attempts + 1,
			  content_attempts = knowledge_embedding_failures.content_attempts + EXCLUDED.content_attempts,
			  last_error = EXCLUDED.last_error,
			  slow = EXCLUDED.slow,
			  next_attempt_at = now() + LEAST(interval '30 minutes', interval '30 seconds' * power(2, LEAST(knowledge_embedding_failures.attempts, 6))),
			  gave_up = EXCLUDED.gave_up OR NOT EXCLUDED.slow AND knowledge_embedding_failures.content_attempts + EXCLUDED.content_attempts >= 5`,
			spaceID, input.key, message, slow, gaveUp)
	}
	results := tx.SendBatch(ctx, batch)
	if err := results.Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_error = $2, last_error_at = now()
		WHERE id = $1 AND last_error <> $3`, spaceID, message, batchCleanupPendingMessage); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (conn *indexSession) recordTooLongInputs(ctx context.Context, sp embeddingSpace, inputs []embeddingInput) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	batch := &pgx.Batch{}
	message := spaceError(spaceErrInputTooLong, map[string]any{"limit": sp.MaxInputTokens})
	for _, input := range inputs {
		batch.Queue(`INSERT INTO knowledge_embedding_failures (space_id, embed_key, attempts, last_error, next_attempt_at, gave_up, too_long)
			VALUES ($1, $2, 1, $3, now(), true, true)
			ON CONFLICT (space_id, embed_key) DO UPDATE SET last_error = EXCLUDED.last_error,
			  next_attempt_at = now(), gave_up = true, too_long = true, slow = false`, sp.ID, input.key, message)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET last_error = $2, last_error_at = now()
		WHERE id = $1 AND last_error <> $3`, sp.ID, message, batchCleanupPendingMessage); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (conn *indexSession) recordSpaceFailure(ctx context.Context, spaceID int64, failure *llm.EmbedError, dimensionMismatch bool) error {
	conn.writes.Lock()
	defer conn.writes.Unlock()
	pause := time.Duration(0)
	if failure.Kind == llm.EmbedUnreachable {
		pause = 5 * time.Minute
	} else if failure.Kind == llm.EmbedRateLimited {
		pause = failure.RetryAfter
		if pause <= 0 {
			pause = time.Minute
		}
	}
	_, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces
		SET last_error = CASE WHEN last_error = $7 THEN last_error ELSE $2 END,
		last_error_at = CASE WHEN last_error = $7 THEN last_error_at ELSE now() END,
		paused_until = CASE WHEN $3::double precision > 0 THEN now() + make_interval(secs => $3) ELSE paused_until END,
		unreachable_since = CASE WHEN $4 THEN COALESCE(unreachable_since, now()) WHEN $5 THEN NULL ELSE unreachable_since END,
		checked_at = CASE WHEN $6 THEN NULL ELSE checked_at END WHERE id = $1`,
		spaceID, failure.Error(), pause.Seconds(), failure.Kind == llm.EmbedUnreachable, failure.Kind == llm.EmbedRateLimited, dimensionMismatch, batchCleanupPendingMessage)
	return err
}
