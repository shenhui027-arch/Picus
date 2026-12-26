package telemetry

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/config"
)

const (
	esPITKeepAlive     = "1m"
	esPITCloseTimeout  = 2 * time.Second
	esMaxDocIDLen      = 512
	esDefaultCtxLines  = 10
	esMaxCtxLines      = 50
	esDefaultCtxWindow = 60
	esMaxCtxWindow     = 300
)

// LogRecordRef is the immutable provenance reference carried on every ES/OpenSearch log hit so
// original documents can always be fetched directly via GET /{index}/_doc/{doc_id} even after a
// pagination PIT has expired.
type LogRecordRef struct {
	Source      string `json:"source"`
	Index       string `json:"index"`
	DocID       string `json:"doc_id"`
	Timestamp   string `json:"timestamp,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// LogShardError describes one shard failure returned by Elasticsearch or OpenSearch.
type LogShardError struct {
	Index  string `json:"index,omitempty"`
	Shard  int    `json:"shard"`
	Node   string `json:"node,omitempty"`
	Type   string `json:"type,omitempty"`
	Reason string `json:"reason"`
}

// LogCoverage surfaces explicit completeness and failure semantics so callers never confuse shard
// failures, timeouts, or missing permissions with verified zero hits.
type LogCoverage struct {
	Status           string          `json:"status"` // "complete", "partial_shards_failed", "forbidden", "timeout", "unreachable"
	Complete         bool            `json:"complete"`
	TimedOut         bool            `json:"timed_out,omitempty"`
	ShardsTotal      int             `json:"shards_total"`
	ShardsSuccessful int             `json:"shards_successful"`
	ShardsSkipped    int             `json:"shards_skipped,omitempty"`
	ShardsFailed     int             `json:"shards_failed"`
	ShardErrors      []LogShardError `json:"shard_errors,omitempty"`
	ErrorCode        string          `json:"error_code,omitempty"`
	Error            string          `json:"error,omitempty"`
}

type esStoreResolved struct {
	kind      string // "elasticsearch" or "opensearch"
	source    source
	component config.Component
	cfg       config.LogSourceConfig
}

type esCursorPayload struct {
	esLogPosition
	Version     int           `json:"v"`
	SourceID    string        `json:"src"`
	Engine      string        `json:"eng"`
	Environment string        `json:"env"`
	Fingerprint string        `json:"fp"`
	PITID       string        `json:"pit"`
	PITShards   *esShardsMeta `json:"shards,omitempty"`
	StartNs     int64         `json:"st"`
	EndNs       int64         `json:"en"`
}

type esLogPosition struct {
	SearchAfter []json.RawMessage `json:"sa"`
	TieKey      string            `json:"tie,omitempty"`
}

type esShardsMeta struct {
	Total      int `json:"total"`
	Successful int `json:"successful"`
	Skipped    int `json:"skipped"`
	Failed     int `json:"failed"`
	Failures   []struct {
		Shard  int    `json:"shard"`
		Index  string `json:"index"`
		Node   string `json:"node"`
		Reason struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
		} `json:"reason"`
	} `json:"failures"`
}

type esSearchHit struct {
	Index       string            `json:"_index"`
	ID          string            `json:"_id"`
	SeqNo       *int64            `json:"_seq_no"`
	PrimaryTerm int64             `json:"_primary_term"`
	Source      map[string]any    `json:"_source"`
	Fields      map[string][]any  `json:"fields"`
	Sort        []json.RawMessage `json:"sort"`
}

type esSearchResponse struct {
	PitID    string       `json:"pit_id"`
	TimedOut bool         `json:"timed_out"`
	Shards   esShardsMeta `json:"_shards"`
	Hits     struct {
		Total struct {
			Value    int64  `json:"value"`
			Relation string `json:"relation"`
		} `json:"total"`
		Hits []esSearchHit `json:"hits"`
	} `json:"hits"`
	Aggregations map[string]esAggregation `json:"aggregations"`
}

type esLogPage struct {
	Items       []logItem
	HitsTotal   int64
	NextCursor  string
	SourceLabel string
	SourceKind  string
	Engine      string
	Environment string
	Coverage    LogCoverage
}

var (
	errESForbidden  = errors.New("log store forbidden")
	errESCursorGone = errors.New("log pagination cursor expired")
)

func (m *Module) resolveESStore(requestedSource, requestedEnv string) (esStoreResolved, error) {
	reqSrc := strings.ToLower(strings.TrimSpace(requestedSource))
	reqEnv := strings.TrimSpace(requestedEnv)
	if !config.ValidLogEnvironment(reqEnv) {
		return esStoreResolved{}, badRequest("telemetry.invalid_environment", "environment 参数格式不正确")
	}

	loadKind := func(kind string) (esStoreResolved, bool) {
		src := elasticsearchSource
		if kind == "opensearch" {
			src = opensearchSource
		}
		comp := m.source(src.name)
		if comp.URL == "" {
			return esStoreResolved{}, false
		}
		cfg := config.LogSourceConfig{Engine: kind}
		if comp.LogSource != nil {
			cfg = *comp.LogSource
			if cfg.Engine == "" {
				cfg.Engine = kind
			}
		}
		return esStoreResolved{kind: kind, source: src, component: comp, cfg: cfg}, true
	}

	var chosen esStoreResolved
	switch reqSrc {
	case "elasticsearch", "opensearch":
		var ok bool
		chosen, ok = loadKind(reqSrc)
		if !ok {
			src := elasticsearchSource
			if reqSrc == "opensearch" {
				src = opensearchSource
			}
			return esStoreResolved{}, &userError{
				status:  http.StatusServiceUnavailable,
				code:    "telemetry." + reqSrc + "_not_configured",
				message: fmt.Sprintf("没有配置 %s 的地址，请到「设置 → 数据源」填写", src.name),
			}
		}
	case "":
		// Auto-select: prefer a configured ES/OS source whose bound environment matches reqEnv.
		candidates := make([]esStoreResolved, 0, 2)
		for _, k := range []string{"elasticsearch", "opensearch"} {
			if st, ok := loadKind(k); ok {
				candidates = append(candidates, st)
			}
		}
		if len(candidates) == 0 {
			return esStoreResolved{}, &userError{
				status:  http.StatusServiceUnavailable,
				code:    "telemetry.elasticsearch_not_configured",
				message: "没有配置 Elasticsearch 或 OpenSearch 日志数据源，请到「设置 → 数据源」填写",
			}
		}
		if reqEnv != "" {
			for _, st := range candidates {
				if st.cfg.Environment == reqEnv {
					chosen = st
					break
				}
			}
			if chosen.kind == "" {
				for _, st := range candidates {
					if st.cfg.Environment == "" {
						chosen = st
						break
					}
				}
			}
			if chosen.kind == "" {
				return esStoreResolved{}, &userError{
					status:  http.StatusBadRequest,
					code:    "telemetry.environment_mismatch",
					message: fmt.Sprintf("没有绑定到环境 %q 的日志数据源", reqEnv),
					params:  map[string]any{"environment": reqEnv},
				}
			}
		} else {
			chosen = candidates[0]
		}
	default:
		return esStoreResolved{}, badRequest("telemetry.invalid_log_source", "source 必须是 loki、elasticsearch 或 opensearch")
	}

	// Enforce strict environment isolation when datasource is bound to an environment.
	if chosen.cfg.Environment != "" && reqEnv != "" && chosen.cfg.Environment != reqEnv {
		return esStoreResolved{}, &userError{
			status:  http.StatusBadRequest,
			code:    "telemetry.environment_mismatch",
			message: fmt.Sprintf("数据源 %s 绑定在环境 %q，不能跨环境查询 %q", chosen.source.name, chosen.cfg.Environment, reqEnv),
			params:  map[string]any{"source": chosen.kind, "bound_environment": chosen.cfg.Environment, "requested_environment": reqEnv},
		}
	}
	return chosen, nil
}

// shouldUseESLogs decides whether an existing log endpoint should route to ES/OpenSearch rather than Loki.
func (m *Module) shouldUseESLogs(r *http.Request) bool {
	q := r.URL.Query()
	src := strings.ToLower(strings.TrimSpace(q.Get("source")))
	if src == "elasticsearch" || src == "opensearch" {
		return true
	}
	if src == "loki" {
		return false
	}
	lokiConfigured := m.source(lokiSource.name).URL != ""
	esComp := m.source(elasticsearchSource.name)
	osComp := m.source(opensearchSource.name)
	env := strings.TrimSpace(q.Get("environment"))
	if env != "" {
		if esComp.URL != "" && esComp.LogSource != nil && esComp.LogSource.Environment == env {
			return true
		}
		if osComp.URL != "" && osComp.LogSource != nil && osComp.LogSource.Environment == env {
			return true
		}
	}
	return !lokiConfigured && (esComp.URL != "" || osComp.URL != "")
}

func (m *Module) esQueryFingerprint(store esStoreResolved, indices []string, f esQueryFilter, order string) string {
	// The PIT belongs to the original endpoint and mapping. A settings save
	// can replace either without changing the public source kind.
	f.Indices = indices
	f.Environment = cmp.Or(f.Environment, store.cfg.Environment)
	f.Start, f.End = f.Start.UTC(), f.End.UTC()
	data, _ := json.Marshal(struct {
		Source   string
		Endpoint string
		Revision uint64
		Config   config.LogSourceConfig
		Filter   esQueryFilter
		Order    string
	}{store.kind, store.component.URL, store.component.Revision, store.cfg, f, order})
	sum := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

func (m *Module) encodeESCursor(p esCursorPayload) string {
	if len(m.cursorKey) == 0 {
		return ""
	}
	p.Version = 1
	raw, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, m.cursorKey)
	_, _ = mac.Write(raw)
	sig := mac.Sum(nil)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (m *Module) decodeESCursor(token string) (esCursorPayload, error) {
	var p esCursorPayload
	payloadPart, sigPart, ok := strings.Cut(token, ".")
	if len(m.cursorKey) == 0 || !ok || payloadPart == "" || sigPart == "" {
		return p, invalidCursor()
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(payloadPart)
	if err != nil || len(raw) == 0 {
		return p, invalidCursor()
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(sigPart)
	if err != nil {
		return p, invalidCursor()
	}
	mac := hmac.New(sha256.New, m.cursorKey)
	_, _ = mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return p, invalidCursor()
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, invalidCursor()
	}
	if p.Version != 1 || p.PITID == "" || len(p.SearchAfter) == 0 {
		return p, invalidCursor()
	}
	return p, nil
}

// esRequestJSON sends an HTTP request to ES/OpenSearch using the module's SSRF-safe client and
// scoped Authorization transport, preserving JSON numbers cleanly when decoding.
func (m *Module) esRequestJSON(ctx context.Context, store config.Component, method, path string, payload any, out any) (int, []byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	target := strings.TrimRight(store.URL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.httpClient(store, defaultTransport).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, m.maxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return resp.StatusCode, nil, ctx.Err()
		}
		return resp.StatusCode, nil, err
	}
	if int64(len(raw)) > m.maxBody {
		return resp.StatusCode, nil, errResponseTooLarge
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return resp.StatusCode, raw, fmt.Errorf("%w: status %d: %s", errESForbidden, resp.StatusCode, string(raw))
	}
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, raw, &statusError{status: resp.StatusCode, body: string(raw)}
	}
	if out != nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(out); err != nil {
			return resp.StatusCode, raw, &badResponseError{err}
		}
		if result, ok := out.(*esSearchResponse); ok {
			if result.Hits.Hits == nil {
				return resp.StatusCode, raw, &badResponseError{errors.New("missing hits.hits in log search response")}
			}
			for i := range result.Shards.Failures {
				reason := &result.Shards.Failures[i].Reason
				reason.Reason = redactAuth(reason.Reason, store.AuthHeader)
			}
		}
	}
	return resp.StatusCode, raw, nil
}

func escapeIndicesPath(indices []string) string {
	escaped := make([]string, len(indices))
	for i, idx := range indices {
		escaped[i] = url.PathEscape(idx)
	}
	return strings.Join(escaped, ",")
}

func (m *Module) openPIT(ctx context.Context, store esStoreResolved, indices []string) (string, *esShardsMeta, error) {
	path := "/" + escapeIndicesPath(indices)
	if store.cfg.Engine == "opensearch" {
		path += "/_search/point_in_time?keep_alive=" + esPITKeepAlive
	} else {
		path += "/_pit?keep_alive=" + esPITKeepAlive
	}
	var resp struct {
		ID     string        `json:"id"`
		PitID  string        `json:"pit_id"`
		Shards *esShardsMeta `json:"_shards"`
	}
	if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodPost, path, nil, &resp); err != nil {
		return "", nil, err
	}
	pitID := cmp.Or(resp.ID, resp.PitID)
	if pitID == "" {
		return "", nil, &badResponseError{errors.New("cluster did not return a point-in-time id")}
	}
	return pitID, resp.Shards, nil
}

func (m *Module) closePIT(store esStoreResolved, pitID string) {
	if pitID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), esPITCloseTimeout)
	defer cancel()
	if store.cfg.Engine == "opensearch" {
		_, _, _ = m.esRequestJSON(ctx, store.component, http.MethodDelete, "/_search/point_in_time", map[string]any{"pit_id": []string{pitID}}, nil)
		return
	}
	_, _, _ = m.esRequestJSON(ctx, store.component, http.MethodDelete, "/_pit", map[string]any{"id": pitID}, nil)
}

func isPITExpiredError(err error) bool {
	var st *statusError
	if !errors.As(err, &st) {
		return false
	}
	if st.status != http.StatusNotFound && st.status != http.StatusBadRequest && st.status != http.StatusGone {
		return false
	}
	lower := strings.ToLower(st.body)
	return strings.Contains(lower, "search_context_missing") ||
		strings.Contains(lower, "point_in_time") ||
		strings.Contains(lower, "no search context found") ||
		strings.Contains(lower, "pit")
}

func buildCoverage(resp esSearchResponse, pitShards *esShardsMeta) LogCoverage {
	shards := resp.Shards
	if pitShards != nil && pitShards.Failed > 0 && shards.Failed == 0 {
		shards = *pitShards
	}
	cov := LogCoverage{
		Status:           "complete",
		Complete:         true,
		TimedOut:         resp.TimedOut,
		ShardsTotal:      shards.Total,
		ShardsSuccessful: shards.Successful,
		ShardsSkipped:    shards.Skipped,
		ShardsFailed:     shards.Failed,
	}
	for _, fail := range shards.Failures {
		cov.ShardErrors = append(cov.ShardErrors, LogShardError{
			Index:  fail.Index,
			Shard:  fail.Shard,
			Node:   fail.Node,
			Type:   fail.Reason.Type,
			Reason: fail.Reason.Reason,
		})
	}
	switch {
	case resp.TimedOut:
		cov.Status = "timeout"
		cov.Complete = false
	case shards.Failed > 0:
		cov.Status = "partial_shards_failed"
		cov.Complete = false
	}
	return cov
}

func (h esSearchHit) tieKey() string {
	return h.Index + "\x00" + h.ID
}

func sameESPosition(a, b []json.RawMessage) bool {
	return len(a) == 2 && len(b) == 2 && bytes.Equal(a[0], b[0]) && bytes.Equal(a[1], b[1])
}

func orderOpenSearchTies(hits []esSearchHit, pos esLogPosition, order string) []esSearchHit {
	compare := func(a, b string) int {
		if order == "desc" {
			return strings.Compare(b, a)
		}
		return strings.Compare(a, b)
	}
	for i := 0; i < len(hits); {
		j := i + 1
		for j < len(hits) && sameESPosition(hits[i].Sort, hits[j].Sort) {
			j++
		}
		if j > i+1 {
			slices.SortFunc(hits[i:j], func(a, b esSearchHit) int {
				return compare(a.tieKey(), b.tieKey())
			})
		}
		i = j
	}
	for pos.TieKey != "" && len(hits) > 0 && sameESPosition(hits[0].Sort, pos.SearchAfter) && compare(hits[0].tieKey(), pos.TieKey) <= 0 {
		hits = hits[1:]
	}
	return hits
}

// OpenSearch 2.19 has no _shard_doc. Inside a PIT, _doc is unique per shard,
// so only hits from different shards can tie. Order each such group locally
// by (index, id) without enabling fielddata on _id.
func (m *Module) searchESHits(ctx context.Context, store esStoreResolved, pit *string, query map[string]any, order string, limit int, pos esLogPosition, lookahead, trackTotal bool) (esSearchResponse, error) {
	os := store.cfg.Engine == "opensearch"
	docField := "_shard_doc"
	if os {
		docField = "_doc"
	}
	size := limit
	if lookahead {
		size++
	}
	body := map[string]any{
		"query":            query,
		"track_total_hits": trackTotal,
		"fields":           esFieldsToFetch(store.cfg, nil),
		"sort": []any{
			map[string]any{store.cfg.EffectiveFields().Timestamp: map[string]any{"order": order, "numeric_type": "date_nanos"}},
			map[string]any{docField: order},
		},
	}
	if len(pos.SearchAfter) > 0 {
		body["search_after"] = pos.SearchAfter
	}
	if os && pos.TieKey != "" {
		// Re-read the boundary group, including the anchor, in either direction.
		doc, err := strconv.ParseInt(string(pos.SearchAfter[1]), 10, 32)
		if err != nil {
			return esSearchResponse{}, &badResponseError{errors.New("invalid OpenSearch _doc sort value")}
		}
		if order == "asc" {
			doc--
		} else {
			doc++
		}
		body["search_after"] = []any{pos.SearchAfter[0], doc}
		size++
	}

	for {
		body["size"] = size
		body["pit"] = map[string]any{"id": *pit, "keep_alive": esPITKeepAlive}
		var resp esSearchResponse
		if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodPost, "/_search", body, &resp); err != nil {
			return esSearchResponse{}, err
		}
		if resp.PitID != "" {
			*pit = resp.PitID
		}
		if !os || !lookahead {
			return resp, nil
		}

		hits := orderOpenSearchTies(resp.Hits.Hits, pos, order)
		// A full response may end mid-group. Never page past unseen members.
		if len(resp.Hits.Hits) < size || len(hits) > limit && !sameESPosition(hits[limit-1].Sort, hits[len(hits)-1].Sort) {
			resp.Hits.Hits = hits[:min(len(hits), limit+1)]
			return resp, nil
		}
		// Grow only the extra rows geometrically, up to the default result window.
		const maxWindow = 10000
		if size >= maxWindow {
			return esSearchResponse{}, &badResponseError{errors.New("OpenSearch log tie exceeds result window")}
		}
		size = min(maxWindow, size+max(4, size-limit))
	}
}

// Multi-fields and aliases need not have a corresponding key in _source.
// Searches also need the default timestamp. After a GET, supplement only
// explicitly configured paths that were missing in that document.
func esFieldsToFetch(cfg config.LogSourceConfig, source map[string]any) []string {
	f := cfg.Fields
	if source == nil {
		f.Timestamp = cfg.EffectiveFields().Timestamp
	}
	var paths []string
	for _, path := range []string{f.Timestamp, f.Environment, f.Service, f.Host, f.Level, f.TraceID, f.Message} {
		if path == "" || slices.Contains(paths, path) {
			continue
		}
		if v, _ := lookupField(source, path); v == nil {
			paths = append(paths, path)
		}
	}
	return paths
}

// searchESPage runs a bounded PIT + search_after query against ES 7.17/8.19 or OpenSearch 2.19.
// When keepPITForCursor is false, the PIT is always closed before returning.
func (m *Module) searchESPage(ctx context.Context, store esStoreResolved, f esQueryFilter, limit int, order, cursorToken string, keepPITForCursor bool) (esLogPage, error) {
	indices, err := resolveAllowedIndices(f.Indices, store.cfg.Indices)
	if err != nil {
		return esLogPage{}, err
	}
	if order != "asc" {
		order = "desc"
	}
	effectiveEnv := cmp.Or(f.Environment, store.cfg.Environment)

	var pitID string
	var position esLogPosition
	var pitShards *esShardsMeta
	if cursorToken != "" {
		cur, err := m.decodeESCursor(cursorToken)
		if err != nil {
			return esLogPage{}, err
		}
		if f.defaultStart {
			f.Start = time.Unix(0, cur.StartNs)
		}
		if f.defaultEnd {
			f.End = time.Unix(0, cur.EndNs)
		}
		if cur.Fingerprint != m.esQueryFingerprint(store, indices, f, order) {
			return esLogPage{}, invalidCursor()
		}
		pitID, pitShards = cur.PITID, cur.PITShards
		position = cur.esLogPosition
	} else {
		pitID, pitShards, err = m.openPIT(ctx, store, indices)
		if err != nil {
			return esLogPage{}, err
		}
	}

	activePIT := pitID
	keepOpen := false
	defer func() {
		if !keepOpen && activePIT != "" {
			m.closePIT(store, activePIT)
		}
	}()

	resp, err := m.searchESHits(ctx, store, &activePIT, buildESBoolQuery(store.cfg, f), order, limit, position, keepPITForCursor, true)
	if err != nil {
		if cursorToken != "" && isPITExpiredError(err) {
			activePIT = "" // already expired on server
			return esLogPage{}, errESCursorGone
		}
		return esLogPage{}, err
	}

	hits := resp.Hits.Hits
	hasMore := keepPITForCursor && len(hits) > limit
	if hasMore {
		hits = hits[:limit]
	}

	items := make([]logItem, 0, len(hits))
	for _, h := range hits {
		item, ok := extractESLogItem(store, h, effectiveEnv)
		if !ok {
			continue
		}
		items = append(items, item)
	}

	coverage := buildCoverage(resp, pitShards)
	nextCursor := ""
	if hasMore && len(hits) > 0 && len(hits[len(hits)-1].Sort) > 0 {
		// A partial PIT stays partial on every page. Carry counts, never raw shard errors.
		if pitShards != nil && pitShards.Failed > 0 {
			pitShards.Failures = nil
		} else {
			pitShards = nil
		}
		last := hits[len(hits)-1]
		next := esLogPosition{SearchAfter: last.Sort}
		if store.cfg.Engine == "opensearch" && sameESPosition(last.Sort, resp.Hits.Hits[limit].Sort) {
			next.TieKey = last.tieKey()
		}
		nextCursor = m.encodeESCursor(esCursorPayload{
			esLogPosition: next,
			SourceID:      store.kind,
			Engine:        store.cfg.Engine,
			Environment:   effectiveEnv,
			Fingerprint:   m.esQueryFingerprint(store, indices, f, order),
			PITShards:     pitShards,
			PITID:         activePIT,
			StartNs:       f.Start.UnixNano(),
			EndNs:         f.End.UnixNano(),
		})
		keepOpen = nextCursor != ""
	}

	return esLogPage{
		Items:       items,
		HitsTotal:   resp.Hits.Total.Value,
		NextCursor:  nextCursor,
		SourceLabel: cmp.Or(store.component.Label, store.source.name),
		SourceKind:  store.kind,
		Engine:      store.cfg.Engine,
		Environment: effectiveEnv,
		Coverage:    coverage,
	}, nil
}

func (h esSearchHit) fieldString(path string) string {
	if v, _ := lookupField(h.Source, path); v != nil {
		return esFieldString(v)
	}
	if values := h.Fields[path]; len(values) > 0 {
		return esFieldString(values[0])
	}
	return ""
}

// A term query can match just one member of an array. Never assign such a
// document to a single environment unless all available values agree.
func (h esSearchHit) environment(path string) (string, bool) {
	var env string
	values := h.Fields[path]
	if v, _ := lookupField(h.Source, path); v != nil {
		if list, ok := v.([]any); ok {
			if len(list) == 0 {
				return "", false
			}
			values = append(values, list...)
		} else {
			env = esFieldString(v)
			if env == "" {
				return "", false
			}
		}
	}
	for _, value := range values {
		s := esFieldString(value)
		if s == "" || env != "" && env != s {
			return "", false
		}
		env = s
	}
	return env, true
}

func extractESLogItem(store esStoreResolved, h esSearchHit, effectiveEnv string) (logItem, bool) {
	fields := store.cfg.EffectiveFields()
	docEnv, valid := h.environment(fields.Environment)
	if store.cfg.Fields.Environment == "" {
		deployment, ok := h.environment("deployment.environment")
		valid = valid && ok && (deployment == "" || deployment == effectiveEnv)
		docEnv = cmp.Or(docEnv, deployment, store.cfg.Environment)
	}
	if effectiveEnv != "" && (!valid || docEnv != effectiveEnv) {
		return logItem{}, false
	}
	srcTS, _ := lookupField(h.Source, fields.Timestamp)
	var sortFirst json.RawMessage
	if len(h.Sort) > 0 {
		sortFirst = h.Sort[0]
	}
	rawTS, ns := parseESTimestamp(srcTS, h.Fields[fields.Timestamp], sortFirst)
	msg := h.fieldString(fields.Message)
	if msg == "" && h.Source != nil {
		if encoded, err := json.Marshal(h.Source); err == nil {
			msg = string(encoded)
		}
	}
	svc := h.fieldString(fields.Service)
	lvl := normalizeESLevel(h.fieldString(fields.Level), msg)
	host := h.fieldString(fields.Host)
	traceID := strings.ToLower(strings.TrimSpace(h.fieldString(fields.TraceID)))
	if traceID != "" && (!traceIDPattern.MatchString(traceID) || strings.Trim(traceID, "0") == "") {
		traceID = ""
	}
	if traceID == "" {
		traceID = logTraceID(nil, nil, msg)
	}

	labels := map[string]string{
		"_index": h.Index,
		"_id":    h.ID,
	}
	if svc != "" {
		labels["service_name"] = svc
	}
	if lvl != "" {
		labels["level"] = lvl
	}
	if host != "" {
		labels["host"] = host
	}
	if docEnv != "" {
		labels["environment"] = docEnv
	}
	if traceID != "" {
		labels["trace_id"] = traceID
	}

	ref := &LogRecordRef{
		Source:      store.kind,
		Index:       h.Index,
		DocID:       h.ID,
		Timestamp:   rawTS,
		Environment: docEnv,
	}
	return logItem{
		Time:        nsToMs(ns),
		Timestamp:   rawTS,
		NS:          strconv.FormatInt(ns, 10),
		Line:        msg,
		Level:       lvl,
		Service:     svc,
		Host:        host,
		Environment: docEnv,
		Labels:      labels,
		TraceID:     traceID,
		RecordRef:   ref,
		ns:          ns,
	}, true
}
