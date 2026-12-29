package knowledge

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"picus/internal/llm"
)

type sourceScope struct {
	kind string
	// attrs narrows every route at the candidate stage, so keyword and vector hits are cut alike.
	attrs attrFilter
}

// All retrieval paths share this boundary so a future visibility rule cannot diverge. It takes five
// placeholders from first, bound to args in order.
func (s sourceScope) condition(first int) string {
	return fmt.Sprintf(`($%[1]d::text = '' OR ($%[1]d = 'imported' AND d.incident_id IS NULL)
		OR ($%[1]d = 'case' AND d.incident_id IS NOT NULL))`, first) + ` AND ` + s.attrs.condition(first+1) + ` AND ` + validInvestigationCaseSQL()
}

func bigintOrNullSQL(expr string) string {
	// Guard the cast for PostgreSQL 14, which lacks pg_input_is_valid.
	digits := `ltrim(` + expr + `, '0')`
	return `CASE WHEN length(` + digits + `) < 19 OR (length(` + digits + `) = 19 AND ` + digits + ` COLLATE "C" <= '9223372036854775807')` +
		` THEN COALESCE(NULLIF(` + digits + ` COLLATE "C", ''), '0')::bigint END`
}

func validInvestigationCaseSQL() string {
	// The path identifies the report and, for feedback corrections, the feedback row. Guard the
	// casts even after checking the path's shape: a digit sequence may not fit in a bigint.
	return `(d.doc_type <> 'case' OR d.incident_id IS NULL
		OR d.source NOT IN ('` + SourceConfirmed + `', '` + SourceRejected + `')
		OR d.path NOT LIKE '` + confirmedPathPrefix + `%'
		OR EXISTS (
			SELECT 1
			  FROM regexp_match(d.path, '^` + confirmedPathPrefix + `(rejected-|feedback-)?([0-9]+)(?:-([0-9]+))?\.md$') AS p(parts)
			  JOIN investigation_reports rep ON rep.id =
			       ` + bigintOrNullSQL("p.parts[2]") + `
			  LEFT JOIN ai_feedback f ON f.report_id = rep.id AND f.id =
			       ` + bigintOrNullSQL("p.parts[3]") + `
			  LEFT JOIN users u ON u.id = f.user_id
			 WHERE COALESCE(p.parts[1] = 'feedback-', false) = (p.parts[3] IS NOT NULL)
			   AND CASE
			       WHEN p.parts[3] IS NOT NULL THEN NOT f.useful AND f.correction <> ''
			            AND u.role IN ('operator', 'admin') AND (rep.root_cause || rep.no_fault) ~ '[^[:space:]]'
			       WHEN d.source = '` + SourceRejected + `' THEN rep.status = 'rejected' AND rep.review_note ~ '[^[:space:]]'
			       ELSE rep.id = (SELECT latest.id FROM investigation_reports latest
			             WHERE latest.incident_id = rep.incident_id AND latest.status = 'confirmed'
			             ORDER BY latest.reviewed_at DESC, latest.id DESC LIMIT 1)
			   END
		))`
}

func (s sourceScope) args() []any {
	return append([]any{s.kind}, s.attrs.args()...)
}

type semanticInfo struct {
	State        string   `json:"state"`
	Used         bool     `json:"used"`
	Unreliable   bool     `json:"unreliable"`
	Coverage     *float64 `json:"coverage"`
	Pending      int      `json:"pending"`
	Model        string   `json:"model"`
	Reason       string   `json:"reason"`
	Reranked     bool     `json:"reranked"`
	RerankReason string   `json:"rerank_reason"`
}

type cachedIndexStatus struct {
	status indexStatus
	until  time.Time
}

func (m *Module) cachedStatus(ctx context.Context) (indexStatus, error) {
	if cached := m.searchStatus.Load(); cached != nil && m.now().Before(cached.until) {
		return cached.status, nil
	}
	status, err := m.indexStatus(ctx)
	if err == nil {
		m.searchStatus.Store(&cachedIndexStatus{status: status, until: m.now().Add(10 * time.Second)})
	}
	return status, err
}

