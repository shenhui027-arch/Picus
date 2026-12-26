package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"picus/internal/httpapi"
)

type esRecordResult struct {
	Available bool
	Reason    string
	RecordRef LogRecordRef
	Item      *logItem
	Document  map[string]any
	Coverage  LogCoverage
}

// fetchESRecord retrieves an exact original document directly by index + doc_id via GET /{index}/_doc/{doc_id}.
// It never relies on PIT and never substitutes a fresh search result if the document was purged.
func (m *Module) fetchESRecord(ctx context.Context, store esStoreResolved, index, docID, requestedEnv string) (esRecordResult, error) {
	if !indexMatchesAllowlist(index, store.cfg.Indices) {
		return esRecordResult{}, &userError{
			status:  http.StatusForbidden,
			code:    "telemetry.index_not_allowed",
			message: fmt.Sprintf("索引 %q 不在允许查询的白名单范围内", index),
			params:  map[string]any{"index": index},
		}
	}
	if docID == "" || len(docID) > esMaxDocIDLen || strings.ContainsAny(docID, "/\\\r\n") {
		return esRecordResult{}, badRequest("telemetry.invalid_doc_id", "doc_id 格式不正确")
	}

	effectiveEnv := cmp.Or(requestedEnv, store.cfg.Environment)
	ref := LogRecordRef{
		Source:      store.kind,
		Index:       index,
		DocID:       docID,
		Environment: effectiveEnv,
	}
	coverage := LogCoverage{Status: "complete", Complete: true}
	unavailable := func() esRecordResult {
		return esRecordResult{Reason: "record_unavailable", RecordRef: ref, Coverage: coverage}
	}
	path := "/" + url.PathEscape(index) + "/_doc/" + url.PathEscape(docID)
	var docResp struct {
		esSearchHit
		Found bool `json:"found"`
	}
	_, _, err := m.esRequestJSON(ctx, store.component, http.MethodGet, path, nil, &docResp)
	if err != nil {
		var st *statusError
		if errors.As(err, &st) && st.status == http.StatusNotFound {
			return unavailable(), nil
		}
		return esRecordResult{}, err
	}
	if !docResp.Found || docResp.Source == nil {
		return unavailable(), nil
	}
	hit := docResp.esSearchHit
	hit.Index, hit.ID = cmp.Or(hit.Index, index), cmp.Or(hit.ID, docID)
	if hit.Index != index || hit.ID != docID {
		return unavailable(), nil
	}

	// GET is real-time, while search may still see an older document. Only
	// supplement missing mappings from the exact same revision, never its source.
	if missing := esFieldsToFetch(store.cfg, hit.Source); len(missing) > 0 {
		if hit.SeqNo == nil || *hit.SeqNo < 0 || hit.PrimaryTerm <= 0 {
			return unavailable(), nil
		}
		filters := []any{map[string]any{"term": map[string]any{"_id": docID}}}
		if field := store.cfg.Fields.Environment; field != "" && effectiveEnv != "" {
			filters = append(filters, map[string]any{"term": map[string]any{field: effectiveEnv}})
		}
		body := map[string]any{
			"size": 1, "_source": false, "seq_no_primary_term": true, "fields": missing,
			"query": map[string]any{"bool": map[string]any{"filter": filters}},
		}
		var resp esSearchResponse
		if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodPost, "/"+url.PathEscape(index)+"/_search", body, &resp); err != nil {
			return esRecordResult{}, err
		}
		coverage = buildCoverage(resp, nil)
		if !coverage.Complete {
			return unavailable(), nil
		}
		if len(resp.Hits.Hits) == 1 {
			mapped := resp.Hits.Hits[0]
			if mapped.Index != index || mapped.ID != docID ||
				mapped.SeqNo == nil || *mapped.SeqNo != *hit.SeqNo || mapped.PrimaryTerm != hit.PrimaryTerm {
				return unavailable(), nil
			}
			hit.Fields = mapped.Fields
		} else if effectiveEnv == "" || !slices.Contains(missing, store.cfg.Fields.Environment) {
			return unavailable(), nil
		}
	}
	item, ok := extractESLogItem(store, hit, effectiveEnv)
	if !ok {
		return esRecordResult{}, &userError{
			status:  http.StatusForbidden,
			code:    "telemetry.environment_mismatch",
			message: "目标记录属于其他环境，禁止跨环境读取",
		}
	}
	return esRecordResult{
		Available: true,
		RecordRef: *item.RecordRef,
		Item:      &item,
		Document:  docResp.Source,
		Coverage:  coverage,
	}, nil
}

type esContextResult struct {
	Anchor            *logItem    `json:"anchor,omitempty"`
	Before            []logItem   `json:"before"`
	SameTime          []logItem   `json:"same_time"`
	SameTimeTruncated bool        `json:"same_time_truncated,omitempty"`
	After             []logItem   `json:"after"`
	WindowSeconds     int         `json:"window_seconds"`
	Coverage          LogCoverage `json:"coverage"`
}

