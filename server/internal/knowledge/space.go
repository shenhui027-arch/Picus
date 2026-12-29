package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/llm"
)

const (
	indexLockKey     = int64(0x5069637573496e64)
	rollbackWindow   = 7 * 24 * time.Hour
	fingerprintEvery = 6 * time.Hour
	// batchCleanupSlice is how long one round removes inconsistent batch vectors for. It runs
	// under the index lock, and a switch or a rebuild waits 50 seconds for that lock: a slice
	// well under it keeps them from being turned away as busy. What is left continues in the
	// next round (the pending notice on the space says so, and survives a restart).
	batchCleanupSlice = 20 * time.Second
)

type embeddingSpace struct {
	ID                    int64           `json:"id"`
	ModelID               *int64          `json:"-"`
	Host                  string          `json:"host"`
	Model                 string          `json:"model"`
	Dimensions            int             `json:"dimensions"`
	RequestDimensions     int             `json:"-"`
	MaxInputTokens        int             `json:"max_input_tokens"`
	InputLimitSource      string          `json:"input_limit_source"` // how MaxInputTokens was learnt, for this space's model
	QueryPrefix           string          `json:"-"`
	DocumentPrefix        string          `json:"-"`
	InputVersion          int             `json:"-"`
	Fingerprint           []float32       `json:"-"`
	State                 string          `json:"state"`
	CreatedAt             time.Time       `json:"created_at"`
	IndexedAt             *time.Time      `json:"-"`
	ActivatedAt           *time.Time      `json:"activated_at"`
	RetiredAt             *time.Time      `json:"retired_at"`
	CheckedAt             *time.Time      `json:"-"`
	FingerprintMismatchAt *time.Time      `json:"fingerprint_mismatch_at"`
	FingerprintMinCosine  *float32        `json:"fingerprint_min_cosine"`
	PausedUntil           *time.Time      `json:"paused_until"`
	UnreachableSince      *time.Time      `json:"unreachable_since"`
	Tokens                int64           `json:"tokens"`
	Requests              int64           `json:"requests"`
	LastError             string          `json:"last_error"`
	LastErrorAt           *time.Time      `json:"last_error_at"`
	LastCheck             json.RawMessage `json:"last_check"`
	AbandonedAt           *time.Time      `json:"-"` // a build the configuration moved away from, since when
}

const spaceColumns = `id, model_id, provider_host, model, dimensions, request_dimensions,
	max_input_tokens, query_prefix, document_prefix, input_version, fingerprint, state,
	created_at, indexed_at, activated_at, retired_at, checked_at, paused_until, unreachable_since,
	embedded_tokens, requests, last_error, last_error_at, last_check, fingerprint_mismatch_at, fingerprint_min_cosine,
	input_limit_source, abandoned_at`

func scanSpace(row pgx.Row) (embeddingSpace, error) {
	var sp embeddingSpace
	err := row.Scan(&sp.ID, &sp.ModelID, &sp.Host, &sp.Model, &sp.Dimensions, &sp.RequestDimensions,
		&sp.MaxInputTokens, &sp.QueryPrefix, &sp.DocumentPrefix, &sp.InputVersion, &sp.Fingerprint, &sp.State,
		&sp.CreatedAt, &sp.IndexedAt, &sp.ActivatedAt, &sp.RetiredAt, &sp.CheckedAt, &sp.PausedUntil, &sp.UnreachableSince,
		&sp.Tokens, &sp.Requests, &sp.LastError, &sp.LastErrorAt, &sp.LastCheck, &sp.FingerprintMismatchAt, &sp.FingerprintMinCosine,
		&sp.InputLimitSource, &sp.AbandonedAt)
	return sp, err
}

func loadSpaces(ctx context.Context, db knowledgeDB) ([]embeddingSpace, error) {
	rows, err := db.Query(ctx, `SELECT `+spaceColumns+` FROM knowledge_embedding_spaces ORDER BY id DESC`)
	if err != nil {
		return nil, fmt.Errorf("load embedding spaces: %w", err)
	}
	defer rows.Close()
	spaces := []embeddingSpace{}
	for rows.Next() {
		sp, err := scanSpace(rows)
		if err != nil {
			return nil, fmt.Errorf("scan embedding space: %w", err)
		}
		spaces = append(spaces, sp)
	}
	return spaces, rows.Err()
}