func semanticStatus(status indexStatus) semanticInfo {
	info := semanticInfo{State: status.State, Reason: status.Reason, RerankReason: "not_configured"}
	if status.State == "off" {
		info.Reason = "not_configured"
		return info
	}
	for _, sp := range status.Spaces {
		if sp.State == "active" {
			coverage := sp.Coverage
			info.Coverage, info.Pending, info.Model = &coverage, int(sp.Counts.Pending), sp.Model
			break
		}
	}
	if info.Reason == "rate_limited" {
		info.Reason = "query_failed"
	}
	return info
}

type queryVectorKey struct {
	spaceID int64
	query   string
}

type queryVectorEntry struct {
	key    queryVectorKey
	vector []float32
}

type queryVectorCache struct {
	mu      sync.Mutex
	entries map[queryVectorKey]*list.Element
	recent  list.List
}

func (c *queryVectorCache) get(key queryVectorKey) ([]float32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry := c.entries[key]; entry != nil {
		c.recent.MoveToFront(entry)
		return entry.Value.(queryVectorEntry).vector, true
	}
	return nil, false
}

func (c *queryVectorCache) put(key queryVectorKey, vector []float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[queryVectorKey]*list.Element)
	}
	if entry := c.entries[key]; entry != nil {
		c.recent.MoveToFront(entry)
		return
	}
	c.entries[key] = c.recent.PushFront(queryVectorEntry{key: key, vector: vector})
	if c.recent.Len() > 1000 {
		last := c.recent.Back()
		delete(c.entries, last.Value.(queryVectorEntry).key)
		c.recent.Remove(last)
	}
}

func (m *Module) queryVector(ctx context.Context, sp embeddingSpace, cfg llm.EmbeddingConfig, query string) ([]float32, error) {
	key := queryVectorKey{spaceID: sp.ID, query: query}
	if vector, ok := m.queryVectors.get(key); ok {
		return vector, nil
	}
	vectors, _, err := cfg.Embedder.Embed(ctx, []string{sp.QueryPrefix + query})
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 || len(vectors[0]) != sp.Dimensions || !normalizeVector(vectors[0]) {
		return nil, &llm.EmbedError{Kind: llm.EmbedMalformed, Detail: "invalid query vector"}
	}
	m.queryVectors.put(key, vectors[0])
	return vectors[0], nil
}

type vectorHit struct {
	documentID int64
	docType    string
	chunk      hitChunk
	similarity float32
}

func vectorLiteral(qvec []float32) string {
	parts := make([]string, len(qvec))
	for i, value := range qvec {
		parts[i] = strconv.FormatFloat(float64(value), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func cosineDistanceSQL(dimensions int) string {
	return fmt.Sprintf(`e.embedding::halfvec(%[1]d) <=> $1::halfvec(%[1]d)`, dimensions)
}

// Joining live chunks both before and after the nearest-neighbor scan applies the search filters
// and respects deletions even when an old embedding is still awaiting collection.
func (m *Module) vectorCandidates(ctx context.Context, sp embeddingSpace, qvec []float32, scope sourceScope, docType string) ([]vectorHit, error) {
	vector := vectorLiteral(qvec)
	tx, err := m.store.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL hnsw.ef_search = 100`); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = relaxed_order`); err != nil {
		return nil, err
	}
	// Space and dimension are database integers. Literals let generic plans use the partial index.
	distance := cosineDistanceSQL(sp.Dimensions)
	filter := scope.condition(2) + ` AND ($7::text = '' OR d.doc_type = $7)`
	rows, err := tx.Query(ctx, `
		WITH near AS (
		 SELECT e.embed_key, `+distance+` AS dist FROM knowledge_embeddings e
		  WHERE e.space_id = `+strconv.FormatInt(sp.ID, 10)+`
		    AND EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		                 WHERE c.embed_key = e.embed_key AND `+filter+`)
		  ORDER BY `+distance+` LIMIT 50)
		SELECT DISTINCT ON (c.document_id) `+documentColumns+`,
		       c.id, c.ordinal, c.heading, c.heading_path, c.section, c.content, c.start_line, c.end_line, 1 - n.dist
		  FROM near n JOIN knowledge_chunks c ON c.embed_key = n.embed_key
		  JOIN knowledge_documents d ON d.id = c.document_id
		 WHERE `+filter+`
		 ORDER BY c.document_id, n.dist, c.ordinal`, append(append([]any{vector}, scope.args()...), docType)...)
	if err != nil {
		return nil, err
	}
	hits := []vectorHit{}
	for rows.Next() {
		var h vectorHit
		c := &h.chunk
		if err := rows.Scan(append(documentFields(&c.document), &c.id, &c.ordinal, &c.heading, &c.headingPath,
			&c.section, &c.content, &c.startLine, &c.endLine, &h.similarity)...); err != nil {
			rows.Close()
			return nil, err
		}
		h.documentID, h.docType = c.document.ID, c.document.Type
		hits = append(hits, h)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].similarity != hits[j].similarity {
			return hits[i].similarity > hits[j].similarity
		}
		return hits[i].documentID < hits[j].documentID
	})
	return hits[:min(50, len(hits))], nil
}