// Use the indexed timestamp, since _source may preserve precision the index discarded.
func esContextTime(hit esSearchHit) (int64, error) {
	if len(hit.Sort) == 2 && string(hit.Sort[1]) != "null" {
		if _, ns, ok := parseRawTimestamp(hit.Sort[0]); ok {
			return ns, nil
		}
	}
	return 0, &badResponseError{errors.New("invalid log context sort values")}
}

// fetchESContext fetches bounded surrounding log lines (same service/host/environment) around an
// anchor record using a single short-lived PIT that is always closed before return.
func (m *Module) fetchESContext(ctx context.Context, store esStoreResolved, anchor logItem, beforeN, afterN, windowSec int) (esContextResult, error) {
	if windowSec <= 0 {
		windowSec = esDefaultCtxWindow
	}
	windowSec = min(windowSec, esMaxCtxWindow)
	beforeN = max(0, min(beforeN, esMaxCtxLines))
	afterN = max(0, min(afterN, esMaxCtxLines))

	result := esContextResult{
		Anchor: &anchor, Before: []logItem{}, After: []logItem{}, SameTime: []logItem{},
		WindowSeconds: windowSec, Coverage: LogCoverage{Status: "complete", Complete: true},
	}
	if beforeN == 0 && afterN == 0 {
		return result, nil
	}
	if anchor.RecordRef == nil {
		return esContextResult{}, badRequest("telemetry.record_ref_required", "读取日志上下文需要提供 index 和 doc_id")
	}

	indices, err := resolveAllowedIndices(nil, store.cfg.Indices)
	if err != nil {
		return esContextResult{}, err
	}
	anchorTime := time.Unix(0, anchor.ns).UTC()
	win := time.Duration(windowSec) * time.Second

	pitID, pitShards, err := m.openPIT(ctx, store, indices)
	if err != nil {
		return esContextResult{}, err
	}
	activePIT := pitID
	defer func() { m.closePIT(store, activePIT) }()

	fields := store.cfg.EffectiveFields()
	effectiveEnv := cmp.Or(anchor.Environment, store.cfg.Environment)
	query := buildESBoolQuery(store.cfg, esQueryFilter{
		Start: anchorTime.Add(-win), End: anchorTime.Add(win),
		Service: anchor.Service, Host: anchor.Host, Environment: effectiveEnv,
	})
	search := func(filter map[string]any, order string, size int, after []json.RawMessage) ([]esSearchHit, error) {
		body := map[string]any{
			"size":             size,
			"pit":              map[string]any{"id": activePIT, "keep_alive": esPITKeepAlive},
			"query":            filter,
			"track_total_hits": false,
			"fields":           esFieldsToFetch(store.cfg, nil),
			"sort":             esLogSort(fields.Timestamp, order),
		}
		if len(after) > 0 {
			body["search_after"] = after
		}
		var resp esSearchResponse
		if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodPost, "/_search", body, &resp); err != nil {
			return nil, err
		}
		if resp.PitID != "" {
			activePIT = resp.PitID
		}
		result.Coverage = MergeLogCoverage(result.Coverage, buildCoverage(resp, pitShards))
		return resp.Hits.Hits, nil
	}

	// _shard_doc only identifies a record inside this PIT. Resolve the exact anchor here
	// instead of reusing a cursor from the initial search or comparing document IDs.
	ref := anchor.RecordRef
	hits, err := search(map[string]any{"bool": map[string]any{"filter": []any{
		query,
		map[string]any{"term": map[string]any{"_index": ref.Index}},
		map[string]any{"term": map[string]any{"_id": ref.DocID}},
	}}}, "asc", 1, nil)
	if err != nil {
		return esContextResult{}, err
	}
	if len(hits) == 0 && !result.Coverage.Complete {
		return result, nil
	}
	if len(hits) != 1 || hits[0].Index != ref.Index || hits[0].ID != ref.DocID {
		return esContextResult{}, &userError{status: http.StatusConflict, code: "telemetry.context_anchor_unavailable", message: "当前日志快照中无法定位原始记录，请重新查询"}
	}
	position := hits[0].Sort
	indexedNS, err := esContextTime(hits[0])
	if err != nil {
		return esContextResult{}, err
	}

	// search_after in inverse orders selects disjoint neighbors. A shard position
	// breaks ties for paging only, never as evidence that one event happened first.
	runSide := func(order string, want int, out *[]logItem) error {
		if want == 0 {
			return nil
		}
		hits, err := search(query, order, want+1, position)
		if err != nil {
			return err
		}
		for i, h := range hits {
			ns, err := esContextTime(h)
			if err != nil {
				return err
			}
			if i == want {
				result.SameTimeTruncated = result.SameTimeTruncated || ns == indexedNS
				break
			}
			item, ok := extractESLogItem(store, h, effectiveEnv)
			if !ok {
				continue
			}
			if ns == indexedNS {
				result.SameTime = append(result.SameTime, item)
			} else {
				*out = append(*out, item)
			}
		}
		return nil
	}
	if err := runSide("desc", beforeN, &result.Before); err != nil {
		return esContextResult{}, err
	}
	slices.Reverse(result.Before)
	slices.Reverse(result.SameTime)
	if err := runSide("asc", afterN, &result.After); err != nil {
		return esContextResult{}, err
	}
	return result, nil
}

