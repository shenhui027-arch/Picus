package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
)

type indexCounts struct {
	Indexed  int64 `json:"indexed"`
	Pending  int64 `json:"pending"`
	Retrying int64 `json:"retrying"`
	// Slow counts every chunk the service was too slow for, until it gets its vector: a slow chunk
	// due for its next try is still the service's trouble, not ordinary pending work.
	Slow     int64 `json:"slow"`
	GaveUp   int64 `json:"gave_up"`
	Excluded int64 `json:"excluded"`
	slowDue  int64 // slow chunks due for their next try: work for the indexer
}

// work tells whether the indexer has anything to send for the space now.
func (c indexCounts) work() bool { return c.Pending > 0 || c.slowDue > 0 }

func (c indexCounts) coverage() float64 {
	total := c.Indexed + c.Pending + c.Retrying + c.Slow + c.GaveUp
	if total == 0 {
		return 1
	}
	return float64(c.Indexed) / float64(total)
}

// settled: nothing is waiting for an ordinary try. What was given up, or keeps being too slow for
// the service, is shown as such and does not keep a space from being used: a chunk the service is
// always too slow for would otherwise hold the space back for good. A space with chunks but no
// vector at all is not settled; one with no chunks is (an empty library is ready, not building).
func (c indexCounts) settled() bool {
	return c.Pending == 0 && c.Retrying == 0 && (c.Indexed > 0 || c.leftOut() == 0)
}

// leftOut is what a switch would leave without a vector for good: given up, or always too slow.
func (c indexCounts) leftOut() int64 { return c.GaveUp + c.Slow }

// switchAllowed is how many chunks may be left out: 0.5% of all, and at least one, so that a single
// slow or abandoned input does not block a small library forever.
func (c indexCounts) switchAllowed() int64 {
	return max((c.Indexed+c.Pending+c.Retrying+c.Slow+c.GaveUp)/200, 1)
}

// switchBlock says what keeps a building space from being switched to ("" when nothing does);
// lastError is the space's notice. The status shown and the switch itself both ask here.
func (c indexCounts) switchBlock(lastError string) string {
	// Vectors of an inconsistent batch address are removed in batches; until the last is gone the
	// counts still include them.
	if c.Pending > 0 || c.Retrying > 0 || lastError == batchCleanupPendingMessage {
		return "pending"
	}
	// A space with nothing indexed would answer no query by meaning, however small the library.
	if c.leftOut() > c.switchAllowed() || (c.Indexed == 0 && c.leftOut() > 0) {
		return "left_out"
	}
	return ""
}

type indexSpace struct {
	embeddingSpace
	BatchHost     string     `json:"batch_host"`
	Fillable      bool       `json:"fillable"`
	RollbackUntil *time.Time `json:"rollback_until"`
	// A build the configuration moved away from: since when, and when it is deleted. The embedded
	// field is hidden from JSON, so the console would otherwise show it as still being built.
	AbandonedAt *time.Time  `json:"abandoned_at"`
	PurgeAt     *time.Time  `json:"purge_at"`
	Counts      indexCounts `json:"counts"`
	Coverage    float64     `json:"coverage"`
	CanSwitch   bool        `json:"can_switch"`
	SwitchBlock string      `json:"switch_block,omitempty"`
	// With switch_block "left_out": how many are left out and how many may be.
	SwitchLeftOut int64 `json:"switch_left_out,omitempty"`
	SwitchAllowed int64 `json:"switch_allowed,omitempty"`
	// last_error as a code and its values, for the console to translate; empty for text in no
	// known form, which is then shown as it is.
	LastErrorCode   string         `json:"last_error_code,omitempty"`
	LastErrorParams map[string]any `json:"last_error_params,omitempty"`
}

type indexSource struct {
	Source        string      `json:"source"`
	RepoID        *int64      `json:"repo_id,omitempty"`
	Name          string      `json:"name,omitempty"`
	VectorEnabled *bool       `json:"vector_enabled,omitempty"`
	Counts        indexCounts `json:"counts"`
	Coverage      float64     `json:"coverage"`
}

type indexError struct {
	Error     string               `json:"error"`
	Count     int64                `json:"count"`
	LastAt    *time.Time           `json:"last_at"`
	Documents []indexErrorDocument `json:"documents"`
}

type indexErrorDocument struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
}

type indexStatus struct {
	State           string        `json:"state"`
	Reason          string        `json:"reason"`
	Extension       vectorSupport `json:"extension"`
	Spaces          []indexSpace  `json:"spaces"`
	Sources         []indexSource `json:"sources"`
	Errors          []indexError  `json:"errors"`
	UnconfirmedHost string        `json:"unconfirmed_host,omitempty"`
	// Pending is the configured embedding model while no index space exists for it yet.
	Pending *indexPending `json:"pending,omitempty"`
}