func sameSnapshot(sp embeddingSpace, cfg llm.EmbeddingConfig) bool {
	return llm.ModelNameKey(sp.Model) == llm.ModelNameKey(cfg.Model) && sp.RequestDimensions == cfg.RequestDimensions &&
		sp.QueryPrefix == cfg.QueryPrefix && sp.DocumentPrefix == cfg.DocumentPrefix && sp.InputVersion == inputVersion
}

func sameProvider(sp embeddingSpace, cfg llm.EmbeddingConfig) bool {
	return sp.ModelID != nil && *sp.ModelID == cfg.ModelID && sp.Host == cfg.Host
}

// A round can call multiple embedding services concurrently. Only their short database
// writes share this session, one at a time, including the entire transaction.
type indexSession struct {
	*pgxpool.Conn
	writes sync.Mutex
}

// Wait locally before checking out a connection. Across processes, release the session
// between lock attempts so a waiting administrator never ties up a page reader's slot.
func (m *Module) lockIndex(ctx context.Context, wait bool) (session *indexSession, locked bool, err error) {
	if wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 50*time.Second)
		defer cancel()
		defer func() {
			if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				err = userErrorCode("knowledge.index_busy", "索引器正在工作，请稍后重试")
			}
		}()
		select {
		case m.indexSlot <- struct{}{}:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	} else {
		select {
		case m.indexSlot <- struct{}{}:
		default:
			return nil, false, nil
		}
	}
	defer func() {
		if session == nil {
			<-m.indexSlot
		}
	}()
	for {
		conn, err := m.store.pool.Acquire(ctx)
		if err != nil {
			return nil, false, err
		}
		locked, err := tryAdvisoryLock(ctx, conn, indexLockKey)
		if locked {
			return &indexSession{Conn: conn}, true, nil
		}
		conn.Release()
		if err != nil || !wait {
			return nil, false, err
		}
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (m *Module) unlockIndex(conn *indexSession) {
	releaseAdvisoryLock(conn.Conn, indexLockKey)
	conn.Release()
	<-m.indexSlot
}

func tryAdvisoryLock(ctx context.Context, conn *pgxpool.Conn, key int64) (bool, error) {
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil {
		// A canceled query may already have taken the lock. Release will discard the closed connection.
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Conn().Close(closeCtx)
		return false, err
	}
	return locked, nil
}

// Only the outer owner releases the checkout. Deleting a space takes both locks on it.
func releaseAdvisoryLock(conn *pgxpool.Conn, key int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var unlocked bool
	if err := conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, key).Scan(&unlocked); err != nil || !unlocked {
		_ = conn.Conn().Close(ctx)
	}
}

func normalizeVector(vector []float32) bool {
	var norm float64
	for _, x := range vector {
		norm += float64(x) * float64(x)
	}
	if norm == 0 {
		return false
	}
	scale := 1 / math.Sqrt(norm)
	for i := range vector {
		vector[i] = float32(float64(vector[i]) * scale)
	}
	return true
}

func probeFingerprint(ctx context.Context, cfg llm.EmbeddingConfig) ([]float32, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	vectors, _, err := cfg.Embedder.Embed(ctx, llm.ProbeTexts)
	if err != nil {
		return nil, 0, err
	}
	if len(vectors) != len(llm.ProbeTexts) || len(vectors) == 0 || len(vectors[0]) == 0 {
		return nil, 0, &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "invalid probe vector dimensions"}
	}
	dimensions := len(vectors[0])
	fingerprint := make([]float32, 0, dimensions*len(vectors))
	for _, vector := range vectors {
		if len(vector) != dimensions || !normalizeVector(vector) {
			return nil, 0, &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "invalid probe vector"}
		}
		fingerprint = append(fingerprint, vector...)
	}
	return fingerprint, dimensions, nil
}

func vectorIndexSQL(sp embeddingSpace) string {
	return fmt.Sprintf(`CREATE INDEX CONCURRENTLY IF NOT EXISTS knowledge_embeddings_space_%d
		ON knowledge_embeddings USING hnsw ((embedding::halfvec(%d)) halfvec_cosine_ops)
		WITH (m = 16, ef_construction = 64) WHERE space_id = %d`, sp.ID, sp.Dimensions, sp.ID)
}

func (conn *indexSession) deleteSpace(ctx context.Context, id int64) error {
	locked, err := tryAdvisoryLock(ctx, conn.Conn, vectorIndexLockKey)
	if err != nil || !locked {
		return err
	}
	defer releaseAdvisoryLock(conn.Conn, vectorIndexLockKey)
	if _, err := conn.Exec(ctx, fmt.Sprintf(`DROP INDEX CONCURRENTLY IF EXISTS knowledge_embeddings_space_%d`, id)); err != nil {
		return err
	}
	_, err = conn.Exec(ctx, `DELETE FROM knowledge_embedding_spaces WHERE id = $1`, id)
	return err
}