func modelErrorReason(err error) string {
	switch {
	case errors.Is(err, llm.ErrNoModel):
		return "not_configured"
	case errors.Is(err, llm.ErrHostNotConfirmed):
		return "not_confirmed"
	case errors.Is(err, llm.ErrKeyLost):
		return "key_lost"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "timeout"
	default:
		var call *llm.EmbedError
		if errors.As(err, &call) && call.Kind == llm.EmbedTimeout {
			return "timeout"
		}
		return "query_failed"
	}
}

// semanticEmbedding selects the active space and the model that can query it.
func (m *Module) semanticEmbedding(ctx context.Context, status indexStatus, info *semanticInfo) (*embeddingSpace, llm.EmbeddingConfig) {
	if status.State == "off" || status.State == "unavailable" {
		return nil, llm.EmbeddingConfig{}
	}
	var active *embeddingSpace
	for i := range status.Spaces {
		if status.Spaces[i].State == "active" {
			active = &status.Spaces[i].embeddingSpace
			break
		}
	}
	if active == nil {
		info.Reason = "model_changed"
		if status.State == "building" {
			info.Reason = "building" // no space yet: the first round has not run
		}
		return nil, llm.EmbeddingConfig{}
	}
	cfg, err := m.models.Embedding(ctx)
	if err != nil {
		info.Reason = modelErrorReason(err)
		return nil, llm.EmbeddingConfig{}
	}
	// While a new model builds, search stays on the active space, so the query is embedded by the
	// active space's own model (whose host the admin confirmed when that space was made).
	if cfg, err = m.configForSpace(ctx, nil, *active, cfg); err != nil {
		info.State, info.Reason = "unavailable", "model_changed"
		return nil, llm.EmbeddingConfig{}
	}
	return active, cfg
}

func (m *Module) semanticCandidates(ctx context.Context, query, docType string, scope sourceScope, status indexStatus, info *semanticInfo) ([]vectorHit, []vectorHit) {
	active, cfg := m.semanticEmbedding(ctx, status, info)
	if active == nil {
		return nil, nil
	}
	vector, err := m.queryVector(ctx, *active, cfg, query)
	var hits, facets []vectorHit
	if err == nil {
		hits, err = m.vectorCandidates(ctx, *active, vector, scope, docType)
	}
	if err == nil {
		facets = hits
		if docType != "" {
			facets, err = m.vectorCandidates(ctx, *active, vector, scope, "")
		}
	}
	if err != nil {
		info.Reason = modelErrorReason(err)
		m.log.Warn("knowledge vector query failed", "reason", info.Reason)
		return nil, nil
	}
	info.Used, info.Unreliable = true, active.FingerprintMismatchAt != nil
	if !info.Unreliable {
		info.Reason = ""
	} else if info.Reason == "" {
		info.Reason = "fingerprint_mismatch"
	}
	return hits, facets
}

// The request can restrict each stage independently. Only the administrator's
// confirmed models can supply an index or a reranker to the search paths below.
type searchPlan struct {
	index    *indexStatus
	reranker llm.Reranker
	info     semanticInfo
}

