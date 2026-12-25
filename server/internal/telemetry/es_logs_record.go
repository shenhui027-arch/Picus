package telemetry

import (
	"cmp"
	"context"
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
	path := "/" + url.PathEscape(index) + "/_doc/" + url.PathEscape(docID)
	var docResp struct {
		Index  string         `json:"_index"`
		ID     string         `json:"_id"`
		Found  bool           `json:"found"`
		Source map[string]any `json:"_source"`
	}
	statusCode, _, err := m.esRequestJSON(ctx, store.component, http.MethodGet, path, nil, &docResp)
	if err != nil {
		var st *statusError
		if errors.As(err, &st) && st.status == http.StatusNotFound {
			return esRecordResult{
				Available: false,
				Reason:    "record_unavailable",
				RecordRef: ref,
				Coverage:  LogCoverage{Status: "complete", Complete: true},
			}, nil
		}
		return esRecordResult{}, err
	}
	if statusCode == http.StatusNotFound || !docResp.Found {
		return esRecordResult{
			Available: false,
			Reason:    "record_unavailable",
			RecordRef: ref,
			Coverage:  LogCoverage{Status: "complete", Complete: true},
		}, nil
	}
	hit := esSearchHit{
		Index:  cmp.Or(docResp.Index, index),
		ID:     cmp.Or(docResp.ID, docID),
		Source: docResp.Source,
	}
	item, ok := extractESLogItem(store, hit, effectiveEnv)
	if !ok {
		return esRecordResult{}, &userError{
			status:  http.StatusForbidden,
			code:    "telemetry.environment_mismatch",
			message: "目标记录属于其他环境，禁止跨环境读取",
		}
	}
	if requestedEnv != "" && item.Environment != "" && item.Environment != requestedEnv {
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
		Coverage:  LogCoverage{Status: "complete", Complete: true},
	}, nil
}

type esContextResult struct {
	Anchor        *logItem    `json:"anchor,omitempty"`
	Before        []logItem   `json:"before"`
	After         []logItem   `json:"after"`
	WindowSeconds int         `json:"window_seconds"`
	Coverage      LogCoverage `json:"coverage"`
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
	runSide := func(start, end time.Time, order string, want int) ([]logItem, LogCoverage, error) {
		if want == 0 {
			return []logItem{}, LogCoverage{Status: "complete", Complete: true}, nil
		}
		f := esQueryFilter{
			Start:       start,
			End:         end,
			Service:     anchor.Service,
			Host:        anchor.Host,
			Environment: effectiveEnv,
		}
		body := map[string]any{
			"size":             want + 5,
			"pit":              map[string]any{"id": activePIT, "keep_alive": esPITKeepAlive},
			"query":            buildESBoolQuery(store.cfg, f),
			"track_total_hits": false,
			"fields":           []string{fields.Timestamp},
			"sort": []any{
				map[string]any{fields.Timestamp: map[string]any{"order": order, "numeric_type": "date_nanos"}},
				map[string]any{"_shard_doc": order},
			},
		}
		var resp esSearchResponse
		if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodPost, "/_search", body, &resp); err != nil {
			return nil, LogCoverage{}, err
		}
		if resp.PitID != "" {
			activePIT = resp.PitID
		}
		out := make([]logItem, 0, want)
		for _, h := range resp.Hits.Hits {
			if anchor.RecordRef != nil && h.Index == anchor.RecordRef.Index && h.ID == anchor.RecordRef.DocID {
				continue
			}
			item, ok := extractESLogItem(store, h, effectiveEnv)
			if !ok {
				continue
			}
			out = append(out, item)
			if len(out) >= want {
				break
			}
		}
		return out, buildCoverage(resp, pitShards), nil
	}

	beforeItems, covBefore, err := runSide(anchorTime.Add(-win), anchorTime, "desc", beforeN)
	if err != nil {
		return esContextResult{}, err
	}
	slices.Reverse(beforeItems)

	afterItems, covAfter, err := runSide(anchorTime, anchorTime.Add(win), "asc", afterN)
	if err != nil {
		return esContextResult{}, err
	}

	mergedCov := mergeLogCoverage(covBefore, covAfter)
	anchorCopy := anchor
	return esContextResult{
		Anchor:        &anchorCopy,
		Before:        beforeItems,
		After:         afterItems,
		WindowSeconds: windowSec,
		Coverage:      mergedCov,
	}, nil
}

func mergeLogCoverage(a, b LogCoverage) LogCoverage {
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