// abandonedPurge is when an abandoned build is deleted: rollbackWindow after it was left, unless it
// is the build of the active space's own model (same name, dimensions, prefixes and input), which
// is kept as long as that space is: nil then. The status shows the same answer reconcileSpaces acts on.
func abandonedPurge(sp embeddingSpace, active *embeddingSpace) *time.Time {
	if sp.AbandonedAt == nil {
		return nil
	}
	if active != nil && llm.ModelNameKey(sp.Model) == llm.ModelNameKey(active.Model) &&
		sp.RequestDimensions == active.RequestDimensions && sp.QueryPrefix == active.QueryPrefix &&
		sp.DocumentPrefix == active.DocumentPrefix && sp.InputVersion == active.InputVersion {
		return nil
	}
	at := sp.AbandonedAt.Add(rollbackWindow)
	return &at
}

func (m *Module) reconcileSpaces(ctx context.Context, conn *indexSession, cfg llm.EmbeddingConfig) error {
	spaces, err := loadSpaces(ctx, conn)
	if err != nil {
		return err
	}
	var active, building *embeddingSpace
	for i := range spaces {
		if spaces[i].State == "active" {
			active = &spaces[i]
			break
		}
	}
	for i := range spaces {
		sp := &spaces[i]
		switch sp.State {
		case "building":
			matches, err := m.reconcileSnapshot(ctx, conn, sp, cfg)
			if err != nil {
				return err
			}
			// A build moved away from keeps its rollback window from when it was left, not from
			// when it started: one begun eight days ago and left today may still be wanted back.
			if matches {
				building = sp
				if sp.AbandonedAt != nil {
					if _, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces SET abandoned_at = NULL WHERE id = $1`, sp.ID); err != nil {
						return err
					}
				}
			} else if sp.AbandonedAt == nil {
				if _, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces SET abandoned_at = now() WHERE id = $1`, sp.ID); err != nil {
					return err
				}
			} else if purge := abandonedPurge(*sp, active); purge != nil && !purge.After(m.now()) {
				if err := conn.deleteSpace(ctx, sp.ID); err != nil {
					return err
				}
			}
		case "retired":
			matches := sameSnapshot(*sp, cfg)
			if sp.RetiredAt != nil && !sp.RetiredAt.Add(rollbackWindow).After(m.now()) && (active != nil || !matches) {
				if err := conn.deleteSpace(ctx, sp.ID); err != nil {
					return err
				}
			} else if matches && building == nil {
				matches, err = m.reconcileSnapshot(ctx, conn, sp, cfg)
				if err != nil {
					return err
				}
				// The space just rolled back from: complete already, kept to switch to again, not rebuilt.
				if matches {
					building = sp
				}
			}
		}
	}
	activeMatches := false
	if active != nil && (building == nil || sameProvider(*active, cfg)) {
		activeMatches, err = m.reconcileSnapshot(ctx, conn, active, cfg)
		if err != nil {
			return err
		}
	}
	if active == nil && building != nil {
		counts, err := indexSourceCounts(ctx, conn, building.ID, "")
		if err != nil {
			return err
		}
		if _, err := conn.Exec(ctx, `UPDATE knowledge_embedding_spaces SET state = 'active', retired_at = NULL,
			activated_at = CASE WHEN $2 THEN now() ELSE NULL END WHERE id = $1`, building.ID,
			counts.settled()); err != nil {
			return err
		}
		building.State = "active"
		active, building = building, nil
		activeMatches = true
	}
	if active != nil && (activeMatches || building != nil) {
		// Index DDL gets its own budget, leaving this round free to fill every usable space.
		for _, sp := range spaces {
			if (sp.State == "active" || sp.State == "building" && sameSnapshot(sp, cfg)) && sp.IndexedAt == nil {
				if err := m.queueVectorIndex(ctx, conn, sp.ID); err != nil {
					return err
				}
			}
		}
		return nil
	}
	state := "building"
	if active == nil {
		state = "active"
	}
	_, err = m.createSpace(ctx, conn, cfg, state, "")
	return err
}

