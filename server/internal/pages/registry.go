package pages

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The registry is keyed by the block and the platform's source type. A pick is a name in
// this registry, never a path evaluated against arbitrary tool JSON.
var blockPicks = map[string]map[string][]string{
	"ranking": {
		"get_rca_candidates": {"candidates"}, "query_promql": {"vector.topk"},
		"log_overview": {"patterns"}, "log_stats": {"services", "levels"}, "platform": {"items"},
	},
	"timeline": {
		"report": {"events"}, "incident": {"events"}, "inspection_run": {"events"},
		"get_rca_candidates": {"events"}, "get_restarts": {"events"}, "platform": {"events"},
		"change": {"events"}, "alert": {"events"},
		"postmortem": {"events"}, // 事件复盘: events carry a phase
	},
	"sparkline": {"query_promql": {"series"}, "platform": {"series"}},
	"topology":  {"get_topology": {"topology"}, "topology": {"topology"}},
	"scorecard": {"inspection_run": {"inspection"}, "health": {"health"}, "security": {"security"}},
	"table": {
		"show_ui":        {"frozen"},
		"inspection_run": {"rows"}, "query_promql": {"vector.topk"}, "log_overview": {"patterns"},
		"log_stats": {"services", "levels"}, "platform": {"rows"}, "security": {"rows"},
		"get_service_overview": {"rows"}, "brief_security": {"rows"},
		"brief_month": {"rows"}, "brief_month_actions": {"rows"}, // 运行月报: P1/P2 incidents, postmortem action items
		"postmortem_actions": {"rows"}, "postmortem_disposal": {"rows"}, // 事件复盘: improvements, disposal records
	},
	"waterfall":   {"get_trace": {"spans"}, "incident": {"ranges"}, "report": {"ranges"}, "platform": {"ranges"}},
	"log_excerpt": {"query_logql": {"lines"}, "log_samples": {"lines"}},
	"chart": {
		"show_ui":      {"frozen"},
		"query_promql": {"series", "histogram", "value", "series.last", "series.max", "series.min", "series.avg", "vector.topk"}, "inspection_run": {"slices", "rows"},
		"log_stats": {"series", "categories", "levels", "services"}, "log_overview": {"patterns"},
		"platform": {"series", "categories", "slices", "points", "links", "value", "rows"}, "security": {"categories", "slices", "rows"},
		"brief_activity": {"categories"}, "brief_security": {"categories"}, "brief_host_disk": {"categories"},
		// 运行月报 (PR-H): daily incident buckets stacked by severity, and the two rankings.
		"brief_month": {"categories"}, "brief_month_services": {"categories"}, "brief_month_rules": {"categories"},
	},
	"visual_canvas": {"show_ui": {"frozen"}},
	"compare_card":  {"show_ui": {"frozen"}},
	"what_if":       {"show_ui": {"frozen"}},
}

var scalarPicks = map[string][]string{
	"query_promql":       {"value", "series.last", "series.max", "series.min", "series.avg", "count"},
	"query_logql":        {"returned", "count"},
	"log_samples":        {"returned", "count"},
	"log_stats":          {"total", "count", "levels.error", "levels.warn", "levels.info"},
	"log_overview":       {"pattern_count"},
	"get_trace":          {"duration_ms", "span_count", "service_count", "error_spans", "trace_id"},
	"get_rca_candidates": {"candidate_count", "baseline_minutes", "alert_at", "verdict"},
	"get_restarts":       {"total", "count"},
	"report":             {"evidence_count", "gap_count", "check_count", "duration_ms", "agreement", "object", "started_at", "finished_at", "status", "headline", "incident_duration_seconds", "metric_peak", "metric_threshold", "affected_service_count"},
	"incident":           {"id", "severity", "status", "started_at", "finished_at", "object", "alert_count"},
	"inspection_run":     {"pass", "warn", "fail", "nodata", "devices", "covered_devices", "started_at", "finished_at", "status", "coverage"},
	"health":             {"pass", "total", "unknown", "duration_ms"},
	"security":           {"pass", "total", "unknown", "critical", "high", "medium", "low", "scanned"},
	"brief_activity":     {"alerts", "active_incidents", "approvals"},
	"brief_security":     {"critical", "high", "fixed", "scanned"},
	// 运行月报 (PR-H). previous_* is the same measure over the 30 days before; it feeds the KPI
	// "previous" comparison, never a card of its own.
	"brief_month": {"incidents", "previous_incidents", "detect_minutes", "previous_detect_minutes",
		"recover_minutes", "previous_recover_minutes", "adoption_pct", "previous_adoption_pct",
		"raw_firings", "previous_raw_firings", "fault_groups", "previous_fault_groups", "compression_ratio", "previous_compression_ratio"},
	// 事件复盘 (PR-F). A timing is null unless both of its time points are reliable.
	"postmortem": {"status", "object", "severity", "services", "service_count", "duration_seconds", "detect_seconds",
		"recover_seconds", "episode_number", "episode_count", "incident_span_seconds", "metric_peak", "metric_threshold",
		"action_count", "open_action_count", "started_at", "finished_at"},
	"platform": {"value", "count", "scope", "window", "identity", "coverage", "minutes", "restart_count", "p50", "p95", "p99", "cpu", "qps", "error_rate", "days_remaining", "critical", "high", "medium", "low"},
}