func (m *Module) planSearch(ctx context.Context, semantic, rerank bool, offset int) (searchPlan, error) {
	if !semantic && !rerank {
		// Local search does not even need to resolve model configurations.
		return searchPlan{info: semanticInfo{State: "off", Reason: "disabled_by_request", RerankReason: "disabled_by_request"}}, nil
	}
	status, err := m.cachedStatus(ctx)
	if err != nil {
		return searchPlan{}, err
	}
	plan := searchPlan{info: semanticStatus(status)}
	if !semantic {
		plan.info.Reason = "disabled_by_request"
	} else if status.State != "off" && status.State != "unavailable" {
		plan.index = &status
	}
	switch {
	case !rerank:
		plan.info.RerankReason = "disabled_by_request"
		return plan, nil
	case offset >= rerankCandidates:
		// Sorting the head cannot affect this page. Do not send it again.
		plan.info.RerankReason = ""
		return plan, nil
	case m.models == nil:
		return plan, nil
	}
	cfg, err := m.models.Rerank(ctx)
	if err != nil {
		plan.info.RerankReason = modelErrorReason(err)
		if plan.info.RerankReason == "query_failed" {
			plan.info.RerankReason = "failed"
			m.log.Warn("knowledge rerank configuration failed")
		}
		return plan, nil
	}
	plan.reranker, plan.info.RerankReason = cfg.Reranker, ""
	return plan, nil
}

// Reranking scores the first rerankCandidates fused documents, as Open WebUI reranks its top 10.
// The query and passage together are cut to rerankPairTokens, the length the bge rerankers' own
// reference code scores by default (FlagEmbedding max_length=512). Whole chunks (up to about
// 1200 tokens) are too slow where queries run on a CPU: in the evaluation 50 of 56 searches ran
// past the 5-second budget. llama.cpp also refuses, rather than cuts, a pair longer than its batch.
const (
	rerankCandidates = 10
	rerankPairTokens = 512
)

// rerankPassageTokens leaves room for the query and the model's separator tokens.
func rerankPassageTokens(query string) int {
	return max(rerankPairTokens-estimateTokens(query)-8, 128)
}

func (m *Module) rerankOrder(ctx context.Context, reranker llm.Reranker, query string, order []int64, chunks map[int64]hitChunk) (bool, string) {
	if len(order) == 0 {
		return false, ""
	}
	head := order[:min(rerankCandidates, len(order))]
	documents := make([]string, len(head))
	budget := rerankPassageTokens(query)
	for i, id := range head {
		c := chunks[id]
		documents[i], _ = fitInput(embedInput(c.document.Title, c.headingPath, c.content), budget)
	}
	scores, err := reranker.Rerank(ctx, query, documents)
	if err != nil {
		reason := modelErrorReason(err)
		if reason == "query_failed" {
			reason = "failed"
		}
		m.log.Warn("knowledge rerank failed", "reason", reason)
		return false, reason
	}
	score := make(map[int64]float64, len(head))
	for i, id := range head {
		score[id] = scores[i]
	}
	sort.SliceStable(head, func(i, j int) bool { return score[head[i]] > score[head[j]] })
	return true, ""
}

type fusedHit struct {
	documentID              int64
	docType                 string
	keywordRank, vectorRank int
	score                   float64
}

// Each route has one vote. When both match, balance the SQL coverage
// order with passage strength. Only earlier lexical hits can affect this
// score, so a longer candidate list cannot change the passage rank.
// A passage may break a disagreement but must not reverse a preference
// shared by both routes. Equal scores retain the lexical order.
func (h fusedHit) reciprocalScore(keyword []docHit, earlier []fusedHit) float64 {
	rrf := func(rank int) float64 { return 1 / (60 + float64(rank)) }
	if h.keywordRank == 0 {
		return rrf(h.vectorRank)
	}
	if h.vectorRank == 0 {
		return rrf(h.keywordRank)
	}
	match := keyword[h.keywordRank-1]
	passageRank := 1
	ceiling := 2 * rrf(1)
	for i, prior := range earlier {
		if keyword[i].score >= match.score {
			passageRank++
		}
		if prior.vectorRank != 0 && prior.vectorRank < h.vectorRank {
			ceiling = min(ceiling, prior.score)
		}
	}
	return min(ceiling, (rrf(h.keywordRank)+rrf(passageRank))/2+rrf(h.vectorRank))
}

