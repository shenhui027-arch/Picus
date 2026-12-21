package assistant

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/genui"
)

// A ranking is a single masked observation. Never join independently sampled
// PromQL, service lists or model-authored rows when replaying or publishing it.
type uiServiceRanking struct {
	Ref     string                     `json:"ref"`
	End     int64                      `json:"end"`
	Seconds int                        `json:"seconds"`
	TableID string                     `json:"table_id,omitempty"`
	Rows    []agenttools.RankedService `json:"rows"`
}

func bindServiceRankings(args *showUIArgs, steps []agent.Step) error {
	for _, r := range args.rankGroups {
		id := r.bar["id"].(string)
		if !args.visible[id] {
			continue
		}
		if r.top < 1 || r.top > 20 {
			return &agent.UserError{Message: "服务错误率排行仅支持前 1 至 20 名"}
		}
		candidates := steps
		if binding, ok := args.bound.Bindings[id]; ok {
			if binding.Tool != "get_service_overview" || binding.Metric != "error_rate" {
				return &agent.UserError{Message: "服务错误率排行需使用服务概览证据"}
			}
			if table, ok := r.table["id"].(string); ok && args.bound.Bindings[table].Ref != binding.Ref {
				return &agent.UserError{Message: "服务排行和明细需引用同一证据号"}
			}
			candidates = nil
			for _, step := range steps {
				if step.Ref == binding.Ref {
					candidates = []agent.Step{step}
					break
				}
			}
		}
		source, ok := latestRanking(candidates, r.top)
		if !ok || r.bar["unit"] != "%" || r.bar["query"] != nil {
			return &agent.UserError{Message: fmt.Sprintf("服务错误率排行须先调用 get_service_overview(top_error_rate=%d)，BarList 和 Table 共用返回的 source 证据号，省略数据、单位、limit；无有效数据请用文字说明", r.top)}
		}
		if !source.matches(r) {
			return &agent.UserError{Message: fmt.Sprintf("排行或明细与 [%s] 不一致。请用相同的 source 证据号绑定 BarList 和 Table，省略数据、单位、limit。", source.Ref)}
		}
		source.TableID, _ = r.table["id"].(string)
		if args.rankings == nil {
			args.rankings = make(map[string]uiServiceRanking)
		}
		args.rankings[id] = source
	}
	return nil
}

// Only successful calls in the current run can supply evidence. Read the
// archived result when the model saw a shortened preview.
func latestRanking(steps []agent.Step, top int) (uiServiceRanking, bool) {
	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		if step.Name != "get_service_overview" || !step.Citable() {
			continue
		}
		var req struct {
			Top int `json:"top_error_rate"`
		}
		if json.Unmarshal(step.Arguments, &req) != nil || req.Top != top {
			continue
		}
		var result agenttools.ServiceErrorRanking
		var raw struct {
			Services []struct {
				Rate *float64 `json:"error_rate"`
			}
		}
		body := []byte(step.ResultContent())
		if step.Observation != "" || json.Unmarshal(body, &result) != nil || json.Unmarshal(body, &raw) != nil || result.TopErrorRate != top || len(result.Services) == 0 || len(result.Services) > top || result.RateWindowSec <= 0 || len(result.Warnings) != 0 {
			break
		}
		start, e1 := time.Parse(time.RFC3339, result.Window.Start)
		end, e2 := time.Parse(time.RFC3339, result.Window.End)
		if e1 != nil || e2 != nil || end.Unix()-start.Unix() != int64(result.RateWindowSec) ||
			step.Span != nil && (!start.Equal(step.Span.Start) || !end.Equal(step.Span.End)) {
			break
		}
		seen := make(map[string]bool)
		for j, row := range result.Services {
			if raw.Services[j].Rate == nil || row.ErrorRate < 0 || row.ErrorRate > 1 || row.RPS <= 0 ||
				strings.TrimSpace(row.ServiceLabel) == "" || seen[row.ServiceLabel] || j > 0 && row.ErrorRate > result.Services[j-1].ErrorRate {
				return uiServiceRanking{}, false
			}
			seen[row.ServiceLabel] = true
		}
		return uiServiceRanking{Ref: step.Ref, End: end.Unix(), Seconds: result.RateWindowSec, Rows: result.Services}, true
	}
	return uiServiceRanking{}, false
}