// Registered reports whether a pick is accepted for this particular block and source.
func Registered(block, kind, pick string) bool {
	if oneOf(block, "stats", "kv", "comparison", "interpolation") {
		return slices.Contains(scalarPicks[kind], pick)
	}
	return slices.Contains(blockPicks[block][kind], pick)
}

func record(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func list(v any) []any {
	a, _ := v.([]any)
	return a
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func numberValue(v any) (float64, bool) {
	n, ok := v.(float64)
	return n, ok && !math.IsNaN(n) && !math.IsInf(n, 0)
}

func count(v any) float64 {
	n, _ := numberValue(v)
	return n
}

func trueValue(v any) bool { return v == true }

func choose(data map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, key := range keys {
		if v, exists := data[key]; exists {
			out[key] = v
		}
	}
	return out
}

func timestamp(v any) (float64, bool) {
	if n, ok := numberValue(v); ok {
		return n, true
	}
	at, err := time.Parse(time.RFC3339Nano, str(v))
	return float64(at.UnixMilli()), err == nil
}

func labelsOf(row map[string]any) map[string]string {
	labels := map[string]string{}
	for k, v := range record(row["labels"]) {
		if s, ok := v.(string); ok {
			labels[k] = s
		}
	}
	return labels
}

func matches(labels, selector map[string]string) bool {
	for k, v := range selector {
		if labels[k] != v {
			return false
		}
	}
	return true
}

var metricName = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{[^{}]*\})?$`)

func metricOf(s Source, data map[string]any, labels map[string]string, pick string) string {
	if s.Metric != "" {
		return s.Metric
	}
	if s.Kind == "query_promql" && pick != "count" {
		m := metricName.FindStringSubmatch(str(data["query"]))
		if len(m) > 1 {
			return cmp.Or(labels["__name__"], m[1])
		}
		return cmp.Or(labels["__name__"], str(data["query"]))
	}
	return pick
}

func unitOf(s Source, metric, pick string) string {
	if s.Unit != "" {
		return s.Unit
	}
	switch {
	case strings.HasSuffix(metric, "_bytes"):
		return "bytes"
	case strings.HasSuffix(metric, "_seconds"):
		return "s"
	case strings.HasSuffix(metric, "_ratio"):
		return "ratio"
	case strings.HasSuffix(metric, "_percent") || strings.HasSuffix(metric, "_pct"):
		return "%"
	case strings.HasSuffix(pick, "_ms") || strings.HasSuffix(metric, "_milliseconds"):
		return "ms"
	case strings.HasSuffix(pick, "_minutes") || pick == "minutes":
		return "min"
	case pick == "count" || strings.HasSuffix(pick, "_count") || strings.HasPrefix(pick, "levels."),
		s.Kind == "brief_month" && oneOf(pick, "incidents", "previous_incidents", "raw_firings", "previous_raw_firings", "fault_groups", "previous_fault_groups"),
		s.Kind == "inspection_run" && oneOf(pick, "pass", "fail", "warn", "nodata", "devices", "covered_devices", "coverage"),
		oneOf(s.Kind, "log_stats", "log_samples", "query_logql", "get_restarts") && oneOf(pick, "total", "returned"),
		s.Kind == "security" && oneOf(pick, "pass", "total", "unknown", "critical", "high", "medium", "low", "scanned"):
		return "count"
	}
	return ""
}

func (r *resolver) field(block string, f Field) (ResolvedField, error) {
	out := ResolvedField{Label: f.Label, LabelKey: f.LabelKey, Ref: f.Ref, Pick: f.Pick, State: "missing"}
	s, err := r.source(f.Ref)
	if err != nil {
		return out, err
	}
	if !Registered(block, s.Kind, f.Pick) {
		return out, Issue{Code: "pick_invalid", Hint: fmt.Sprintf("%s does not provide %s", s.Kind, f.Pick)}
	}
	data, err := r.object(s)
	if err != nil {
		return out, err
	}
	out.object = cmp.Or(s.Object, str(data["object"]), str(data["selector"]))
	v := data[f.Pick]
	switch s.Kind {
	case "query_promql":
		switch f.Pick {
		case "count":
			v = data["total"]
			if v == nil {
				v = data["series_total"]
			}
		default:
			rows, selector := list(data["items"]), f.Pick
			if name, rangePick := strings.CutPrefix(f.Pick, "series."); rangePick {
				rows, selector = list(data["series"]), name
				if str(data["mode"]) == "instant" {
					return out, Issue{Code: "pick_incompatible", Hint: "range aggregation requires a range query"}
				}
			} else if str(data["mode"]) == "range" {
				return out, Issue{Code: "pick_incompatible", Hint: "value requires an instant query"}
			}
			var matched bool
			for _, row := range rows {
				row := record(row)
				labels := labelsOf(row)
				if !matches(labels, f.Series) {
					continue
				}
				if matched {
					return out, Issue{Code: "pick_ambiguous", Hint: "select a unique series"}
				}
				matched = true
				out.Labels, v = labels, row[selector]
				out.OriginalUnit = str(row["unit"])
			}
			if len(out.Labels) > 0 {
				keys := make([]string, 0, len(out.Labels))
				for key := range out.Labels {
					keys = append(keys, key)
				}
				slices.Sort(keys)
				for _, key := range keys {
					out.object += ";" + key + "=" + out.Labels[key]
				}
			} else {
				out.object = cmp.Or(out.object, str(data["query"]))
			}
		}
	case "query_logql", "log_samples":
		if f.Pick == "count" {
			v = data["returned"]
		}
	case "log_stats", "get_restarts":
		if f.Pick == "count" {
			v = data["total"]
		}
		if level, ok := strings.CutPrefix(f.Pick, "levels."); ok {
			for _, row := range list(data["levels"]) {
				if record(row)["level"] == level {
					v = record(row)["count"]
					break
				}
			}
		}
	case "get_rca_candidates":
		if f.Pick == "candidate_count" && data["candidates"] != nil {
			v = float64(len(list(data["candidates"])))
		}
	case "log_overview":
		if f.Pick == "pattern_count" && data["templates"] != nil {
			v = float64(len(list(data["templates"])))
		}
	}
	if len(f.Series) > 0 && (s.Kind != "query_promql" || f.Pick == "count") {
		return out, Issue{Code: "pick_incompatible", Hint: "labels require a PromQL series value"}
	}
	out.metric = metricOf(s, data, out.Labels, f.Pick)
	metric, signal := out.metric, ""
	if s.Kind == "query_promql" && f.Pick != "count" {
		identity := promChartIdentity(str(data["query"]))
		out.OriginalUnit = cmp.Or(out.OriginalUnit, str(data["unit"]), unitOf(s, metric, f.Pick), identity.unit)
		metric, signal = cmp.Or(identity.metric, metric), identity.labelKey
		if block == "stats" && f.LabelKey == "pages.metrics.observed" {
			if signal != "" {
				label := chartSeriesName(identity, s, data, nil, out.Labels, "")
				out.Label, out.LabelKey, out.LabelParams = label.text+" · Current", "pages.metrics."+signal+"Current", label.params
			} else if name := cmp.Or(out.Labels["__name__"], s.Metric, identity.metric); name != "" {
				out.Label, out.LabelKey = truncate(name, 32), ""
			}
			if value, ok := numberValue(v); ok && f.Unit == "" {
				f.Unit = reportUnit(out.OriginalUnit, math.Abs(value))
			}
		}
	} else {
		out.OriginalUnit = unitOf(s, metric, f.Pick)
		switch s.Kind {
		case "log_stats":
			signal = logSemantic(strings.TrimPrefix(f.Pick, "levels."))
		case "get_restarts":
			metric = "restarts"
		}
	}
	out.Unit = cmp.Or(f.Unit, out.OriginalUnit)
	if f.Of != nil {
		denom, err := r.field("stats", *f.Of)
		if err != nil {
			return out, err
		}
		out.OfRef = denom.Ref
		num, ok := numberValue(v)
		den, okDenom := numberValue(denom.OriginalValue)
		if !ok || !okDenom || den == 0 || math.IsInf(num/den, 0) {
			return out, nil
		}
		if out.OriginalUnit != denom.OriginalUnit {
			return out, Issue{Code: "pick_incompatible", Hint: "ratio requires compatible units"}
		}
		v, out.OriginalUnit, out.Unit = num/den, "ratio", cmp.Or(f.Unit, "ratio")
	}
	switch n := v.(type) {
	case nil:
		return out, nil
	case string:
		if block != "kv" && block != "stats" {
			return out, Issue{Code: "pick_incompatible", Hint: "pick is not a number"}
		}
		out.Value = truncate(n, 256)
	case float64:
		if block == "stats" {
			out.Polarity = metricPolarity(metric, signal)
			if s.Kind == "brief_month" {
				switch f.Pick {
				case "incidents", "detect_minutes", "recover_minutes":
					out.Polarity = "lower_better"
				case "adoption_pct":
					out.Polarity = "higher_better"
				}
			}
		}
		out.OriginalValue = n
		if out.Unit != out.OriginalUnit && out.OriginalUnit != "" {
			converted, ok := convertUnit(n, out.OriginalUnit, out.Unit)
			if !ok {
				return out, Issue{Code: "pick_incompatible", Hint: "units are not compatible"}
			}
			n = converted
		}
		out.Value = n
	default:
		return out, Issue{Code: "source_invalid", Hint: "registered scalar is not scalar"}
	}
	out.State = "ok"
	return out, nil
}

func (r *resolver) fetch(b Block, metrics *[]chartMetricGroup) (any, bool, string, error) {
	s, err := r.source(b.Ref)
	if err != nil {
		return nil, false, "", err
	}
	pick := b.Pick
	if b.Type == "topology" {
		pick = "topology"
	}
	if b.Type == "sparkline" {
		pick = "series"
	}
	if !Registered(b.Type, s.Kind, pick) {
		return nil, false, "", Issue{Code: "pick_invalid", Hint: fmt.Sprintf("%s does not provide %s for %s", s.Kind, pick, b.Type)}
	}
	data, err := r.object(s)
	if err != nil {
		return nil, false, "", err
	}
	// Only the authenticated conversation converter supplies this source. It is
	// already materialized, not a query to rerun or a user-defined renderer.
	if s.Kind == "show_ui" {
		if b.Type == "table" && data["kind"] == "table" {
			return table(b, s, data)
		}
		if oneOf(b.Type, "visual_canvas", "compare_card", "what_if") && b.Pick == "frozen" && data["kind"] == b.Type {
			return frozenNativeBlock(b.Type, s)
		}
		if b.Type != "chart" || b.Pick != "frozen" || data["kind"] != b.Kind {
			return nil, false, "", Issue{Code: "source_invalid", Hint: "invalid frozen figure"}
		}
		clipped := s.Meta != nil && s.Meta.Provenance != nil && s.Meta.Provenance.DisplayedCount < s.Meta.Provenance.OriginalCount
		return data, clipped, "ok", nil
	}
	switch b.Type {
	case "scorecard":
		out, state := scorecard(s.Kind, data)
		return out, false, state, nil
	case "ranking":
		return ranking(b, s, data)
	case "table":
		return table(b, s, data)
	case "topology":
		return topology(b, data)
	case "waterfall":
		return waterfall(b, data)
	case "log_excerpt":
		return logExcerpt(b, data)
	case "chart", "sparkline":
		return r.chart(b, s, data, metrics)
	}
	return nil, false, "", Issue{Code: "schema_invalid", Hint: "unknown block type"}
}

var rankDimensions = []string{"strength", "trace", "order", "change", "log"}

func ranking(b Block, s Source, data map[string]any) (any, bool, string, error) {
	if s.Kind != "get_rca_candidates" {
		items, clipped, err := rankValues(s, b.Pick, data, nil)
		if err != nil {
			return nil, false, "", err
		}
		trimmed := min(b.Limit, len(items))
		return map[string]any{"items": items[:trimmed], "total": len(items)}, clipped || trimmed < len(items), resultState(trimmed), nil
	}
	verdict := str(data["verdict"])
	raw := list(data["candidates"])
	items := []map[string]any{}
	out := choose(data, "alert_metric", "observed_metrics", "missing_metrics", "note",
		"blind_spots", "ambiguous_scope", "affected", "requested_scope", "scoped", "scope_unverified")
	out["verdict"], out["items"] = verdict, items
	if verdict == "no_anomaly" {
		return out, false, "no_anomaly", nil
	}
	if verdict == "insufficient_baseline" {
		out["baseline_minutes"] = data["baseline_minutes"]
		out["baseline_required_minutes"] = data["baseline_required_minutes"]
		out["tentative"] = true
	}
	verdicts := map[string]Verdict{}
	for _, v := range b.Verdicts {
		verdicts[v.ID] = v
	}
	used := map[string]bool{}
	for i, value := range raw {
		row := record(value)
		id := str(row["id"])
		used[id] = true
		if i >= b.Limit {
			continue
		}
		dst := choose(row, "id", "object", "kind", "neutral_signals", "supports", "against", "onset", "first_failure", "change")
		if messages := s.CandidateMessages[id]; len(messages) > 0 {
			dst["rca_messages"] = messages
		}
		var sum float64
		coverage := 0
		ranks := make(map[string]*float64, len(rankDimensions))
		for _, dim := range rankDimensions {
			ranks[dim] = nil
			if rank, ok := numberValue(record(row["ranks"])[dim]); ok && rank > 0 && !slices.Contains(list(row["neutral_signals"]), any(dim)) {
				coverage++
				sum += rank
				ranks[dim] = &rank
			}
		}
		dst["ranks"], dst["coverage"], dst["bar"], dst["status"] = ranks, coverage, nil, "undecided"
		if coverage > 0 {
			dst["bar"] = 100 * float64(coverage) / sum
		}
		if v, ok := verdicts[id]; ok {
			status := v.Status
			if verdict == "insufficient_baseline" && status == "adopted" {
				status = "undecided"
			}
			dst["status"], dst["reason"], dst["refs"] = status, v.Reason, v.Refs
		}
		items = append(items, dst)
	}
	for _, v := range b.Verdicts {
		if !used[v.ID] {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "ranking verdict must name an existing candidate"}
		}
	}
	out["items"], out["total"] = items, len(raw)
	state := resultState(len(items))
	if verdict != "" && verdict != "candidates" {
		state = verdict
	}
	return out, len(raw) > len(items), state, nil
}

func rankValues(s Source, pick string, data map[string]any, selectors []map[string]string) ([]map[string]any, bool, error) {
	type column struct{ from, label, val string }
	registry := map[string]column{
		"query_promql": {"items", "", "value"}, "log_overview": {"templates", "template", "count"},
		"log_stats/services": {"services", "service", "count"}, "log_stats/levels": {"levels", "level", "count"},
		"platform": {"items", "label", "value"},
	}
	key := s.Kind
	if key == "log_stats" {
		key += "/" + pick
	}
	col, ok := registry[key]
	if !ok {
		return nil, false, Issue{Code: "pick_invalid", Hint: pick}
	}
	if s.Kind == "query_promql" && str(data["mode"]) == "range" {
		return nil, false, Issue{Code: "pick_incompatible", Hint: "vector.topk requires an instant query"}
	}
	var groupBy string
	if len(selectors) == 1 && len(selectors[0]) == 1 {
		groupBy = selectors[0]["by"]
		if groupBy != "" {
			selectors = nil
		}
	}
	out := []map[string]any{}
	seenGrouping := false
	groups := map[string]int{}
	for _, raw := range list(data[col.from]) {
		row := record(raw)
		n, ok := numberValue(row[col.val])
		if !ok {
			continue
		}
		labels := labelsOf(row)
		if len(selectors) > 0 && !slices.ContainsFunc(selectors, func(selector map[string]string) bool { return matches(labels, selector) }) {
			continue
		}
		label := str(row[col.label])
		if groupBy != "" {
			label = labels[groupBy]
			if label == "" {
				continue
			}
			seenGrouping = true
			if i, exists := groups[label]; exists {
				// Do not assume arbitrary gauges or rates can be summed. Keep the top observed value.
				if count(out[i]["value"]) < n {
					out[i]["value"] = n
				}
				continue
			}
			groups[label] = len(out)
		}
		out = append(out, map[string]any{
			"label": cmp.Or(label, labelName(labels)), "value": n, "labels": labels,
			"unit": cmp.Or(str(row["unit"]), unitOf(s, metricOf(s, data, labels, pick), pick)),
		})
		if s.Kind == "log_overview" {
			out[len(out)-1]["id"], out[len(out)-1]["service"], out[len(out)-1]["level"] = row["id"], row["service"], row["level"]
			out[len(out)-1]["unit"] = "count"
		}
	}
	if groupBy != "" && !seenGrouping && len(list(data[col.from])) > 0 {
		return nil, false, Issue{Code: "pick_invalid", Hint: "group label is absent"}
	}
	slices.SortStableFunc(out, func(a, b map[string]any) int { return cmp.Compare(count(b["value"]), count(a["value"])) })
	return out, count(data["omitted"]) > 0 || count(record(data["rest"])["templates"]) > 0, nil
}

var tableColumns = map[string][]string{
	"show_ui":              {"c1", "c2", "c3", "c4", "c5", "c6"},
	"get_service_overview": {"name", "namespace", "environment", "status", "error_rate", "p99_seconds"},
	"brief_security":       {"host", "rule", "severity", "status", "title"},
	"brief_month":          {"title", "severity", "service", "duration_minutes", "root_cause", "postmortem", "status"},
	"brief_month_actions":  {"text", "owner", "status", "incident"},
	"postmortem_actions":   {"text", "type", "owner", "due", "status"},
	"postmortem_disposal":  {"at", "kind", "title", "object", "status", "finished_at"},
	"inspection_run":       {"device_name", "device_id", "check_id", "status", "previous_status", "change", "unit", "value"},
	"query_promql":         {"label", "value", "unit"},
	"log_overview":         {"id", "template", "service", "level", "count", "baseline_count", "change", "rate_ratio"},
	"log_stats":            {"service", "level", "count"},
	"security":             {"host", "rule", "severity", "status", "count", "category", "title"},
	"platform":             {"id", "name", "label", "title", "object", "host", "service", "status", "value", "unit", "count", "kind", "metric", "mount", "usage", "growth", "days_remaining", "ready", "cpu", "memory", "restarts", "category", "at"},
}

const DefaultTableLimit = 20

func table(b Block, s Source, data map[string]any) (any, bool, string, error) {
	for _, column := range b.Columns {
		if !slices.Contains(tableColumns[s.Kind], column.Key) ||
			(s.Kind == "log_stats" && column.Key != "count" && b.Pick != column.Key+"s") {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "column " + column.Key + " is not registered"}
		}
	}
	key := "rows"
	switch s.Kind {
	case "get_service_overview":
		key = "services"
	case "log_stats":
		key = b.Pick
	case "log_overview":
		key = "templates"
	}
	raw := list(data[key])
	total := len(raw)
	view := s.figure
	if view != nil && (s.Kind != "show_ui" || b.Pick != "frozen" || b.Sort != nil || b.Limit != 0 ||
		!slices.Equal(view.columns, b.Columns) || view.rows != total) {
		// A restricted or reordered table cannot inherit the original figure or its row identities.
		view = nil
	}
	if view != nil && view.display != nil && total == 0 {
		return nil, false, "missing", nil
	}
	if s.Kind == "brief_month_actions" {
		if n, ok := numberValue(data["total"]); ok && n > float64(total) && float64(int(n)) == n {
			total = int(n)
		}
	}
	sourceClipped := s.Kind == "show_ui" && trueValue(data["partial"])
	if s.Kind == "query_promql" {
		items, clipped, err := rankValues(s, b.Pick, data, nil)
		if err != nil {
			return nil, false, "", err
		}
		raw, sourceClipped = make([]any, 0, len(items)), clipped
		for _, item := range items {
			raw = append(raw, item)
		}
		total = len(raw)
	}
	items := make([]map[string]any, 0, len(raw))
	for _, row := range raw {
		item := map[string]any{}
		for _, col := range b.Columns {
			v := record(row)[col.Key]
			switch v := v.(type) {
			case float64, bool:
				item[col.Key] = v
			case string:
				if view != nil && view.display != nil {
					// Structured displays are already bounded by the panel and evidence limits.
					// Clipping a detail would give an exact selection different data from the figure.
					item[col.Key] = v
				} else {
					item[col.Key] = truncate(v, 360)
				}
				if s.Kind == "show_ui" && item[col.Key] != v {
					sourceClipped = true
				}
			default:
				item[col.Key] = nil
			}
		}
		items = append(items, item)
	}
	if order := b.Sort; order != nil {
		slices.SortStableFunc(items, func(a, b map[string]any) int {
			left, right := a[order.Key], b[order.Key]
			if left == nil || right == nil {
				return cmp.Compare(boolInt(left == nil), boolInt(right == nil))
			}
			diff := strings.Compare(fmt.Sprint(left), fmt.Sprint(right))
			if l, ok := numberValue(left); ok {
				if r, ok := numberValue(right); ok {
					diff = cmp.Compare(l, r)
				}
			}
			if order.Direction == "desc" {
				return -diff
			}
			return diff
		})
	}
	length := min(len(items), cmp.Or(b.Limit, DefaultTableLimit))
	out := map[string]any{"columns": b.Columns, "total": total}
	if view != nil {
		if view.display != nil {
			out["figure"] = view.display
			length = len(items)
		}
		if view.binding != nil && length == total {
			out["binding"] = view.binding
		}
	}
	out["rows"] = items[:length]
	return out, sourceClipped || length < total, resultState(length), nil
}

func boolInt(ok bool) int {
	if ok {
		return 1
	}
	return 0
}

func labelName(labels map[string]string) string {
	for _, k := range []string{"service_name", "service", "pod", "instance", "host", "__name__"} {
		if labels[k] != "" {
			return labels[k]
		}
	}
	var parts []string
	for k, v := range labels {
		parts = append(parts, k+"="+v)
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}

func resultState(n int) string {
	if n > 0 {
		return "ok"
	}
	return "missing"
}

func itemID(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func scorecard(kind string, data map[string]any) (map[string]any, string) {
	dimensions := []map[string]any{}
	coverage := map[string]any{"passed": 0.0, "judged": 0.0, "unknown": 0.0}
	score := any(nil)
	var deductions []map[string]any
	switch kind {
	case "inspection_run", "security":
		pass, passOK := numberValue(data["pass"])
		unknown := count(data["nodata"])
		total, totalOK := numberValue(data["total"])
		if kind == "inspection_run" {
			warn, warnOK := numberValue(data["warn"])
			fail, failOK := numberValue(data["fail"])
			total, totalOK = pass+warn+fail, warnOK && failOK
			deductions = []map[string]any{{"key": "warn", "count": warn}, {"key": "fail", "count": fail}}
		} else {
			unknown = count(data["unknown"])
			deductions = []map[string]any{{"key": "fail", "count": max(0, total-pass)}}
			coverage["scanned"] = data["scanned"]
		}
		coverage["passed"], coverage["judged"], coverage["unknown"] = pass, total, unknown
		if devices, ok := numberValue(data["devices"]); ok {
			coverage["devices"] = devices
		}
		if covered, ok := numberValue(data["covered_devices"]); ok {
			coverage["covered_devices"] = covered
		}
		if passOK && totalOK && pass >= 0 && total > 0 && pass <= total {
			score = 100 * pass / total
		}
	case "health":
		sum, eligible := 0.0, 0
		for _, name := range []string{"hosts", "kube", "services", "security"} {
			dim := record(record(data["dimensions"])[name])
			pass, passOK := numberValue(dim["pass"])
			total, totalOK := numberValue(dim["total"])
			unknown := count(dim["unknown"])
			row := map[string]any{"key": name, "passed": pass, "judged": total, "unknown": unknown, "score": nil}
			coverage["passed"] = count(coverage["passed"]) + pass
			coverage["judged"] = count(coverage["judged"]) + total
			coverage["unknown"] = count(coverage["unknown"]) + unknown
			if passOK && totalOK && pass >= 0 && total > 0 && pass <= total {
				part := pass * 100 / total
				row["score"] = part
				sum += part
				eligible++
				deductions = append(deductions, map[string]any{"key": name, "count": total - pass})
			}
			dimensions = append(dimensions, row)
		}
		if eligible == len(dimensions) {
			score = sum / float64(eligible)
		}
	}
	state := "ok"
	if score == nil {
		state = "missing"
	}
	return map[string]any{"score": score, "dimensions": dimensions, "coverage": coverage, "deductions": deductions}, state
}
