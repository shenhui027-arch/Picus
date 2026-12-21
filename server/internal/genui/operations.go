package genui

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A projection is a frozen view of an authorized result. The model chooses a
// view, never arbitrary JSON paths, URL targets or executable expressions.
type Operation struct {
	Kind     string           `json:"kind"`
	Tool     string           `json:"tool"`
	Ref      string           `json:"ref"`
	Captured time.Time        `json:"captured_at"`
	Items    []map[string]any `json:"items"`
	Partial  bool             `json:"partial,omitempty"`
	TraceID  string           `json:"trace_id,omitempty"`
	Unit     string           `json:"unit,omitempty"`
}

var operationFields = map[string]string{
	"spans":      "span_id parent_id service operation offset_ms duration_ms status",
	"lines":      "time level service trace_id line",
	"services":   "name service_label namespace environment deployment_environment status rps error_rate",
	"edges":      "from_id from to_id to relation state",
	"series":     "first last min max avg points null_points omitted_data_gaps",
	"items":      "id name time at object form reason downtime_seconds started_at ended_at value current baseline metric service status level trace_id line",
	"hotspots":   "name self total",
	"candidates": "id object kind",
}

const changeKeys = "change_runs change_records terminal_sessions managed_deliveries executed_actions"

func operationSources(kind, tool string, data map[string]any) []string {
	switch tool {
	case "get_trace":
		if kind == "trace" {
			return []string{"spans"}
		}
	case "query_logql", "log_samples":
		if kind == "logs" {
			return []string{"lines"}
		}
	case "get_service_overview":
		if kind == "matrix" || kind == "comparison" {
			return []string{"services"}
		}
	case "get_topology":
		if kind == "dependencies" {
			return []string{"edges"}
		}
	case "get_restarts":
		if kind == "timeline" {
			return []string{"items"}
		}
	case "recent_changes":
		if kind == "change" || kind == "timeline" {
			return strings.Fields(changeKeys)
		}
	case "get_rca_candidates":
		if kind == "evidence" {
			return []string{"candidates"}
		}
	case "query_apm":
		if kind == "flame" && data["view"] == "profiles" {
			return []string{"hotspots"}
		}
		if kind == "logs" && data["view"] == "trace-logs" {
			return []string{"items"}
		}
		if kind == "comparison" && data["view"] == "baseline" {
			return []string{"items"}
		}
	case "query_promql":
		query, _ := data["query"].(string)
		if kind == "forecast" && !strings.Contains(query, "predict_linear(") {
			return nil
		}
		if slices.Contains([]string{"resources", "distribution", "comparison", "forecast", "matrix"}, kind) {
			if data["mode"] == "range" {
				return []string{"series"}
			}
			if data["mode"] == "instant" {
				return []string{"items"}
			}
		}
	}
	return nil
}

func operationRow(field string, row map[string]any) map[string]any {
	out := map[string]any{}
	keys := operationFields[field]
	if keys == "" {
		keys = "id title status component object name skill_name from_version to_version outcome started_at created_at finished_at at time"
	}
	for _, key := range strings.Fields(keys) {
		switch v := row[key].(type) {
		case json.Number, bool:
			out[key] = v
		case string:
			if v != "" {
				out[key] = v
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	if operationFields[field] == "" {
		out["type"] = field
	}
	if labels, ok := row["labels"].(map[string]any); ok && (field == "series" || field == "items") {
		// Keep full series identity, including environment and namespace.
		out["labels"] = labels
	}
	if field == "series" {
		for _, key := range []string{"samples", "data_gaps", "changes"} {
			if a, ok := row[key].([]any); ok {
				out[key] = a
			}
		}
	}
	return out
}

func ProjectOperation(kind, tool, ref string, at time.Time, raw string) (json.RawMessage, error) {
	var data map[string]any
	invalid := errors.New("所选视图没有匹配的完整工具证据，请核对工具与数据类型")
	if ref == "" || len(raw) > 8<<20 || !json.Valid([]byte(raw)) {
		return nil, invalid
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&data) != nil {
		return nil, invalid
	}
	op := Operation{Kind: kind, Tool: tool, Ref: ref, Captured: at.UTC()}
	op.TraceID, _ = data["trace_id"].(string)
	op.Unit, _ = data["unit"].(string)
	op.Partial = data["partial"] == true || data["search_limit_reached"] == true || data["has_more"] == true || data["truncated"] == true
	for _, key := range []string{"omitted_spans", "omitted_series", "omitted", "lines_clipped"} {
		if n, ok := data[key].(json.Number); ok && n != "0" {
			op.Partial = true
		}
	}
	for _, field := range operationSources(kind, tool, data) {
		items, _ := data[field].([]any)
		for _, item := range items {
			row, _ := item.(map[string]any)
			if len(op.Items) >= 100 {
				op.Partial = true
				break
			}
			next := operationRow(field, row)
			if len(next) == 0 {
				op.Partial = true
				continue
			}
			op.Items = append(op.Items, next)
		}
	}
	if len(op.Items) == 0 {
		return nil, invalid
	}
	result, err := json.Marshal(op)
	if err != nil || len(result) > 64<<10 {
		return nil, fmt.Errorf("证据 %s 过大，请缩小查询范围", ref)
	}
	return result, nil
}

// EvidenceOperation reads the same masked bytes the evidence viewer can open.
// An incomplete archive never triggers a live query or a replacement value.
func EvidenceOperation(tool, ref string, at time.Time, raw string) json.RawMessage {
	kind := map[string]string{"get_trace": "trace", "get_service_overview": "matrix", "get_topology": "dependencies", "get_restarts": "timeline", "recent_changes": "change", "query_logql": "logs", "log_samples": "logs", "get_rca_candidates": "evidence", "query_promql": "resources"}[tool]
	if tool == "query_apm" {
		var data struct{ View string }
		if json.Unmarshal([]byte(raw), &data) != nil {
			return nil
		}
		kind = map[string]string{"profiles": "flame", "trace-logs": "logs", "baseline": "comparison"}[data.View]
	}
	if kind == "" {
		return nil
	}
	op, _ := ProjectOperation(kind, tool, ref, at, raw)
	return op
}