func fuse(keyword []docHit, vectors []vectorHit, minSimilarity float32) []fusedHit {
	// Keep lexical candidates in their original order until scoring is complete.
	out := make([]fusedHit, len(keyword), len(keyword)+len(vectors))
	positions := make(map[int64]int, cap(out))
	for i, h := range keyword {
		positions[h.documentID] = i
		out[i] = fusedHit{documentID: h.documentID, docType: h.docType, keywordRank: i + 1}
	}
	for i, v := range vectors {
		if pos, ok := positions[v.documentID]; ok {
			out[pos].vectorRank = i + 1
		} else if minSimilarity == 0 || v.similarity >= minSimilarity {
			// Only the cosine score can rule out an unrelated vector-only neighbor.
			positions[v.documentID] = len(out)
			out = append(out, fusedHit{documentID: v.documentID, docType: v.docType, vectorRank: i + 1})
		}
	}
	for i, h := range out {
		out[i].score = h.reciprocalScore(keyword, out[:i])
	}
	// A missing rank sorts after every rank from that route.
	rankOrLast := func(rank int) int {
		if rank == 0 {
			return len(keyword) + len(vectors) + 1
		}
		return rank
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.keywordRank != b.keywordRank {
			return rankOrLast(a.keywordRank) < rankOrLast(b.keywordRank)
		}
		return rankOrLast(a.vectorRank) < rankOrLast(b.vectorRank)
	})
	return out
}

func fusedCounts(hits, facetHits []fusedHit) (int, map[string]int) {
	facets := typeCounts()
	for _, h := range facetHits {
		facets[h.docType]++
	}
	return len(hits), facets
}

const hybridCandidateLimit = 200