func (snap uiServiceRanking) matches(r serviceRanking) bool {
	items, _ := r.bar["items"].([]any)
	if len(items) != len(snap.Rows) {
		return false
	}
	if limit, ok := r.bar["limit"].(float64); ok && int(limit) != r.top {
		return false
	}
	values := make([]figureValue, len(items))
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		n, ok := item["value"].(float64)
		row := snap.Rows[i]
		if !ok || row.RPS <= 0 || row.ServiceLabel == "" || item["label"] != row.ServiceLabel || math.Abs(n-row.ErrorRate*100) > 0.005000001 {
			return false
		}
		values[i] = figureValue{Label: row.ServiceLabel, Value: row.ErrorRate * 100}
	}
	if r.table == nil {
		return true
	}
	if !r.matches(values) {
		return false
	}
	cols, _ := r.table["columns"].([]any)
	for i, raw := range r.table["rows"].([]any) {
		cells := raw.([]any)
		for j, col := range cols {
			if j == r.service || j == r.rank || j == r.metric {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(col.(string))) {
			case "状态", "狀態", "status":
				if cells[j] != snap.Rows[i].Status {
					return false
				}
			case "rps", "req/s", "请求速率", "請求速率":
				if strings.ContainsAny(fmt.Sprint(cells[j]), "%％") || !rankingNumberMatches(cells[j], snap.Rows[i].RPS, false) {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// The original arguments remain immutable. Both the stream and historical
// conversation use this same projection as the report converter.
func rankedDisplayArgs(args map[string]json.RawMessage, raw json.RawMessage) {
	var components []map[string]any
	if json.Unmarshal(args["components"], &components) != nil {
		return
	}
	groups := serviceRankings(components)
	scope := scopeConflicts(components)
	if len(groups) == 0 && len(scope) == 0 {
		return
	}
	p := uiPresentation{Version: genui.PresentationVersion, Snapshots: make(map[string]uiSnapshot)}
	if len(raw) != 0 && (json.Unmarshal(raw, &p) != nil || p.Version != genui.PresentationVersion) {
		return
	}
	if len(p.Rankings) > 0 {
		applyRankedRows(components, p)
		if out, err := json.Marshal(components); err == nil {
			args["components"] = out
		}
	}
	// Diagnostics are a display projection only, never persisted into the audit log.
	p.ScopeConflicts = scope
	p.Conflicts = rankingConflicts(groups, p)
	if len(p.Conflicts) > 0 || len(scope) > 0 {
		if out, err := json.Marshal(p); err == nil {
			args["presentation"] = out
		}
	}
}

func applyRankedRows(components []map[string]any, p uiPresentation) {
	if len(p.Rankings) == 0 {
		return
	}
	for _, r := range serviceRankings(components) {
		id, _ := r.bar["id"].(string)
		snap, ok := p.Rankings[id]
		if !ok || len(snap.Rows) == 0 {
			continue
		}
		items := make([]any, len(snap.Rows))
		hint := fmt.Sprintf("[%s] · %s · %ds · SERVER / CONSUMER", snap.Ref, stamp(snap.End), snap.Seconds)
		rows, _ := r.table["rows"].([]any)
		for i, row := range snap.Rows {
			percent := row.ErrorRate * 100
			items[i] = map[string]any{"label": row.ServiceLabel, "value": percent, "hint": hint}
			if snap.TableID != "" && r.table["id"] == snap.TableID && i < len(rows) {
				cells, _ := rows[i].([]any)
				if len(cells) > max(r.service, r.metric) {
					cells[r.service], cells[r.metric] = row.ServiceLabel, fmt.Sprintf("%.2f%%", percent)
				}
			}
		}
		r.bar["items"], r.bar["limit"] = items, float64(len(items))
	}
}