func (m *Module) reconcileSnapshot(ctx context.Context, conn *indexSession, sp *embeddingSpace, cfg llm.EmbeddingConfig) (bool, error) {
	if !sameSnapshot(*sp, cfg) {
		return false, nil
	}
	providerChanged := !sameProvider(*sp, cfg)
	if providerChanged {
		// An origin is provenance, but its vectors must match before it can fill an existing space.
		fingerprint, dimensions, err := probeFingerprint(ctx, cfg)
		if err != nil {
			return false, err
		}
		if fingerprintMinCosine(*sp, fingerprint, dimensions) < llm.SameModelMinCosine {
			return false, nil
		}
	}
	limitChanged := sp.MaxInputTokens != cfg.MaxInputTokens
	if !providerChanged && !limitChanged && sp.InputLimitSource == cfg.InputLimitSource {
		return true, nil
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces
		SET provider_host = $2, model_id = $3, max_input_tokens = $4, input_limit_source = $6,
		    checked_at = CASE WHEN $5 THEN now() ELSE checked_at END,
		    paused_until = CASE WHEN $5 THEN NULL ELSE paused_until END,
		    unreachable_since = CASE WHEN $5 THEN NULL ELSE unreachable_since END,
		    fingerprint_mismatch_at = CASE WHEN $5 THEN NULL ELSE fingerprint_mismatch_at END,
		    fingerprint_min_cosine = CASE WHEN $5 THEN NULL ELSE fingerprint_min_cosine END,
		    last_error_at = CASE WHEN $5 AND last_error = 'fingerprint_mismatch' THEN NULL ELSE last_error_at END,
		    last_error = CASE WHEN $5 AND last_error = 'fingerprint_mismatch' THEN '' ELSE last_error END
		WHERE id = $1`, sp.ID, cfg.Host, cfg.ModelID, cfg.MaxInputTokens, providerChanged, cfg.InputLimitSource); err != nil {
		return false, err
	}
	if limitChanged {
		if _, err := tx.Exec(ctx, `DELETE FROM knowledge_embedding_failures WHERE space_id = $1 AND too_long`, sp.ID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	sp.Host, sp.ModelID, sp.MaxInputTokens = cfg.Host, &cfg.ModelID, cfg.MaxInputTokens
	if providerChanged {
		now := m.now()
		sp.CheckedAt = &now
		sp.PausedUntil, sp.UnreachableSince = nil, nil
		sp.FingerprintMismatchAt, sp.FingerprintMinCosine = nil, nil
	}
	return true, nil
}

// The probe precedes replacement so a failed service never discards a usable rollback space.
func (m *Module) createSpace(ctx context.Context, conn *indexSession, cfg llm.EmbeddingConfig, state, actor string) (embeddingSpace, error) {
	fingerprint, dimensions, err := probeFingerprint(ctx, cfg)
	if err != nil {
		return embeddingSpace{}, err
	}
	if dimensions > llm.MaxEmbeddingDimensions || (cfg.RequestDimensions != 0 && dimensions != cfg.RequestDimensions) {
		return embeddingSpace{}, &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "probe dimensions exceed the index limit or differ from the requested size"}
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return embeddingSpace{}, err
	}
	defer tx.Rollback(ctx)
	sp, err := scanSpace(tx.QueryRow(ctx, `INSERT INTO knowledge_embedding_spaces
		(model_id, provider_host, model, dimensions, request_dimensions, max_input_tokens,
		 query_prefix, document_prefix, input_version, fingerprint, state, checked_at, input_limit_source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now(), $12) RETURNING `+spaceColumns,
		cfg.ModelID, cfg.Host, cfg.Model, dimensions, cfg.RequestDimensions, cfg.MaxInputTokens,
		cfg.QueryPrefix, cfg.DocumentPrefix, inputVersion, fingerprint, state, cfg.InputLimitSource))
	if err != nil {
		return embeddingSpace{}, err
	}
	if actor != "" {
		if err := auth.AuditIn(ctx, tx, actor, "knowledge.index.rebuild", fmt.Sprintf("space=%d host=%s", sp.ID, sp.Host)); err != nil {
			return embeddingSpace{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return embeddingSpace{}, err
	}
	// Keep rollback candidates while a separate job builds the new index.
	if err := m.queueVectorIndex(ctx, conn, sp.ID); err != nil {
		return embeddingSpace{}, err
	}
	return sp, nil
}

func (m *Module) checkFingerprint(ctx context.Context, conn *indexSession, sp embeddingSpace, cfg llm.EmbeddingConfig) (bool, error) {
	fingerprint, dimensions, err := probeFingerprint(ctx, cfg)
	if err != nil {
		var failure *llm.EmbedError
		if errors.As(err, &failure) {
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			failure = indexServiceFailure(failure)
			if failure.Kind == llm.EmbedServer || failure.Kind == llm.EmbedMalformed || failure.Kind == llm.EmbedTimeout {
				copy := *failure
				copy.Kind = llm.EmbedUnreachable
				failure = &copy
			}
			if recordErr := conn.recordSpaceFailure(recordCtx, sp.ID, failure, false); recordErr != nil {
				return false, recordErr
			}
		}
		return false, err
	}
	minimum := fingerprintMinCosine(sp, fingerprint, dimensions)
	matched := minimum >= llm.SameModelMinCosine
	if !matched {
		_, err = conn.Exec(ctx, `UPDATE knowledge_embedding_spaces
			SET checked_at = now(), fingerprint_mismatch_at = COALESCE(fingerprint_mismatch_at, now()),
			    fingerprint_min_cosine = $2,
			    last_error = CASE WHEN last_error = $3 THEN last_error ELSE 'fingerprint_mismatch' END,
			    last_error_at = CASE WHEN last_error = $3 THEN last_error_at ELSE now() END,
			    unreachable_since = NULL, paused_until = NULL WHERE id = $1`, sp.ID, minimum, batchCleanupPendingMessage)
	} else {
		_, err = conn.Exec(ctx, `UPDATE knowledge_embedding_spaces SET checked_at = now(),
			fingerprint_mismatch_at = NULL, fingerprint_min_cosine = NULL,
			last_error_at = CASE WHEN last_error = 'fingerprint_mismatch' THEN NULL ELSE last_error_at END,
			last_error = CASE WHEN last_error = 'fingerprint_mismatch' THEN '' ELSE last_error END,
			unreachable_since = NULL, paused_until = NULL WHERE id = $1`, sp.ID)
	}
	if err != nil {
		return false, err
	}
	m.searchStatus.Store(nil)
	return matched, m.checkBatchFingerprint(ctx, conn, sp, cfg, true)
}

func fingerprintMinCosine(sp embeddingSpace, fingerprint []float32, dimensions int) float64 {
	if dimensions != sp.Dimensions || len(fingerprint) != len(sp.Fingerprint) {
		return -1
	}
	minimum := 1.0
	for offset := 0; offset < len(fingerprint); offset += dimensions {
		var cosine float64
		for i := 0; i < dimensions; i++ {
			cosine += float64(fingerprint[offset+i]) * float64(sp.Fingerprint[offset+i])
		}
		minimum = math.Min(minimum, cosine)
	}
	return minimum
}

func (m *Module) checkBatchFingerprint(ctx context.Context, conn *indexSession, sp embeddingSpace, cfg llm.EmbeddingConfig, force bool) error {
	cleanupPending := sp.LastError == batchCleanupPendingMessage
	if cfg.BatchEmbedder == nil && !cleanupPending {
		return nil
	}
	m.batchFingerprintMu.Lock()
	defer m.batchFingerprintMu.Unlock()
	now := m.now()
	unavailableUntil := m.batchUnavailableUntil.Load(cfg.BatchHost)
	// Rechecks can bypass a successful probe cache, but must preserve the full quarantine window.
	if now.UnixNano() < unavailableUntil {
		return nil
	}
	key := fmt.Sprintf("%d:%s", sp.ID, cfg.BatchHost)
	if !force && !cleanupPending && unavailableUntil == 0 && now.Before(m.batchCheckedUntil[key]) {
		return nil
	}
	minimum := -1.0
	// A recovered batch address does not repair the vectors it already wrote.
	if !cleanupPending {
		batch := cfg
		batch.Embedder = cfg.BatchEmbedder
		fingerprint, dimensions, err := probeFingerprint(ctx, batch)
		if err != nil {
			m.batchUnavailableUntil.Store(cfg.BatchHost, m.now().Add(5*time.Minute).UnixNano())
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			return conn.recordSpaceError(recordCtx, sp.ID, spaceErrBatchFallback)
		}
		minimum = fingerprintMinCosine(sp, fingerprint, dimensions)
	}
	if cleanupPending || minimum < llm.SameModelMinCosine {
		m.batchUnavailableUntil.Store(cfg.BatchHost, m.now().Add(fingerprintEvery).UnixNano())
		cleaned := false
		defer func() {
			if cleaned {
				return
			}
			m.batchUnavailableUntil.Store(cfg.BatchHost, m.now().Add(5*time.Minute).UnixNano())
			retryCtx, retryCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer retryCancel()
			if err := conn.recordSpaceError(retryCtx, sp.ID, batchCleanupPendingMessage); err != nil {
				m.log.Error("record inconsistent batch cleanup failure", "space", sp.ID, "error", err)
			}
		}()
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), batchCleanupSlice)
		defer cancel()
		// Persist the requested notice before committing progress so a restart can resume cleanup.
		if _, err := conn.Exec(cleanupCtx, `UPDATE knowledge_embedding_spaces
			SET last_error = $2, last_error_at = now() WHERE id = $1`, sp.ID, batchCleanupPendingMessage); err != nil {
			return err
		}
		// What the batch address wrote since its last passed check is redone on the primary. That
		// time is kept in the database, so a restart does not lose it; with none recorded, all of it.
		collected, err := conn.collectIndexBatches(cleanupCtx, `DELETE FROM knowledge_embeddings
			WHERE space_id = $1 AND embed_key IN (
			 SELECT embed_key FROM knowledge_embeddings WHERE space_id = $1 AND via_batch
			  AND created_at > COALESCE((SELECT batch_checked_at FROM knowledge_embedding_spaces WHERE id = $1), '-infinity')
			 LIMIT 5000)`, sp.ID)
		m.searchStatus.Store(nil)
		if err != nil {
			return fmt.Errorf("remove inconsistent batch vectors: %w", err)
		}
		if err := cleanupCtx.Err(); err != nil {
			return fmt.Errorf("remove inconsistent batch vectors: %w", err)
		}
		found := map[string]any{"removed": collected}
		if !cleanupPending {
			found["min_cosine"] = math.Round(float64(minimum)*1e6) / 1e6
		}
		message := spaceError(spaceErrBatchMismatch, found)
		recordCtx, recordCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer recordCancel()
		if _, err := conn.Exec(recordCtx, `UPDATE knowledge_embedding_spaces
			SET last_error = $2, last_error_at = now() WHERE id = $1`, sp.ID, message); err != nil {
			return err
		}
		cleaned = true
		return nil
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := conn.Exec(recordCtx, `UPDATE knowledge_embedding_spaces SET batch_checked_at = now() WHERE id = $1`, sp.ID); err != nil {
		return err
	}
	m.batchUnavailableUntil.Store(cfg.BatchHost, 0)
	if m.batchCheckedUntil == nil {
		m.batchCheckedUntil = make(map[string]time.Time)
	}
	m.batchCheckedUntil[key] = m.now().Add(fingerprintEvery)
	return nil
}

// Database-backed sources can use the lock owner's session. In-memory sources and
// ordinary searches use the same EmbeddingSource contract as before.
func (m *Module) embeddingConfig(ctx context.Context, conn *indexSession, id int64, dimensions *int) (llm.EmbeddingConfig, error) {
	if source, ok := m.models.(interface {
		EmbeddingIn(context.Context, llm.Querier, int64, *int) (llm.EmbeddingConfig, error)
	}); ok && conn != nil {
		return source.EmbeddingIn(ctx, conn, id, dimensions)
	}
	if dimensions == nil {
		return m.models.Embedding(ctx)
	}
	return m.models.EmbeddingModel(ctx, id, *dimensions)
}

func (m *Module) configForSpace(ctx context.Context, conn *indexSession, sp embeddingSpace, current llm.EmbeddingConfig) (llm.EmbeddingConfig, error) {
	if sameSnapshot(sp, current) && sameProvider(sp, current) {
		return current, nil
	}
	// Until switching, searches and new content use the host confirmed when this space's model
	// became the default. Disable that model to stop sending knowledge to its host immediately.
	if sp.ModelID == nil {
		return llm.EmbeddingConfig{}, userErrorCode("knowledge.index_model_changed", "无法检查原空间的模型，请确认原模型仍然可用")
	}
	cfg, err := m.embeddingConfig(ctx, conn, *sp.ModelID, &sp.RequestDimensions)
	if err != nil {
		return llm.EmbeddingConfig{}, err
	}
	if cfg.Host != sp.Host || llm.ModelNameKey(cfg.Model) != llm.ModelNameKey(sp.Model) {
		return llm.EmbeddingConfig{}, userErrorCode("knowledge.index_model_changed", "原空间的模型或主机已经变化，无法确认它的指纹")
	}
	return cfg, nil
}

func (m *Module) acceptFingerprint(ctx context.Context, actor string, id int64) error {
	conn, _, err := m.lockIndex(ctx, true)
	if err != nil {
		return err
	}
	defer m.unlockIndex(conn)
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	sp, err := scanSpace(conn.QueryRow(ctx, `SELECT `+spaceColumns+` FROM knowledge_embedding_spaces WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return userErrorCode("knowledge.index_not_ready", "索引空间不存在")
	}
	if err != nil {
		return err
	}
	if m.models == nil {
		return userErrorCode("knowledge.index_not_configured", "请先配置向量模型")
	}
	cfg, err := m.embeddingConfig(ctx, conn, 0, nil)
	if err != nil {
		return err
	}
	if !sameSnapshot(sp, cfg) {
		return userErrorCode("knowledge.index_model_changed", "这个空间与当前向量配置不一致，请重建空间")
	}
	fingerprint, dimensions, err := probeFingerprint(ctx, cfg)
	if err != nil {
		return err
	}
	if dimensions != sp.Dimensions {
		return userErrorCode("knowledge.index_model_changed", "模型维度已经变化，请重建空间")
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET fingerprint = $2,
		provider_host = $3, model_id = $4, max_input_tokens = $5, input_limit_source = $6, checked_at = now(),
		fingerprint_mismatch_at = NULL, fingerprint_min_cosine = NULL,
		last_error = CASE WHEN last_error = $7 THEN last_error ELSE '' END,
		last_error_at = CASE WHEN last_error = $7 THEN last_error_at ELSE NULL END,
		paused_until = NULL, unreachable_since = NULL WHERE id = $1`,
		id, fingerprint, cfg.Host, cfg.ModelID, cfg.MaxInputTokens, cfg.InputLimitSource, batchCleanupPendingMessage); err != nil {
		return err
	}
	if sp.MaxInputTokens != cfg.MaxInputTokens {
		if _, err := tx.Exec(ctx, `DELETE FROM knowledge_embedding_failures WHERE space_id = $1 AND too_long`, id); err != nil {
			return err
		}
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.index.accept", fmt.Sprintf("space=%d host=%s", id, cfg.Host)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// Query vectors cached under the accepted space may still belong to the previous fingerprint.
	m.queryVectors.mu.Lock()
	m.queryVectors.entries = nil
	m.queryVectors.recent.Init()
	m.queryVectors.mu.Unlock()
	m.batchFingerprintMu.Lock()
	m.batchCheckedUntil = nil
	m.batchFingerprintMu.Unlock()
	m.searchStatus.Store(nil)
	sp.Fingerprint = fingerprint
	return m.checkBatchFingerprint(ctx, conn, sp, cfg, true)
}

func (m *Module) switchSpace(ctx context.Context, actor string, buildingID int64) error {
	conn, _, err := m.lockIndex(ctx, true)
	if err != nil {
		return err
	}
	defer m.unlockIndex(conn)
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	spaces, err := loadSpaces(ctx, conn)
	if err != nil {
		return err
	}
	var building *embeddingSpace
	for i := range spaces {
		if spaces[i].ID == buildingID && spaces[i].State == "building" {
			building = &spaces[i]
		}
	}
	if building == nil || building.IndexedAt == nil {
		return userErrorCode("knowledge.index_not_ready", "这个空间尚未建好，暂时不能切换")
	}
	if err := conn.switchRefusal(ctx, buildingID); err != nil {
		return err
	}
	current, err := m.embeddingConfig(ctx, conn, 0, nil)
	if err != nil {
		return err
	}
	cfg, err := m.configForSpace(ctx, conn, *building, current)
	if err != nil {
		return err
	}
	matched, err := m.checkFingerprint(ctx, conn, *building, cfg)
	if err != nil {
		return err
	}
	if !matched {
		return userErrorCode("knowledge.index_model_changed", "模型指纹已经变化，请重建空间后再切换")
	}
	// The check can remove vectors (what the batch address wrote since it last answered like the
	// primary), which leaves chunks to compute again: the space is judged once more as it is now.
	if err := conn.switchRefusal(ctx, buildingID); err != nil {
		return err
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET state = 'retired', retired_at = now() WHERE state = 'active'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET state = 'active', activated_at = now(), retired_at = NULL WHERE id = $1 AND state = 'building'`, buildingID); err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.index.switch", fmt.Sprintf("space=%d", buildingID)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// switchRefusal says why the building space cannot be switched to as it is now; nil when it can.
func (conn *indexSession) switchRefusal(ctx context.Context, buildingID int64) error {
	counts, err := indexSourceCounts(ctx, conn, buildingID, "")
	if err != nil {
		return err
	}
	var lastError string
	if err := conn.QueryRow(ctx, `SELECT last_error FROM knowledge_embedding_spaces WHERE id = $1`, buildingID).Scan(&lastError); err != nil {
		return err
	}
	reason := counts.switchBlock(lastError)
	if reason == "" {
		return nil
	}
	leftOut, allowed := counts.leftOut(), counts.switchAllowed()
	params := map[string]any{"reason": reason, "left_out": leftOut, "allowed": allowed}
	if reason == "left_out" {
		return &userError{code: "knowledge.index_switch_left_out", params: params,
			message: fmt.Sprintf("有 %d 个片段已放弃或服务过慢（最多允许 %d 个），请先点「重试失败项」，或检查嵌入服务", leftOut, allowed)}
	}
	return &userError{code: "knowledge.index_switch_pending", params: params, message: "还有片段在等待计算或重试，算完才能切换"}
}

func (m *Module) rollbackSpace(ctx context.Context, actor string, retiredID int64) error {
	conn, _, err := m.lockIndex(ctx, true)
	if err != nil {
		return err
	}
	defer m.unlockIndex(conn)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var canRollback bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM knowledge_embedding_spaces
		WHERE id = $1 AND state = 'retired' AND retired_at > now() - make_interval(secs => $2))`, retiredID, rollbackWindow.Seconds()).Scan(&canRollback); err != nil {
		return err
	}
	if !canRollback {
		return userErrorCode("knowledge.index_no_rollback", "这个空间已不在七天回退窗口内")
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET state = 'retired', retired_at = now() WHERE state = 'active'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_embedding_spaces SET state = 'active', retired_at = NULL,
		activated_at = COALESCE(activated_at, now()) WHERE id = $1`, retiredID); err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.index.rollback", fmt.Sprintf("space=%d", retiredID)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (m *Module) rebuildSpace(ctx context.Context, actor string) error {
	conn, _, err := m.lockIndex(ctx, true)
	if err != nil {
		return err
	}
	defer m.unlockIndex(conn)
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if err := m.VectorGuard(ctx); err != nil {
		return userErrorCode("knowledge.index_unavailable", "%s", err)
	}
	if m.models == nil {
		return userErrorCode("knowledge.index_not_configured", "请先配置向量模型")
	}
	cfg, err := m.embeddingConfig(ctx, conn, 0, nil)
	if err != nil {
		return err
	}
	spaces, err := loadSpaces(ctx, conn)
	if err != nil {
		return err
	}
	state := "active"
	for _, sp := range spaces {
		if sp.State == "active" {
			state = "building"
			break
		}
	}
	if state == "building" {
		// One build per configuration: a second rebuild continues the build under way instead of
		// adding a space the indexer would fill as well and nothing would ever clear (a build that
		// still matches the configuration is never abandoned). Only a build the indexer is filling
		// is continued: one of another provider or host (same model name, other vectors: it is
		// skipped and marked abandoned), or one whose vectors no longer match the service, is
		// replaced. Whether they match is asked of the service now: the mark on the space is from
		// its last periodic check, and the model behind the name may have been replaced since.
		for _, sp := range spaces {
			if sp.State != "building" || !sameSnapshot(sp, cfg) {
				continue
			}
			if sameProvider(sp, cfg) && sp.FingerprintMismatchAt == nil && sp.AbandonedAt == nil {
				spaceCfg, err := m.configForSpace(ctx, conn, sp, cfg)
				if err != nil {
					return err
				}
				matched, err := m.checkFingerprint(ctx, conn, sp, spaceCfg)
				if err != nil {
					return err
				}
				if matched {
					return nil
				}
			}
			if err := conn.deleteSpace(ctx, sp.ID); err != nil {
				return err
			}
			// deleteSpace gives way when an index is being built; a new space beside the one it
			// left would be the second build again.
			var left bool
			if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM knowledge_embedding_spaces WHERE id = $1)`, sp.ID).Scan(&left); err != nil {
				return err
			}
			if left {
				return userErrorCode("knowledge.index_busy", "索引器正在工作，请稍后重试")
			}
		}
	}
	_, err = m.createSpace(ctx, conn, cfg, state, actor)
	return err
}