type indexPending struct {
	Model       string         `json:"model"`
	Host        string         `json:"host"`
	Error       string         `json:"error,omitempty"`
	ErrorCode   string         `json:"error_code,omitempty"`
	ErrorParams map[string]any `json:"error_params,omitempty"`
	LastAt      *time.Time     `json:"last_at,omitempty"`
}

func (m *Module) spaceCounts(ctx context.Context, id int64) (indexCounts, error) {
	return m.sourceCounts(ctx, id, "", 0)
}

// Source filters stay here so the totals and each source use the same participation and retry rules.
func (m *Module) sourceCounts(ctx context.Context, id int64, source string, repoID int64) (indexCounts, error) {
	var counts indexCounts
	err := m.store.pool.QueryRow(ctx, `
		WITH scoped AS (
		 SELECT c.embed_key, `+participates()+` AS participates
		   FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		  WHERE $2 = '' OR ($2 = 'imported' AND d.repo_id IS NULL AND d.incident_id IS NULL)
		     OR ($2 = 'case' AND d.incident_id IS NOT NULL) OR ($2 = 'repo' AND d.repo_id = $3)
		), keys AS (SELECT DISTINCT embed_key FROM scoped WHERE embed_key IS NOT NULL AND participates)
		SELECT count(*) FILTER (WHERE e.embed_key IS NOT NULL),
		       count(*) FILTER (WHERE e.embed_key IS NULL AND
		         (f.embed_key IS NULL OR (NOT f.gave_up AND NOT f.slow AND f.next_attempt_at <= now()))),
		       count(*) FILTER (WHERE e.embed_key IS NULL AND NOT f.gave_up AND NOT f.slow AND f.next_attempt_at > now()),
		       count(*) FILTER (WHERE e.embed_key IS NULL AND f.slow),
		       count(*) FILTER (WHERE e.embed_key IS NULL AND f.gave_up AND NOT f.slow),
		       count(*) FILTER (WHERE e.embed_key IS NULL AND f.slow AND f.next_attempt_at <= now()),
		       (SELECT count(*) FROM scoped WHERE embed_key IS NULL OR NOT participates)
		  FROM keys k
		  LEFT JOIN knowledge_embeddings e ON e.space_id = $1 AND e.embed_key = k.embed_key
		  LEFT JOIN knowledge_embedding_failures f ON f.space_id = $1 AND f.embed_key = k.embed_key`,
		id, source, repoID).Scan(&counts.Indexed, &counts.Pending, &counts.Retrying, &counts.Slow, &counts.GaveUp, &counts.slowDue, &counts.Excluded)
	if err != nil {
		return indexCounts{}, fmt.Errorf("count embedding coverage: %w", err)
	}
	return counts, nil
}

func (m *Module) indexSources(ctx context.Context, activeID int64, countPending bool) ([]indexSource, error) {
	sources := []indexSource{{Source: "imported"}, {Source: "case"}}
	rows, err := m.store.pool.Query(ctx, `SELECT id, name, vector_enabled FROM knowledge_repos ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list index sources: %w", err)
	}
	for rows.Next() {
		var id int64
		var enabled bool
		source := indexSource{Source: "repo"}
		if err := rows.Scan(&id, &source.Name, &enabled); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan index source: %w", err)
		}
		source.RepoID, source.VectorEnabled = &id, &enabled
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("list index sources: %w", err)
	}
	rows.Close()
	for i := range sources {
		var id int64
		if sources[i].RepoID != nil {
			id = *sources[i].RepoID
		}
		var counts indexCounts
		if countPending {
			counts, err = m.sourceCounts(ctx, activeID, sources[i].Source, id)
		} else if activeID != 0 {
			err = m.store.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_embeddings e WHERE e.space_id = $1
				AND EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
				            WHERE c.embed_key = e.embed_key AND
				              (($2 = 'imported' AND d.repo_id IS NULL AND d.incident_id IS NULL)
				               OR ($2 = 'case' AND d.incident_id IS NOT NULL) OR ($2 = 'repo' AND d.repo_id = $3)))`,
				activeID, sources[i].Source, id).Scan(&counts.Indexed)
		}
		if err != nil {
			return nil, fmt.Errorf("count index source: %w", err)
		}
		sources[i].Counts, sources[i].Coverage = counts, counts.coverage()
	}
	return sources, nil
}