func (m *Module) hybridSearch(ctx context.Context, query string, q searchQuery, docType string, scope sourceScope, plan searchPlan, waitMS, limit, offset int) (SearchResult, semanticInfo, error) {
	info := plan.info
	if plan.index == nil {
		result, err := m.keywordOnly(ctx, waitMS, query, q, docType, scope, limit, offset, plan.reranker, &info)
		return result, info, err
	}

	candLimit := max(offset+limit, hybridCandidateLimit)
	var (
		vectors, vectorFacets []vectorHit
		semInfo               = info
		km                    keywordMatch
		page                  rankedPage
		allTypes              rankedPage
		kwErr                 error
	)
	eg, gctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		waitCtx, cancel := context.WithTimeout(gctx, time.Duration(waitMS)*time.Millisecond)
		defer cancel()
		vectors, vectorFacets = m.semanticCandidates(waitCtx, query, docType, scope, *plan.index, &semInfo)
		return nil
	})
	eg.Go(func() error {
		var err error
		km, err = m.keywordMatch(gctx, q, docType, scope)
		if err != nil {
			kwErr = err
			return nil
		}
		page, err = m.store.rankDocuments(gctx, km, docType, scope, &candLimit, 0)
		if err != nil {
			kwErr = err
			return nil
		}
		if docType != "" {
			allMatch, err := m.keywordMatch(gctx, q, "", scope)
			if err != nil {
				kwErr = err
				return nil
			}
			allTypes, err = m.store.rankDocuments(gctx, allMatch, "", scope, &candLimit, 0)
			if err != nil {
				kwErr = err
				return nil
			}
		}
		return nil
	})
	_ = eg.Wait()
	info = semInfo
	if !info.Used {
		result, err := m.keywordOnly(ctx, waitMS, query, q, docType, scope, limit, offset, plan.reranker, &info)
		return result, info, err
	}
	if kwErr != nil {
		return SearchResult{}, info, kwErr
	}
	fused := fuse(page.hits, vectors, m.vectorOnlyMinSimilarity)
	facetHits := fused
	if docType != "" {
		facetHits = fuse(allTypes.hits, vectorFacets, m.vectorOnlyMinSimilarity)
	}
	total, facets := fusedCounts(fused, facetHits)
	result := SearchResult{Items: []SearchHit{}, Total: total, Facets: facets, Match: "all", Terms: q.terms, IgnoredKeywords: q.ignored}
	if !page.complete && len(page.hits) > 0 {
		result.Match = "any"
	} else if page.complete && km.fuzzy {
		result.Match = "fuzzy"
	}
	from, to := min(offset, len(fused)), min(offset+limit, len(fused))
	needed := make(map[int64]bool, limit+rerankCandidates)
	for _, h := range fused[from:to] {
		needed[h.documentID] = true
	}
	if plan.reranker != nil {
		for _, h := range fused[:min(rerankCandidates, len(fused))] {
			needed[h.documentID] = true
		}
	}
	var ids []int64
	for _, h := range fused {
		if h.keywordRank > 0 && needed[h.documentID] {
			ids = append(ids, h.documentID)
		}
	}
	chunks := make(map[int64]hitChunk, len(needed))
	if len(ids) > 0 {
		best, err := m.store.bestChunks(ctx, km, ids)
		if err != nil {
			return SearchResult{}, info, err
		}
		chunks = best
	}
	for _, h := range vectors {
		// For a title-only keyword hit the nearest passage by meaning is a better stand-in than the first.
		if c, exists := chunks[h.documentID]; !exists || c.standIn {
			chunks[h.documentID] = h.chunk
		}
	}
	order := make([]int64, len(fused))
	byID := make(map[int64]fusedHit, len(fused))
	for i, h := range fused {
		order[i], byID[h.documentID] = h.documentID, h
	}
	if plan.reranker != nil {
		rerankCtx, cancel := context.WithTimeout(ctx, time.Duration(waitMS)*time.Millisecond)
		info.Reranked, info.RerankReason = m.rerankOrder(rerankCtx, plan.reranker, query, order, chunks)
		cancel()
	}
	for _, id := range order[from:to] {
		c, ok := chunks[id]
		if !ok {
			continue
		}
		h := byID[id]
		via, terms := []string{}, []string(nil)
		if h.keywordRank > 0 {
			via, terms = append(via, "keyword"), km.terms
		}
		if h.vectorRank > 0 {
			via = append(via, "vector")
		}
		result.Items = append(result.Items, m.searchHit(c, terms, via, float32(h.score)))
	}
	return result, info, nil
}

// With no vector route, keep SQL pagination. Optional reranking needs only the first rerankCandidates
// documents; pages beyond that prefix keep their original SQL order.
func (m *Module) keywordOnly(ctx context.Context, waitMS int, query string, q searchQuery, docType string, scope sourceScope, limit, offset int, reranker llm.Reranker, info *semanticInfo) (SearchResult, error) {
	if reranker == nil {
		return m.search(ctx, q, docType, scope, limit, offset)
	}
	km, err := m.keywordMatch(ctx, q, docType, scope)
	if err != nil {
		return SearchResult{}, err
	}
	result, chunks, err := m.keywordPage(ctx, q, km, docType, scope, rerankCandidates, 0)
	if err != nil {
		return SearchResult{}, err
	}
	order := make([]int64, len(result.Items))
	items := make(map[int64]SearchHit, len(result.Items))
	for i, item := range result.Items {
		order[i], items[item.Document.ID] = item.Document.ID, item
	}
	var tailItems []SearchHit
	if offset+limit > rerankCandidates {
		tailOffset := max(rerankCandidates, offset)
		tail, _, err := m.keywordPage(ctx, q, km, docType, scope, offset+limit-tailOffset, tailOffset)
		if err != nil {
			return SearchResult{}, err
		}
		tailItems = tail.Items
	}
	rerankCtx, cancel := context.WithTimeout(ctx, time.Duration(waitMS)*time.Millisecond)
	info.Reranked, info.RerankReason = m.rerankOrder(rerankCtx, reranker, query, order, chunks)
	cancel()
	result.Items = []SearchHit{}
	from, to := min(offset, len(order)), min(offset+limit, len(order))
	for _, id := range order[from:to] {
		result.Items = append(result.Items, items[id])
	}
	result.Items = append(result.Items, tailItems...)
	return result, nil
}
