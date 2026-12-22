package genui

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
)

// Keep one allowlist for live projections and for archived report inputs.
// A generic "items" array has a different schema on each tool.
func projectedRow(op Operation, field string, row map[string]any) map[string]any {
	if field == "items" {
		switch op.Tool {
		case "query_promql":
			field = "instant"
		case "get_restarts":
			field = "restarts"
		case "query_apm":
			if op.Kind == "logs" {
				field = "lines"
			} else {
				field = "baseline"
			}
		}
	}
	out := operationRow(field, row)
	if unit, ok := row["unit"].(string); ok && strings.TrimSpace(unit) != "" && len(out) > 0 {
		out["unit"] = unit
	}
	switch field {
	case "series", "instant":
		if labels, ok := row["labels"].(map[string]any); ok {
			clean := make(map[string]string, len(labels))
			for k, label := range labels {
				s, ok := label.(string)
				if !ok || uiReserved(k) {
					return nil // Lost identity cannot safely be joined to another series.
				}
				clean[k] = s
			}
			out["labels"] = clean
		}
		if field == "series" {
			for _, key := range []string{"samples", "changes"} {
				if points, ok := row[key].([]any); ok {
					valid := make([]any, 0, len(points))
					for _, p := range points {
						if validPoint(p, false) {
							valid = append(valid, p)
						} else if pair, ok := p.([]any); ok && key == "changes" && len(pair) == 2 && pair[0] == "…" {
							valid = append(valid, []any{"…", nil})
						} else {
							return nil
						}
					}
					out[key] = valid
				}
			}
			if gaps, ok := row["data_gaps"].([]any); ok {
				clean := make([]map[string]any, 0, len(gaps))
				for _, item := range gaps {
					gap, _ := item.(map[string]any)
					start, end := operationTime(gap["start"]), operationTime(gap["end"])
					if start.IsZero() || end.Before(start) {
						return nil
					}
					next := map[string]any{"start": gap["start"], "end": gap["end"]}
					if validPoint(gap["next_sample"], false) {
						next["next_sample"] = gap["next_sample"]
					}
					clean = append(clean, next)
				}
				out["data_gaps"] = clean
			}
		}
		if op.Kind == "forecast" {
			for _, key := range []string{"lower", "upper"} {
				if _, ok := operationNumber(row[key]); ok {
					out[key] = row[key]
				}
			}
			lo, hasLo := operationNumber(out["lower"])
			hi, hasHi := operationNumber(out["upper"])
			if hasLo && hasHi && hi < lo {
				return nil
			}
		}
	case "baseline":
		metric, _ := row["metric"].(string)
		// These units follow the APM RED expressions, never the chart title.
		unit := map[string]string{"rps": "req/s", "error_rate": "ratio", "p95_ms": "ms"}[metric]
		if unit != "" {
			if given, ok := out["unit"]; ok && given != unit {
				return nil
			}
			out["unit"] = unit
		}
	case "heatmap":
		limit, present := row["upper_ms"]
		n, numeric := operationNumber(limit)
		points, _ := row["points"].([]any)
		if !present || limit != nil && (!numeric || n < 0) || len(points) == 0 {
			return nil
		}
		for _, p := range points {
			if !validPoint(p, true) {
				return nil
			}
		}
		out["upper_ms"], out["points"], out["unit"] = limit, points, "requests"
	case "candidates":
		if evidence, ok := row["supports"].([]any); ok {
			var clean []map[string]string
			for _, item := range evidence {
				support, _ := item.(map[string]any)
				signal, _ := support["signal"].(string)
				text, _ := support["text"].(string)
				if signal != "" || text != "" {
					clean = append(clean, map[string]string{"signal": signal, "text": text})
				}
			}
			if len(clean) != 0 {
				out["supports"] = clean
			}
		}
		if against, ok := row["against"].([]any); ok {
			var clean []string
			for _, item := range against {
				if text, ok := item.(string); ok && text != "" {
					clean = append(clean, text)
				}
			}
			if len(clean) != 0 {
				out["against"] = clean
			}
		}
	}
	return out
}

func operationNumber(value any) (float64, bool) {
	switch n := value.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil && !math.IsInf(f, 0) && !math.IsNaN(f)
	case float64:
		return n, !math.IsInf(n, 0) && !math.IsNaN(n)
	}
	return 0, false
}

func operationTime(value any) time.Time {
	s, _ := value.(string)
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func validPoint(item any, millis bool) bool {
	p, ok := item.([]any)
	if !ok || len(p) != 2 {
		return false
	}
	if millis {
		n, ok := operationNumber(p[0])
		if !ok || n < 0 || n != math.Trunc(n) || n > 8_640_000_000_000_000 {
			return false
		}
	} else if operationTime(p[0]).IsZero() {
		return false
	}
	value, ok := operationNumber(p[1])
	return p[1] == nil || ok && (!millis || value >= 0)
}

// ReprojectOperation filters a saved view without querying the live system.
// Reject an invalid row rather than shifting subsequent selection indices.
func ReprojectOperation(op Operation) (Operation, bool) {
	if op.Captured.IsZero() || strings.TrimSpace(op.Ref) == "" || len(op.Items) == 0 || len(op.Items) > 100 {
		return Operation{}, false
	}
	data := map[string]any{}
	switch op.Tool {
	case "query_apm":
		data["view"] = map[string]string{"flame": "profiles", "logs": "trace-logs", "comparison": "baseline", "distribution": "latency"}[op.Kind]
		if op.Kind == "comparison" {
			op.Unit = ""
		}
	case "query_promql":
		data["mode"] = "range"
		if _, ok := op.Items[0]["value"]; ok {
			data["mode"] = "instant"
		}
	}
	fields := operationSources(op.Kind, op.Tool, data)
	if len(fields) == 0 {
		return Operation{}, false
	}
	items := make([]map[string]any, 0, len(op.Items))
	for _, row := range op.Items {
		field := fields[0]
		if op.Tool == "recent_changes" {
			field, _ = row["type"].(string)
			if !slices.Contains(fields, field) {
				return Operation{}, false
			}
		}
		next := projectedRow(op, field, row)
		if len(next) == 0 {
			return Operation{}, false
		}
		items = append(items, next)
	}
	op.Items = items
	raw, err := json.Marshal(op)
	return op, err == nil && len(raw) <= 64<<10
}