func (m *Module) indexStatus(ctx context.Context) (indexStatus, error) {
	status := indexStatus{State: "off", Spaces: []indexSpace{}, Sources: []indexSource{}, Errors: []indexError{}}
	if extension := m.vector.Load(); extension != nil {
		status.Extension = *extension
	} else {
		status.Extension = vectorSupport{Reason: "extension_missing", Command: "CREATE EXTENSION vector;"}
	}
	spaces, err := m.loadSpaces(ctx)
	if err != nil {
		return status, err
	}
	var active *indexSpace
	var cfg llm.EmbeddingConfig
	var configErr error
	if m.models != nil {
		cfg, configErr = m.models.Embedding(ctx)
	}
	configuredSpace := false
	var activeSpace *embeddingSpace
	for i := range spaces {
		if spaces[i].State == "active" {
			activeSpace = &spaces[i]
		}
	}
	for _, sp := range spaces {
		fillable := false
		if m.models != nil && configErr == nil {
			_, fillable = m.embedderFor(ctx, sp, cfg)
			if sameSnapshot(sp, cfg) && sameProvider(sp, cfg) {
				configuredSpace = true
			}
		}
		var counts indexCounts
		// A fingerprint pause must leave the backlog visible until an administrator accepts it.
		if fillable || sp.FingerprintMismatchAt != nil && (sp.State == "active" || sp.State == "building") {
			counts, err = m.spaceCounts(ctx, sp.ID)
		} else {
			err = m.store.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_embeddings WHERE space_id = $1`, sp.ID).Scan(&counts.Indexed)
		}
		if err != nil {
			return status, err
		}
		item := indexSpace{embeddingSpace: sp,
			Fillable: fillable, Counts: counts, Coverage: counts.coverage()}
		item.LastErrorCode, item.LastErrorParams = parseSpaceError(sp.LastError)
		if fillable && sp.State == "building" && sp.IndexedAt != nil {
			item.SwitchBlock = counts.switchBlock(sp.LastError)
			item.CanSwitch = item.SwitchBlock == ""
			if item.SwitchBlock == "left_out" {
				item.SwitchLeftOut, item.SwitchAllowed = counts.leftOut(), counts.switchAllowed()
			}
		}
		if sp.State == "building" && sp.AbandonedAt != nil {
			// nil when it is kept with the active index; may lie in the past when the indexer has not
			// run since (a broken configuration stops it), which the console says as "soon".
			item.AbandonedAt, item.PurgeAt = sp.AbandonedAt, abandonedPurge(sp, activeSpace)
		}
		if sp.State == "retired" && sp.RetiredAt != nil {
			until := sp.RetiredAt.Add(rollbackWindow)
			item.RollbackUntil = &until
		}
		status.Spaces = append(status.Spaces, item)
	}
	var activeID int64
	for i := range status.Spaces {
		if status.Spaces[i].State == "active" {
			active = &status.Spaces[i]
			activeID = active.ID
			break
		}
	}
	status.Sources, err = m.indexSources(ctx, activeID, active != nil && (active.Fillable || active.FingerprintMismatchAt != nil))
	if err != nil {
		return status, err
	}
	// Aggregate failures before joining chunks so repeated inputs do not inflate each error's count.
	rows, err := m.store.pool.Query(ctx, `
		WITH failures AS (
		 SELECT f.embed_key, f.too_long, f.next_attempt_at, f.attempts,
		        CASE WHEN f.too_long THEN format('片段超过服务的输入上限 %s token，没有截断', s.max_input_tokens)
		          ELSE f.last_error END AS last_error
		   FROM knowledge_embedding_failures f JOIN knowledge_embedding_spaces s ON s.id = f.space_id
		  WHERE s.state IN ('active', 'building') AND s.abandoned_at IS NULL
		), grouped AS (
		 SELECT f.last_error, count(*) AS count,
		        max(CASE WHEN f.too_long THEN f.next_attempt_at ELSE
		          f.next_attempt_at - LEAST(interval '30 minutes', interval '30 seconds' * power(2, LEAST(f.attempts - 1, 6))) END) AS last_at
		   FROM failures f GROUP BY f.last_error
		  ORDER BY last_at DESC NULLS LAST, count DESC, f.last_error LIMIT 20
		)
		SELECT g.last_error, g.count, g.last_at,
		       COALESCE((SELECT jsonb_agg(d ORDER BY d.id) FROM (
		         SELECT DISTINCT d.id, d.title FROM failures f
		           JOIN knowledge_chunks c ON c.embed_key = f.embed_key
		           JOIN knowledge_documents d ON d.id = c.document_id
		          WHERE f.last_error = g.last_error ORDER BY d.id LIMIT 5
		       ) d), '[]'::jsonb)
		  FROM grouped g ORDER BY g.last_at DESC NULLS LAST, g.count DESC, g.last_error`)
	if err != nil {
		return status, fmt.Errorf("list embedding errors: %w", err)
	}
	for rows.Next() {
		var item indexError
		if err := rows.Scan(&item.Error, &item.Count, &item.LastAt, &item.Documents); err != nil {
			rows.Close()
			return status, fmt.Errorf("scan embedding error: %w", err)
		}
		status.Errors = append(status.Errors, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return status, fmt.Errorf("list embedding errors: %w", err)
	}
	rows.Close()
	var rechunkError indexError
	rechunkError.Error = "连续 3 次重切解析失败，已保留原片段，请重新导入文件"
	if err := m.store.pool.QueryRow(ctx, `SELECT count(*), COALESCE((
		SELECT jsonb_agg(d ORDER BY d.id) FROM (
		 SELECT id, title FROM knowledge_documents WHERE rechunk_failures >= 3 ORDER BY id LIMIT 5
		) d), '[]'::jsonb) FROM knowledge_documents WHERE rechunk_failures >= 3`).
		Scan(&rechunkError.Count, &rechunkError.Documents); err != nil {
		return status, fmt.Errorf("list rechunk errors: %w", err)
	}
	if rechunkError.Count > 0 {
		status.Errors = append(status.Errors, rechunkError)
	}
	initialFailure := m.indexFailure.Load()
	if len(spaces) == 0 && initialFailure != nil {
		item := *initialFailure
		item.Documents = []indexErrorDocument{}
		status.Errors = append([]indexError{item}, status.Errors...)
	}
	if m.models == nil {
		return status, nil
	}
	if configErr == nil && status.Extension.Available && !configuredSpace {
		status.Pending = &indexPending{Model: cfg.Model, Host: cfg.Host}
		if initialFailure != nil {
			status.Pending.Error, status.Pending.LastAt = initialFailure.Error, initialFailure.LastAt
			status.Pending.ErrorCode, status.Pending.ErrorParams = parseSpaceError(initialFailure.Error)
		}
	}
	if configErr == nil && cfg.BatchEmbedder != nil && m.now().UnixNano() >= m.batchUnavailableUntil.Load(cfg.BatchHost) {
		for i := range status.Spaces {
			sp := &status.Spaces[i]
			if sp.Fillable && sameSnapshot(sp.embeddingSpace, cfg) && sameProvider(sp.embeddingSpace, cfg) {
				sp.BatchHost = cfg.BatchHost
			}
		}
	}
	activeModelChanged := false
	if configErr == nil && active != nil && (!sameSnapshot(active.embeddingSpace, cfg) || !sameProvider(active.embeddingSpace, cfg)) {
		_, ownErr := m.configForSpace(ctx, active.embeddingSpace, cfg)
		activeModelChanged = ownErr != nil
	}
	switch {
	case errors.Is(configErr, llm.ErrNoModel):
		return status, nil
	case configErr != nil && !errors.Is(configErr, llm.ErrHostNotConfirmed) && !errors.Is(configErr, llm.ErrKeyLost):
		return status, configErr
	case !status.Extension.Available:
		status.State, status.Reason = "unavailable", status.Extension.Reason
	case errors.Is(configErr, llm.ErrHostNotConfirmed):
		status.State, status.Reason = "unavailable", "not_confirmed"
		if host, err := m.models.EmbeddingHost(ctx); err == nil {
			status.UnconfirmedHost = host
		}
	case errors.Is(configErr, llm.ErrKeyLost):
		status.State, status.Reason = "unavailable", "key_lost"
	case len(spaces) == 0 && initialFailure != nil:
		status.State, status.Reason = "unavailable", "model_unreachable"
	case activeModelChanged:
		status.State, status.Reason = "unavailable", "model_changed"
	case active == nil || active.ActivatedAt == nil:
		status.State = "building"
	case active.Coverage < 1:
		status.State = "partial"
	default:
		status.State = "ready"
	}
	return status, nil
}

func (m *Module) getIndex(w http.ResponseWriter, r *http.Request, user auth.User) {
	status, err := m.indexStatus(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if !user.Can("admin") {
		for i := range status.Spaces {
			sp := &status.Spaces[i]
			sp.Host, sp.BatchHost, sp.LastError, sp.LastErrorAt = "", "", "", nil
			sp.LastErrorCode, sp.LastErrorParams = "", nil
		}
		status.Errors = []indexError{}
		status.UnconfirmedHost = ""
		if status.Pending != nil {
			status.Pending.Host, status.Pending.Error, status.Pending.ErrorCode = "", "", ""
			status.Pending.ErrorParams, status.Pending.LastAt = nil, nil
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, status)
}

func (m *Module) indexAction(w http.ResponseWriter, r *http.Request, user auth.User) {
	action := r.PathValue("action")
	switch action {
	case "retry", "recheck", "check", "rebuild", "switch", "rollback", "accept":
	default:
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.index_action_unknown", "没有这个索引操作")
		return
	}
	var body struct {
		SpaceID *int64 `json:"space_id"`
	}
	spaceRequired := action == "switch" || action == "rollback" || action == "accept"
	if action == "retry" || spaceRequired {
		if (spaceRequired || r.ContentLength != 0) && !httpapi.ReadJSON(w, r, &body) {
			return
		}
		if body.SpaceID != nil && *body.SpaceID <= 0 || spaceRequired && body.SpaceID == nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.index_space_invalid", "请选择有效的索引空间")
			return
		}
	}
	ctx := r.Context()
	var err error
	var check *checkResult
	switch action {
	case "retry":
		err = m.retryIndex(ctx, user.Username, body.SpaceID)
	case "recheck":
		m.DetectVector(ctx)
	case "check":
		var result checkResult
		result, err = m.maintainWithActor(ctx, user.Username)
		check = &result
	case "rebuild":
		err = m.rebuildSpace(ctx, user.Username)
	case "switch":
		err = m.switchSpace(ctx, user.Username, *body.SpaceID)
	case "rollback":
		err = m.rollbackSpace(ctx, user.Username, *body.SpaceID)
	case "accept":
		err = m.acceptFingerprint(ctx, user.Username, *body.SpaceID)
	}
	if err != nil {
		var problem *userError
		var embedError *llm.EmbedError
		switch {
		case errors.As(err, &problem):
			if problem.params != nil {
				httpapi.WriteErrorParams(w, http.StatusConflict, problem.code, problem.message, problem.params)
			} else {
				httpapi.WriteErrorCode(w, http.StatusConflict, problem.code, problem.message)
			}
		case errors.Is(err, llm.ErrNoModel):
			httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.index_not_configured", "请先配置并启用向量模型")
		case errors.Is(err, llm.ErrHostNotConfirmed):
			httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.index_not_confirmed", "向量服务地址已变化，请重新确认发送目标")
		case errors.Is(err, llm.ErrKeyLost):
			httpapi.WriteErrorCode(w, http.StatusConflict, "knowledge.index_key_lost", "向量服务密钥无法读取，请重新保存密钥")
		case errors.As(err, &embedError):
			httpapi.WriteErrorParams(w, http.StatusConflict, "knowledge.index_probe_failed", "向量服务试算失败，请检查服务后重试", map[string]any{
				"reason": embedError.Kind.String(), "status": embedError.Status,
			})
		default:
			httpapi.Fail(m.log, w, r, err)
		}
		return
	}
	if action != "recheck" {
		m.wakeIndexer()
	}
	status, err := m.indexStatus(ctx)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if check != nil {
		httpapi.WriteJSON(w, http.StatusOK, struct {
			indexStatus
			LastCheck *checkResult `json:"last_check"`
		}{status, check})
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, status)
}

func (m *Module) retryIndex(ctx context.Context, actor string, id *int64) error {
	conn, _, err := m.lockIndex(ctx, true)
	if err != nil {
		return err
	}
	defer m.unlockIndex(conn)
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin embedding retry: %w", err)
	}
	defer tx.Rollback(ctx)
	if id != nil {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM knowledge_embedding_spaces WHERE id = $1)`, *id).Scan(&exists); err != nil {
			return fmt.Errorf("find retry space: %w", err)
		}
		if !exists {
			return userErrorCode("knowledge.index_not_ready", "索引空间不存在")
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM knowledge_embedding_failures f USING knowledge_embedding_spaces s
		 WHERE f.space_id = s.id AND f.gave_up
		   AND (($1::bigint IS NULL AND s.state IN ('active', 'building')) OR s.id = $1)`, id); err != nil {
		return fmt.Errorf("retry abandoned embeddings: %w", err)
	}
	target := "active/building"
	if id != nil {
		target = fmt.Sprintf("space=%d", *id)
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.index.retry", target); err != nil {
		return fmt.Errorf("audit embedding retry: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit embedding retry: %w", err)
	}
	return nil
}