func esFailureCoverage(err error) LogCoverage {
	var netTimeout net.Error
	switch {
	case errors.Is(err, errESForbidden):
		return LogCoverage{Status: "forbidden"}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netTimeout) && netTimeout.Timeout():
		return LogCoverage{Status: "timeout", TimedOut: true}
	default:
		return LogCoverage{Status: "unreachable"}
	}
}

// MergeLogCoverage combines shard counts and preserves incomplete coverage across log reads.
func MergeLogCoverage(a, b LogCoverage) LogCoverage {
	out := LogCoverage{
		Status:           "complete",
		Complete:         a.Complete && b.Complete,
		TimedOut:         a.TimedOut || b.TimedOut,
		ShardsTotal:      a.ShardsTotal + b.ShardsTotal,
		ShardsSuccessful: a.ShardsSuccessful + b.ShardsSuccessful,
		ShardsSkipped:    a.ShardsSkipped + b.ShardsSkipped,
		ShardsFailed:     a.ShardsFailed + b.ShardsFailed,
		ShardErrors:      append(slices.Clone(a.ShardErrors), b.ShardErrors...),
	}
	switch {
	case out.TimedOut:
		out.Status = "timeout"
		out.Complete = false
	case out.ShardsFailed > 0 || a.Status == "partial_shards_failed" || b.Status == "partial_shards_failed":
		out.Status = "partial_shards_failed"
		out.Complete = false
	case a.Status != "" && a.Status != "complete":
		out.Status = a.Status
		out.Complete = false
	case b.Status != "" && b.Status != "complete":
		out.Status = b.Status
		out.Complete = false
	}
	return out
}

// failES writes a structured error response that always includes explicit coverage/status semantics
// alongside standard Picus error code and message fields.
func (m *Module) failES(w http.ResponseWriter, r *http.Request, s source, err error) {
	if r.Context().Err() != nil && !errors.Is(err, context.DeadlineExceeded) {
		return
	}
	var user *userError
	if errors.As(err, &user) {
		covStatus := "unreachable"
		if user.status == http.StatusForbidden {
			covStatus = "forbidden"
		}
		httpapi.WriteJSON(w, user.status, map[string]any{
			"code":   user.code,
			"error":  user.message,
			"params": user.params,
			"status": covStatus,
			"coverage": LogCoverage{
				Status:    covStatus,
				Complete:  false,
				ErrorCode: user.code,
				Error:     user.message,
			},
		})
		return
	}
	if errors.Is(err, errESForbidden) {
		msg := fmt.Sprintf("%s 拒绝了读取请求（认证失败或缺少只读权限）", s.name)
		httpapi.WriteJSON(w, http.StatusForbidden, map[string]any{
			"code":   "telemetry.log_source_forbidden",
			"error":  msg,
			"status": "forbidden",
			"coverage": LogCoverage{
				Status:    "forbidden",
				Complete:  false,
				ErrorCode: "telemetry.log_source_forbidden",
				Error:     msg,
			},
		})
		return
	}
	if errors.Is(err, errESCursorGone) {
		msg := "翻页快照已过期，请重新发起查询（已获取记录仍可通过 record 接口读取原文）"
		httpapi.WriteJSON(w, http.StatusGone, map[string]any{
			"code":           "telemetry.cursor_expired",
			"error":          msg,
			"cursor_expired": true,
			"status":         "cursor_expired",
			"coverage": LogCoverage{
				Status:    "cursor_expired",
				Complete:  false,
				ErrorCode: "telemetry.cursor_expired",
				Error:     msg,
			},
		})
		return
	}
	var netTimeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netTimeout) && netTimeout.Timeout()) {
		msg := fmt.Sprintf("%s 在 %s 秒内没有返回结果，可以缩短时间范围后重试", s.name, secondsText(m.timeout))
		httpapi.WriteJSON(w, http.StatusGatewayTimeout, map[string]any{
			"code":   "telemetry.query_timeout",
			"error":  msg,
			"status": "timeout",
			"coverage": LogCoverage{
				Status:    "timeout",
				Complete:  false,
				TimedOut:  true,
				ErrorCode: "telemetry.query_timeout",
				Error:     msg,
			},
		})
		return
	}
	status, code, message, params := m.classify(s, err)
	m.log.Warn("telemetry log store failed", "source", s.name, "error", err)
	httpapi.WriteJSON(w, status, map[string]any{
		"code":   code,
		"error":  message,
		"params": params,
		"status": "unreachable",
		"coverage": LogCoverage{
			Status:    "unreachable",
			Complete:  false,
			ErrorCode: code,
			Error:     message,
		},
	})
}
