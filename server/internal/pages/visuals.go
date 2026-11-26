package pages

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type highlight struct {
	IDs   []string        `json:"ids,omitempty"`
	Text  string          `json:"text,omitempty"`
	Start json.RawMessage `json:"start,omitempty"`
	End   json.RawMessage `json:"end,omitempty"`
}

func parseHighlight(raw json.RawMessage) (highlight, error) {
	var h highlight
	if len(raw) == 0 {
		return h, nil
	}
	raw = bytes.TrimSpace(raw)
	invalid := Issue{At: "highlight", Code: "schema_invalid", Hint: "invalid highlight selector"}
	if len(raw) == 0 {
		return h, invalid
	}
	switch raw[0] {
	case '"':
		var id string
		if json.Unmarshal(raw, &id) != nil {
			return h, invalid
		}
		h.IDs = []string{id}
	case '[':
		if json.Unmarshal(raw, &h.IDs) != nil {
			return h, invalid
		}
	case '{':
		if strictJSON(raw, &h) != nil {
			return h, invalid
		}
	default:
		return h, invalid
	}
	if len(h.IDs) > 20 || !short(h.Text, 120) {
		return h, invalid
	}
	for _, id := range h.IDs {
		if !present(id) || !short(id, 120) {
			return h, invalid
		}
	}
	if len(h.Start) > 0 || len(h.End) > 0 {
		start, startOK := encodedTime(h.Start)
		end, endOK := encodedTime(h.End)
		if !startOK || !endOK || start > end {
			return h, invalid
		}
	}
	return h, nil
}

func encodedTime(raw json.RawMessage) (float64, bool) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return 0, false
	}
	return timestamp(v)
}

type event struct {
	At          float64        `json:"at"`
	Kind        string         `json:"kind"`
	Label       string         `json:"label,omitempty"`
	LabelKey    string         `json:"label_key,omitempty"`
	LabelParams map[string]any `json:"label_params,omitempty"`
	Ref         string         `json:"ref"`
	Index       int            `json:"index"`
	sourceKind  string
	// Phase is the incident phase of a postmortem event (onset, detect, diagnose, mitigate, recover,
	// review); other sources leave it empty.
	Phase string `json:"phase,omitempty"`
}

func timelineOf(s Source, data map[string]any) []event {
	out := []event{}
	add := func(at any, kind, label string, index int) {
		if ms, ok := timestamp(at); ok {
			out = append(out, event{At: ms, Kind: kind, Label: truncate(label, 80), Ref: s.Ref, Index: index})
		}
	}
	switch s.Kind {
	case "get_restarts":
		for i, raw := range list(data["items"]) {
			row := record(raw)
			add(row["down_at"], "restart", str(row["name"]), 2*i)
			add(row["up_at"], "recovery", str(row["name"]), 2*i+1)
		}
	case "get_rca_candidates":
		add(data["alert_at"], "first_alert", "", 0)
		add(record(data["window"])["start"], "window_start", "", 1)
		add(record(data["window"])["end"], "window_end", "", 2)
		for i, raw := range list(data["candidates"]) {
			row := record(raw)
			add(record(row["onset"])["start"], "root_cause", str(row["object"]), i+3)
		}
	default:
		for i, raw := range list(data["events"]) {
			row := record(raw)
			if ms, ok := timestamp(row["at"]); ok {
				out = append(out, event{At: ms, Kind: str(row["kind"]), Label: truncate(str(row["label"]), 80),
					LabelKey: str(row["label_key"]), LabelParams: record(row["label_params"]), Ref: s.Ref, Index: i})
				if s.Kind == "postmortem" {
					out[len(out)-1].Phase = str(row["phase"])
				}
			}
		}
	}
	return out
}

func (r *resolver) timeline(b Block) (any, bool, string, error) {
	events := []event{}
	clipped := false
	for _, ref := range b.Sources {
		s, _ := r.source(ref)
		if !Registered("timeline", s.Kind, "events") {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "source does not supply timeline events"}
		}
		data, err := r.object(s)
		if err != nil {
			return nil, false, "", err
		}
		for _, event := range timelineOf(s, data) {
			event.sourceKind = s.Kind
			events = append(events, event)
		}
		clipped = clipped || count(data["total"]) > float64(len(list(data["items"]))) && s.Kind == "get_restarts"
	}
	for _, mark := range b.Marks {
		i := slices.IndexFunc(events, func(e event) bool { return e.Ref == mark.Ref && e.Index == mark.Index })
		if i < 0 {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "timeline mark points to a missing time"}
		}
		events[i].Label = mark.Label
		events[i].LabelKey, events[i].LabelParams = "", nil
	}
	total := len(events)
	priority := func(e event) int {
		if e.Phase != "" {
			return 0
		}
		switch e.Kind {
		case "first_alert", "onset", "root_cause", "recovery", "resolved":
			return 0
		case "alert":
			return 1
		}
		return 2
	}
	if total > 20 {
		slices.SortStableFunc(events, func(a, b event) int { return cmp.Compare(priority(a), priority(b)) })
		events = events[:20]
	}
	slices.SortStableFunc(events, func(a, b event) int { return cmp.Compare(a.At, b.At) })
	return map[string]any{"events": events, "total": total, "omitted": total - len(events)}, clipped || total > len(events), resultState(len(events)), nil
}

func topology(b Block, data map[string]any) (any, bool, string, error) {
	h, _ := parseHighlight(b.Highlight)
	raw := list(data["nodes"])
	nodes := map[string]map[string]any{}
	names := map[string]string{}
	ids := []string{}
	for _, item := range raw {
		row := record(item)
		id, name := itemID(row["id"]), str(row["name"])
		if id == "" {
			continue
		}
		if _, exists := names[name]; exists {
			names[name] = ""
		} else {
			names[name] = id
		}
		ids, nodes[id] = append(ids, id), row
	}
	idOf := func(value string) string {
		if _, ok := nodes[value]; ok {
			return value
		}
		return names[value]
	}
	center := idOf(b.Center)
	if center == "" {
		return nil, false, "missing", nil
	}
	type edge struct{ from, to, relation, state string }
	edges := []edge{}
	adj := map[string][]string{}
	for _, item := range append(slices.Clone(list(data["edges"])), list(data["pending_edges"])...) {
		row := record(item)
		from := cmp.Or(itemID(row["from_id"]), idOf(itemID(row["from"])))
		to := cmp.Or(itemID(row["to_id"]), idOf(itemID(row["to"])))
		if nodes[from] == nil || nodes[to] == nil || from == to {
			continue
		}
		edges = append(edges, edge{from, to, str(row["relation"]), str(row["state"])})
		adj[from], adj[to] = append(adj[from], to), append(adj[to], from)
	}
	order := []string{center}
	parent := map[string]string{center: ""}
	depth := map[string]int{center: 0}
	for i := 0; i < len(order); i++ {
		id := order[i]
		if depth[id] >= b.Depth {
			continue
		}
		for _, next := range adj[id] {
			if _, seen := parent[next]; seen {
				continue
			}
			parent[next], depth[next] = id, depth[id]+1
			order = append(order, next)
		}
	}
	selected := map[string]bool{center: true}
	highlighted := map[string]bool{}
	for _, target := range h.IDs {
		id := idOf(target)
		if id == "" {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "topology highlight is absent or ambiguous"}
		}
		if _, reachable := parent[id]; !reachable {
			continue
		}
		path := []string{}
		for at := id; at != "" && !selected[at]; at = parent[at] {
			path = append(path, at)
		}
		if len(selected)+len(path) <= 8 {
			for _, pathID := range path {
				selected[pathID] = true
			}
			highlighted[id] = true
		}
	}
	for _, id := range order {
		if len(selected) == 8 {
			break
		}
		selected[id] = true
	}
	cards := []map[string]any{}
	for _, id := range order {
		if selected[id] {
			card := choose(nodes[id], "id", "name", "kind", "status", "presence", "subtype")
			card["hops"], card["highlight"] = depth[id], highlighted[id]
			cards = append(cards, card)
		}
	}
	links := []map[string]string{}
	for _, e := range edges {
		if selected[e.from] && selected[e.to] {
			links = append(links, map[string]string{"from": e.from, "to": e.to, "relation": e.relation, "state": e.state})
		}
	}
	route := "/topology?node=" + url.QueryEscape(center)
	return map[string]any{"center": center, "nodes": cards, "edges": links, "path": route}, len(selected) < len(ids) || data["omitted"] != nil, "ok", nil
}

func waterfall(b Block, data map[string]any) (any, bool, string, error) {
	h, _ := parseHighlight(b.Highlight)
	marked := func(id string) bool { return slices.Contains(h.IDs, id) }
	raw := list(data[b.Pick])
	rows := []map[string]any{}
	ids := map[string]bool{}
	if b.Pick == "ranges" {
		for _, item := range raw {
			row := record(item)
			start, startOK := timestamp(row["start"])
			end, endOK := timestamp(row["end"])
			if !startOK || !endOK || end < start {
				continue
			}
			id := itemID(row["id"])
			entry := choose(row, "id", "label", "kind", "service", "status")
			entry["start"], entry["end"], entry["duration_ms"], entry["highlight"] = start, end, end-start, marked(id)
			rows, ids[id] = append(rows, entry), true
		}
		if !validHighlights(h, ids) {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "range highlight does not exist"}
		}
		slices.SortStableFunc(rows, func(a, b map[string]any) int {
			return cmp.Compare(boolInt(trueValue(b["highlight"])), boolInt(trueValue(a["highlight"])))
		})
		total := len(rows)
		rows = rows[:min(total, 30)]
		slices.SortStableFunc(rows, func(a, b map[string]any) int { return cmp.Compare(count(a["start"]), count(b["start"])) })
		return map[string]any{"rows": rows, "total": total, "pick": b.Pick}, total > len(rows), resultState(len(rows)), nil
	}
	byID := map[string]map[string]any{}
	for _, item := range raw {
		row := record(item)
		if id := str(row["span_id"]); id != "" {
			byID[id], ids[id] = row, true
		}
	}
	if !validHighlights(h, ids) {
		return nil, false, "", Issue{Code: "pick_invalid", Hint: "span highlight does not exist"}
	}
	chosen := map[string]bool{}
	selectPath := func(id string) {
		var path []string
		for at := id; at != "" && !chosen[at] && byID[at] != nil && !slices.Contains(path, at); at = str(byID[at]["parent_id"]) {
			path = append(path, at)
		}
		if len(path)+len(chosen) <= 30 {
			for _, at := range path {
				chosen[at] = true
			}
			return
		}
		if len(chosen) < 30 && marked(id) {
			chosen[id] = true
		}
	}
	for _, id := range h.IDs {
		selectPath(id)
	}
	order := slices.Clone(raw)
	slices.SortStableFunc(order, func(a, b any) int {
		left, right := record(a), record(b)
		if diff := cmp.Compare(boolInt(right["status"] == "error"), boolInt(left["status"] == "error")); diff != 0 {
			return diff
		}
		return cmp.Compare(count(right["duration_ms"]), count(left["duration_ms"]))
	})
	for _, item := range order {
		selectPath(str(record(item)["span_id"]))
	}
	for _, item := range raw {
		row := record(item)
		id := str(row["span_id"])
		if chosen[id] {
			out := choose(row, "span_id", "parent_id", "service", "operation", "kind", "offset_ms", "duration_ms", "clock_skew_ms", "status", "status_message", "attributes")
			out["highlight"] = marked(id)
			rows = append(rows, out)
		}
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return cmp.Compare(count(a["offset_ms"]), count(b["offset_ms"])) })
	out := choose(data, "trace_id", "start", "duration_ms", "environment", "partial")
	if start, ok := timestamp(out["start"]); ok {
		out["start"] = start
	}
	out["rows"], out["pick"], out["total"] = rows, b.Pick, max(float64(len(raw)), count(data["span_count"]))
	if traceID := str(data["trace_id"]); traceID != "" {
		q := url.Values{"tab": {"traces"}, "trace": {traceID}}
		if env := str(data["environment"]); env != "" {
			q.Set("environment", env)
		}
		out["path"] = "/explore?" + q.Encode()
	}
	return out, len(raw) > len(rows) || count(data["omitted_spans"]) > 0 || trueValue(data["partial"]), resultState(len(rows)), nil
}

func validHighlights(h highlight, ids map[string]bool) bool {
	for _, id := range h.IDs {
		if !ids[id] {
			return false
		}
	}
	return true
}

func logExcerpt(b Block, data map[string]any) (any, bool, string, error) {
	h, _ := parseHighlight(b.Highlight)
	text := cmp.Or(h.Text, strings.Join(h.IDs, " "))
	src := list(data["lines"])
	indexes := b.Rows
	if len(indexes) == 0 {
		indexes = make([]int, min(8, len(src)))
		for i := range indexes {
			indexes[i] = i
		}
	}
	rows := []map[string]any{}
	clipped := len(indexes) < len(src) || trueValue(data["has_more"]) || trueValue(data["more"]) || count(data["lines_clipped"]) > 0
	highlightFound := false
	for _, i := range indexes {
		if i >= len(src) {
			return nil, false, "", Issue{Code: "pick_invalid", Hint: "log line index is not present"}
		}
		row := record(src[i])
		rawLine := str(row["line"])
		out := choose(row, "level", "service", "host", "trace_id")
		if out["host"] == nil {
			if host := str(record(data["common_labels"])["host"]); host != "" {
				out["host"] = host
			}
		}
		out["index"], out["line"] = i, truncate(rawLine, 1600)
		if at, ok := timestamp(row["time"]); ok {
			out["at"] = at
		}
		if text != "" && strings.Contains(str(out["line"]), text) {
			out["highlight"], highlightFound = text, true
		}
		rows = append(rows, out)
		clipped = clipped || !short(rawLine, 1600)
	}
	if text != "" && !highlightFound && len(rows) > 0 {
		return nil, false, "", Issue{Code: "pick_invalid", Hint: "highlight text does not occur in selected lines"}
	}
	return map[string]any{"lines": rows, "total": len(src)}, clipped, resultState(len(rows)), nil
}

type sample struct {
	at    float64
	value *float64
}

func samplesOf(raw []any) []sample {
	out := []sample{}
	for _, v := range raw {
		p := list(v)
		if len(p) != 2 {
			continue
		}
		at, ok := timestamp(p[0])
		if !ok {
			continue
		}
		s := sample{at: at}
		if value, ok := numberValue(p[1]); ok {
			s.value = &value
		}
		out = append(out, s)
	}
	slices.SortStableFunc(out, func(a, b sample) int { return cmp.Compare(a.at, b.at) })
	return out
}

// Keep endpoints and each bucket's extrema in chronological order. Retain a gap marker
// with a mixed bucket, so an absent reading does not become a continuous signal.
func sampleExtrema(points []sample, limit int) []sample {
	if len(points) <= limit {
		return points
	}
	out := []sample{points[0]}
	buckets := max(1, (limit-2)/3)
	for i := range buckets {
		start := 1 + i*(len(points)-2)/buckets
		end := 1 + (i+1)*(len(points)-2)/buckets
		lo, hi, gap := -1, -1, -1
		for j := start; j < end; j++ {
			v := points[j].value
			if v == nil {
				if gap < 0 {
					gap = j
				}
				continue
			}
			if lo < 0 || *v < *points[lo].value {
				lo = j
			}
			if hi < 0 || *v > *points[hi].value {
				hi = j
			}
		}
		if limit == 4 && lo >= 0 {
			gap = -1
		}
		indexes := []int{lo, hi, gap}
		slices.Sort(indexes)
		for _, j := range slices.Compact(indexes) {
			if j >= 0 && len(out) < limit-1 {
				out = append(out, points[j])
			}
		}
	}
	return append(out, points[len(points)-1])
}

func (r *resolver) chart(b Block, s Source, data map[string]any, metrics *[]chartMetricGroup) (any, bool, string, error) {
	h, _ := parseHighlight(b.Highlight)
	out := map[string]any{"kind": b.Kind, "unit": b.Unit}
	if b.Palette != "" {
		out["palette"] = b.Palette
	}
	if b.Stack || b.Kind == "stacked_bar" {
		out["stack"] = true
	}
	if b.Orientation != "" {
		out["orientation"] = b.Orientation
	}
	var threshold ResolvedField
	if b.ThresholdRef != nil {
		f := *b.ThresholdRef
		f.Unit = cmp.Or(f.Unit, b.Unit)
		field, err := r.field("stats", f)
		if err != nil {
			return nil, false, "", err
		}
		if field.State == "ok" {
			if _, ok := numberValue(field.Value); !ok {
				return nil, false, "", Issue{Code: "pick_incompatible", Hint: "threshold must be numeric"}
			}
		}
		threshold = field
		out["threshold"] = field
	}
	state, clipped := "missing", false
	visible := map[string]bool{}
	switch {
	case b.Type == "sparkline" || oneOf(b.Kind, "line", "area"):
		if b.Type != "sparkline" && !oneOf(b.Pick, "series", "rows") {
			return nil, false, "", Issue{Code: "pick_incompatible", Hint: "line and area require series or timestamped rows"}
		}
		if s.Kind == "query_promql" && str(data["mode"]) == "instant" {
			return nil, false, "", Issue{Code: "pick_incompatible", Hint: "time series requires a range query"}
		}
		primary, cached, err := chartSeries(b, s, data, visible)
		if err != nil {
			return nil, false, "", err
		}
		if (b.Palette == "trend" || b.ChartStats) && len(primary) > 0 {
			unit := str(primary[0].view["unit"])
			original := len(primary)
			primary = slices.DeleteFunc(primary, func(line chartLine) bool {
				from := str(line.view["unit"])
				_, compatible := convertUnit(line.rollup.magnitude, from, unit)
				return from != unit && !(b.ChartStats && compatible)
			})
			cached = cached || original != len(primary)
		}
		leftUnit := b.Unit
		if b.ChartStats {
			distinguishReportLines(primary)
			leftUnit = reportLineGroup(primary, b.Ref, b.Unit, threshold, metrics)
			out["unit"] = leftUnit
		}
		series := make([]map[string]any, 0, len(primary))
		for _, line := range primary {
			series = append(series, line.view)
		}
		if other := b.SecondaryRef; other != nil {
			second, err := r.source(other.Ref)
			if err != nil {
				return nil, false, "", err
			}
			secondData, err := r.object(second)
			if err != nil {
				return nil, false, "", err
			}
			if !Registered("chart", second.Kind, other.Pick) || second.Kind == "query_promql" && str(secondData["mode"]) != "range" {
				return nil, false, "", Issue{Code: "pick_incompatible", Hint: "the second axis requires a range series"}
			}
			secondary := b
			secondary.Ref, secondary.Pick, secondary.Unit = other.Ref, other.Pick, other.Unit
			lines, partial, err := chartSeries(secondary, second, secondData, visible)
			if err != nil {
				return nil, false, "", err
			}
			rightUnit := other.Unit
			if b.ChartStats {
				distinguishReportLines(lines)
				rightUnit = reportLineGroup(lines, other.Ref, other.Unit, ResolvedField{}, metrics)
			} else {
				for _, row := range series {
					row["label"] = str(row["label"]) + " (" + str(row["unit"]) + ")"
				}
			}
			for _, line := range lines {
				if !b.ChartStats {
					line.view["label"] = str(line.view["label"]) + " (" + str(line.view["unit"]) + ")"
				}
				line.view["axis"] = 1
				series = append(series, line.view)
			}
			out["axis_units"] = []string{leftUnit, rightUnit}
			cached = cached || partial
		}
		out["series"], clipped, state = series, cached, resultState(len(series))
	case oneOf(b.Kind, "bar", "stacked_bar", "pie", "donut"):
		values, partial, err := chartValues(b, s, data)
		if err != nil {
			return nil, false, "", err
		}
		for _, row := range values {
			visible[str(row["label"])] = true
			if unit := str(row["unit"]); b.Unit != "" && unit != "" && b.Unit != unit {
				raw := count(row["value"])
				value, ok := convertUnit(raw, unit, b.Unit)
				if !ok {
					return nil, false, "", Issue{Code: "pick_incompatible", Hint: "category units are not compatible"}
				}
				row["original_value"], row["original_unit"], row["value"], row["unit"] = raw, unit, value, b.Unit
			}
		}
		if b.ChartStats {
			out["unit"] = reportValueUnits(values, b.Unit)
		}
		if oneOf(b.Kind, "pie", "donut") {
			if slices.ContainsFunc(values, func(row map[string]any) bool { return count(row["value"]) < 0 }) {
				return nil, false, "", Issue{Code: "pick_incompatible", Hint: "pie and donut require nonnegative values"}
			}
			limit := min(8, cmp.Or(b.Limit, 8))
			if len(values) > limit {
				rest := 0.0
				for _, row := range values[limit-1:] {
					rest += count(row["value"])
				}
				values = append(values[:limit-1], map[string]any{"key": "other", "value": rest, "unit": values[limit-1]["unit"]})
				partial = true
			}
			out["slices"] = values
		} else {
			if b.Palette == "rank" {
				slices.SortStableFunc(values, func(a, b map[string]any) int { return cmp.Compare(count(b["value"]), count(a["value"])) })
				if len(values) > 0 {
					unit := str(values[0]["unit"])
					original := len(values)
					values = slices.DeleteFunc(values, func(row map[string]any) bool { return str(row["unit"]) != unit })
					partial = partial || original != len(values)
					for _, row := range values {
						row["label"] = cmp.Or(str(row["label"]), "value")
						delete(row, "series")
					}
				}
			}
			categoryLimit := 20
			if s.Kind == "brief_month" {
				categoryLimit = 31
			}
			values, clipped = capCategories(values, min(categoryLimit, cmp.Or(b.Limit, categoryLimit)))
			for _, row := range values {
				if s.Kind == "log_stats" {
					if semantic := logSemantic(str(row["series"])); semantic != "" {
						row["semantic"] = semantic
					}
				}
			}
			out["categories"] = values
			if b.Kind == "bar" && !b.Stack && b.Key != "forecast" && len(values) > 0 &&
				oneOf(cmp.Or(str(out["unit"]), str(values[0]["unit"])), "%", "ratio") &&
				!slices.ContainsFunc(values, func(row map[string]any) bool {
					unit := cmp.Or(str(row["unit"]), str(out["unit"]))
					pct, ok := convertUnit(count(row["value"]), unit, "%")
					return !ok || pct < 0 || pct > 100
				}) {
				unit := reportValueUnits(values, str(out["unit"]))
				out["unit"], out["scale"] = unit, "percent_fixed"
				if threshold, ok := out["threshold"].(ResolvedField); ok && threshold.State == "ok" {
					value, ok := convertUnit(count(threshold.Value), cmp.Or(threshold.Unit, unit), unit)
					if !ok {
						return nil, false, "", Issue{Code: "pick_incompatible", Hint: "threshold unit is not a percentage or ratio"}
					}
					threshold.Value, threshold.Unit = value, unit
					out["threshold"] = threshold
				}
				if b.ThresholdRef == nil && (s.Kind == "brief_host_disk" || b.TitleKey == "pages.panels.currentWaterlineTop") {
					out["thresholds"] = []map[string]any{
						{"value": 80, "unit": "%", "tone": "warn"},
						{"value": 90, "unit": "%", "tone": "bad"},
					}
				}
			}
		}
		clipped, state = clipped || partial, resultState(len(values))
		if metrics != nil && state == "ok" {
			metric := cmp.Or(str(data["metric"]), s.Metric)
			if s.Kind == "query_promql" {
				metric = cmp.Or(promChartIdentity(str(data["query"])).metric, metric)
			}
			*metrics = append(*metrics, chartValueMetrics(b.Ref, b.Pick, values, metricPolarity(metric, "")))
		}
	case oneOf(b.Kind, "gauge", "progress"):
		if !oneOf(b.Pick, "value", "series.last") {
			return nil, false, "", Issue{Code: "pick_incompatible", Hint: "gauge and progress require a scalar value"}
		}
		f := Field{Ref: b.Ref, Pick: b.Pick, Unit: b.Unit}
		if len(b.Series) == 1 {
			f.Series = b.Series[0]
		}
		field, err := r.field("stats", f)
		if err != nil {
			return nil, false, "", err
		}
		if field.State == "ok" {
			value, ok := numberValue(field.Value)
			if !ok {
				return nil, false, "", Issue{Code: "pick_incompatible", Hint: "gauge and progress require a number"}
			}
			if b.ChartStats {
				unit := reportUnit(field.Unit, math.Abs(value))
				field.Value, _ = convertUnit(value, field.Unit, unit)
				field.Unit, out["unit"] = unit, unit
			}
			if metrics != nil {
				field.LabelKey = "pages.metrics.current"
				field.setCompare(map[string]ResolvedField{"threshold": threshold})
				*metrics = append(*metrics, chartMetricGroup{label: observationLabel{key: "blocks.defaultTitle.stats"}, items: []ResolvedField{field}})
			}
		}
		out["field"], state = field, field.State
	case oneOf(b.Kind, "scatter", "heatmap"):
		var points []map[string]any
		var trimmed bool
		if b.Kind == "heatmap" && b.Pick == "histogram" && str(data["mode"]) == "range" {
			points, trimmed = histogramCells(data)
			out["time_x"] = true
		} else if b.Pick == "points" {
			points, trimmed = chartPoints(b, data)
		} else {
			return nil, false, "", Issue{Code: "pick_incompatible", Hint: "scatter and heatmap require points"}
		}
		for _, p := range points {
			visible[str(p["label"])] = true
		}
		if b.ChartStats && b.Kind == "heatmap" {
			out["unit"] = reportValueUnits(points, cmp.Or(b.Unit, str(data["unit"])))
		}
		out["points"], clipped, state = points, trimmed, resultState(len(points))
		if metrics != nil && state == "ok" {
			*metrics = append(*metrics, chartValueMetrics(b.Ref, b.Pick, points, "neutral"))
		}
	case b.Kind == "sankey":
		if b.Pick != "links" {
			return nil, false, "", Issue{Code: "pick_incompatible", Hint: "sankey requires links"}
		}
		links, nodes, trimmed := chartLinks(b, data)
		for _, node := range nodes {
			visible[node] = true
		}
		out["links"], out["nodes"], clipped, state = links, nodes, trimmed, resultState(len(links))
	}
	if !validHighlights(h, visible) {
		return nil, false, "", Issue{Code: "pick_invalid", Hint: "chart highlight does not match a data label"}
	}
	if len(b.Highlight) > 0 {
		resolved := map[string]any{"ids": h.IDs, "text": h.Text}
		if len(h.Start) > 0 {
			resolved["start"], _ = encodedTime(h.Start)
			resolved["end"], _ = encodedTime(h.End)
		}
		out["highlight"] = resolved
	}
	if state == "ok" && b.exploreURL != "" {
		out["explore_url"] = b.exploreURL
	}
	return out, clipped, state, nil
}

func chartSeries(b Block, s Source, data map[string]any, visible map[string]bool) ([]chartLine, bool, error) {
	series := []chartLine{}
	raw := list(data["series"])
	var window [2]float64
	var identity chartIdentity
	frozenProm := reportPromSource(s)
	prom := s.Kind == "query_promql" || frozenProm
	if prom {
		identity = promChartIdentity(str(data["query"]))
		window = rangeWindow(data)
	}
	if s.Kind == "log_stats" {
		raw = logSeries(data)
	}
	by := chartGroupBy(b)
	if s.Truncated {
		return nil, true, nil
	}
	if b.Pick == "rows" {
		if trueValue(data["truncated"]) || trueValue(data["partial"]) || count(data["total"]) > float64(len(list(data["rows"]))) {
			return nil, true, nil
		}
		if by != "" && !slices.Contains(tableColumns[s.Kind], by) {
			return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "choose a registered table column"}
		}
		raw = tableSeries(data, by)
		if by != "" && len(raw) == 0 && len(list(data["rows"])) > 0 {
			return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "no timestamped row has the requested grouping column"}
		}
		by = ""
	}
	selected := 0
	clipped := count(data["omitted_series"]) > 0
	for _, item := range raw {
		row := record(item)
		labels := labelsOf(row)
		if by != "" && labels[by] == "" {
			continue
		}
		if b.Type == "sparkline" && len(b.Series) > 0 && !slices.ContainsFunc(b.Series, func(selector map[string]string) bool { return matches(labels, selector) }) {
			continue
		}
		selected++
		label := observationLabel{text: cmp.Or(labels[by], str(row["label"]), labelName(labels))}
		if b.ChartStats || identity.labelKey != "" {
			label = chartSeriesName(identity, s, data, row, labels, by)
		}
		visible[label.text] = true
		if len(series) >= 3 {
			clipped = true
			continue
		}
		// PromQL uses samples for the detailed stored result and points as its sample count.
		points := samplesOf(list(row["samples"]))
		if !prom {
			points = samplesOf(list(row["points"]))
		}
		maxPoints := 120
		if frozenProm {
			maxPoints = 241 // the telemetry default is at most 240 intervals plus the first point
		}
		capPoints := min(maxPoints, cmp.Or(b.Limit, maxPoints))
		var sampled []sample
		if prom {
			points, sampled = promSeriesSamples(points, list(row["data_gaps"]), capPoints)
		} else {
			sampled = sampleExtrema(points, capPoints)
		}
		// A range result samples across the window and keeps both endpoints.
		if window[0] == 0 {
			clipped = clipped || len(sampled) < len(points) || count(row["points"]) > float64(len(points))
		} else if frozenProm {
			clipped = clipped || len(sampled) < len(points)
		}
		if !slices.ContainsFunc(sampled, func(p sample) bool { return p.value != nil }) {
			continue
		}
		metric := cmp.Or(str(data["metric"]), metricOf(s, data, labels, "series"))
		unit := cmp.Or(str(row["unit"]), str(data["unit"]), unitOf(s, metric, "series"), identity.unit)
		pointValues := make([][2]any, 0, len(sampled))
		var originals [][2]any
		for _, p := range sampled {
			value := any(nil)
			if p.value != nil {
				v := *p.value
				if b.Unit != "" && unit != "" {
					converted, ok := convertUnit(v, unit, b.Unit)
					if !ok {
						return nil, false, Issue{Code: "pick_incompatible", Hint: "series units are not compatible"}
					}
					v = converted
				}
				value = v
			}
			pointValues = append(pointValues, [2]any{p.at, value})
			if b.Unit != "" && unit != "" && b.Unit != unit {
				originals = append(originals, [2]any{p.at, p.value})
			}
		}
		resolved := map[string]any{"label": label.text, "labels": labels, "original_unit": unit, "unit": cmp.Or(b.Unit, unit)}
		role := str(row["role"])
		if !oneOf(role, SeriesActual, SeriesPrevious, SeriesBaseline, SeriesForecast) {
			role = SeriesActual
		}
		resolved["role"] = role
		if step := cmp.Or(count(row["step_ms"]), count(data["step_seconds"])*1000, count(record(data["timeline"])["step_seconds"])*1000); step > 0 {
			resolved["step_ms"] = int64(step)
		}
		if window[0] != 0 {
			coverage := promSeriesCoverage(window, count(data["step_seconds"])*1000, row, points)
			resolved["coverage"] = coverage
			if coverage.Observed[0] < coverage.Observed[1] {
				// Use null endpoints for the query domain, leaving unobserved time blank.
				pointValues = extendSeriesDomain(pointValues, window)
				originals = extendSeriesDomain(originals, window)
			}
		}
		resolved["points"] = pointValues
		semantic := logSemantic(labels["level"])
		if semantic == "" && identity.labelKey == "errorRate" {
			semantic = "error"
		}
		if semantic != "" {
			resolved["semantic"] = semantic
		}
		resolved["polarity"] = metricPolarity(cmp.Or(identity.metric, metric), cmp.Or(identity.labelKey, semantic))
		if label.key != "" {
			resolved["label_key"], resolved["label_params"] = label.key, label.params
		}
		if len(originals) > 0 {
			resolved["original_points"] = originals
		}
		line := chartLine{view: resolved}
		if b.ChartStats {
			line.rollup = seriesRollup(s.Kind, row, points)
		}
		series = append(series, line)
	}
	if selected == 0 && len(raw) > 0 && len(b.Series) > 0 {
		return nil, false, Issue{Code: "pick_invalid", Hint: "series selector does not match any labels"}
	}
	return series, clipped, nil
}

// PromQL reports missing evaluation steps separately from its display samples.
func promSeriesSamples(points []sample, gaps []any, limit int) (observed, sampled []sample) {
	if len(points) == 0 {
		return points, points
	}
	first, last := points[0].at, points[len(points)-1].at
	for _, gap := range gaps {
		if at, ok := timestamp(record(gap)["start"]); ok && first < at && at < last {
			points = append(points, sample{at: at})
		}
	}
	if len(gaps) > 0 {
		slices.SortStableFunc(points, func(a, b sample) int { return cmp.Compare(a.at, b.at) })
		points = slices.CompactFunc(points, func(a, b sample) bool {
			return a.at == b.at && a.value == nil && b.value == nil
		})
	}
	if len(points) <= limit {
		return points, points
	}
	var values, breaks []sample
	for _, p := range points {
		if p.value == nil {
			breaks = append(breaks, p)
		} else {
			values = append(values, p)
		}
	}
	if len(breaks) == 0 || len(values) < 2 {
		return points, sampleExtrema(points, limit)
	}
	// Leave room for a break between any two retained observations separated by missing data.
	values = sampleExtrema(values, limit-min(len(breaks), limit/2))
	sampled = append(sampled, values[0])
	for _, p := range values[1:] {
		for len(breaks) > 0 && breaks[0].at <= sampled[len(sampled)-1].at {
			breaks = breaks[1:]
		}
		if len(breaks) > 0 && breaks[0].at < p.at {
			sampled = append(sampled, breaks[0])
		}
		sampled = append(sampled, p)
	}
	return points, sampled
}

func extendSeriesDomain(points [][2]any, window [2]float64) [][2]any {
	if len(points) == 0 {
		return points
	}
	if points[0][0].(float64) > window[0] {
		points = slices.Insert(points, 0, [2]any{window[0], nil})
	}
	if points[len(points)-1][0].(float64) < window[1] {
		points = append(points, [2]any{window[1], nil})
	}
	return points
}

func logSeries(data map[string]any) []any {
	byLevel := map[string][]any{}
	for _, raw := range list(record(data["timeline"])["points"]) {
		point := record(raw)
		for level, n := range record(point["counts"]) {
			byLevel[level] = append(byLevel[level], []any{point["time"], n})
		}
	}
	levels := make([]string, 0, len(byLevel))
	for level := range byLevel {
		levels = append(levels, level)
	}
	slices.Sort(levels)
	var series []any
	for _, level := range levels {
		series = append(series, map[string]any{"label": level, "labels": map[string]any{"level": level}, "points": byLevel[level], "unit": "count"})
	}
	return series
}

func chartValues(b Block, s Source, data map[string]any) ([]map[string]any, bool, error) {
	out := []map[string]any{}
	by := chartGroupBy(b)
	switch {
	case b.Pick == "rows":
		if by != "" && !slices.Contains(tableColumns[s.Kind], by) {
			return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "choose a registered table column"}
		}
		for _, raw := range list(data["rows"]) {
			row := record(raw)
			value, ok := numberValue(row["value"])
			if !ok {
				value, ok = numberValue(row["count"])
			}
			label := cmp.Or(str(row["label"]), str(row["name"]), str(row["device_name"]), str(row["host"]), str(row["category"]))
			group := itemID(row[by])
			if by != "" && group == "" {
				continue
			}
			if !b.Stack && b.Kind != "stacked_bar" {
				label, group = cmp.Or(group, label), ""
			}
			if ok && label != "" {
				out = append(out, map[string]any{"label": label, "series": group, "value": value, "unit": str(row["unit"])})
			}
		}
		if by != "" && len(out) == 0 && len(list(data["rows"])) > 0 {
			return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "no numeric row has the requested grouping column"}
		}
		return out, false, nil
	case s.Kind == "inspection_run":
		if by != "" {
			return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "inspection slices already define their categories"}
		}
		for _, key := range []string{"pass", "warn", "fail", "nodata"} {
			if n, ok := numberValue(data[key]); ok {
				out = append(out, map[string]any{"key": key, "label": key, "label_key": "pages.inspection." + key, "value": n, "unit": "count"})
			}
		}
		return out, false, nil
	case s.Kind == "log_stats" && oneOf(b.Pick, "series", "categories"):
		if by != "" && by != "level" {
			return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "log buckets can be grouped by level"}
		}
		for _, raw := range list(record(data["timeline"])["points"]) {
			point := record(raw)
			at, ok := timestamp(point["time"])
			if !ok {
				continue
			}
			for level, value := range record(point["counts"]) {
				if n, ok := numberValue(value); ok {
					out = append(out, map[string]any{"label": time.UnixMilli(int64(at)).UTC().Format(time.RFC3339Nano), "at": at, "series": level, "value": n, "unit": "count"})
				}
			}
		}
		slices.SortStableFunc(out, func(a, b map[string]any) int {
			if order := cmp.Compare(count(a["at"]), count(b["at"])); order != 0 {
				return order
			}
			return strings.Compare(str(a["series"]), str(b["series"]))
		})
		return out, false, nil
	case oneOf(b.Pick, "vector.topk", "patterns", "levels", "services"):
		if by != "" && (b.Stack || b.Kind == "stacked_bar") {
			rows, clipped, err := rankValues(s, b.Pick, data, nil)
			if err != nil {
				return nil, false, err
			}
			for _, row := range rows {
				labels, _ := row["labels"].(map[string]string)
				group := labels[by]
				if group == "" {
					continue
				}
				category := make(map[string]string, len(labels)-1)
				for key, value := range labels {
					if key != by && key != "__name__" {
						category[key] = value
					}
				}
				row["label"], row["series"] = labelName(category), group
				out = append(out, row)
			}
			if len(rows) > 0 && len(out) == 0 {
				return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "group label is absent"}
			}
			return out, clipped, nil
		}
		return rankValues(s, b.Pick, data, b.Series)
	case oneOf(b.Pick, "categories", "slices"):
		if by != "" {
			return nil, false, Issue{At: "series", Code: "pick_invalid", Hint: "sources with fixed categories already define their groups"}
		}
		for _, raw := range list(data[b.Pick]) {
			row := record(raw)
			if label, value := str(row["label"]), row["value"]; label != "" {
				if _, ok := numberValue(value); ok {
					out = append(out, choose(row, "label", "key", "series", "at", "value", "unit"))
				}
			}
		}
		return out, false, nil
	}
	return nil, false, Issue{Code: "pick_incompatible", Hint: "this chart requires category or slice values"}
}

func chartGroupBy(b Block) string {
	if b.Type == "chart" && len(b.Series) == 1 {
		return b.Series[0]["by"]
	}
	return ""
}

func tableSeries(data map[string]any, by string) []any {
	series := []any{}
	groups := map[[2]string]map[string]any{}
	for _, raw := range list(data["rows"]) {
		row := record(raw)
		at, ok := timestamp(row["at"])
		if !ok {
			continue
		}
		label, unit := itemID(row[by]), str(row["unit"])
		if by != "" && label == "" {
			continue
		}
		key := [2]string{label, unit}
		group, exists := groups[key]
		if !exists {
			group = map[string]any{"label": cmp.Or(label, "value"), "unit": unit}
			groups[key] = group
			series = append(series, group)
		}
		group["points"] = append(list(group["points"]), []any{at, row["value"]})
	}
	return series
}

func capCategories(rows []map[string]any, limit int) ([]map[string]any, bool) {
	selected := map[string]map[string]bool{}
	out := []map[string]any{}
	for _, row := range rows {
		key, group := str(row["label"]), str(row["series"])
		series, found := selected[key]
		if !found {
			if len(selected) == limit {
				continue
			}
			series = map[string]bool{}
			selected[key] = series
		}
		if series[group] || len(series) >= 4 {
			continue
		}
		out, series[group] = append(out, row), true
	}
	return out, len(out) < len(rows)
}

type histogramRow struct {
	bound float64
	label string
	row   map[string]any
}

// Histogram cells retain cumulative bucket observations. A multi-object result needs
// an explicit query regrouping it by le before it can populate this fixed heatmap.
func histogramRows(data map[string]any) []histogramRow {
	var rows []histogramRow
	seen := map[float64]bool{}
	var group map[string]string
	for _, entry := range list(data["series"]) {
		row := record(entry)
		labels := labelsOf(row)
		label := labels["le"]
		bound, err := strconv.ParseFloat(label, 64)
		delete(labels, "le")
		if err != nil || math.IsNaN(bound) || seen[bound] || group != nil && !maps.Equal(group, labels) {
			return nil
		}
		seen[bound], group = true, labels
		rows = append(rows, histogramRow{bound, label, row})
	}
	slices.SortFunc(rows, func(a, b histogramRow) int { return cmp.Compare(a.bound, b.bound) })
	return rows
}

func histogramCells(data map[string]any) ([]map[string]any, bool) {
	rows := histogramRows(data)
	if len(rows) < 2 {
		return nil, false
	}
	var times []float64
	seen := map[float64]bool{}
	values := make([]map[float64]float64, len(rows))
	for i, row := range rows {
		values[i] = map[float64]float64{}
		for _, sample := range samplesOf(list(row.row["samples"])) {
			if sample.value == nil {
				continue
			}
			values[i][sample.at] = *sample.value
			if !seen[sample.at] {
				times = append(times, sample.at)
				seen[sample.at] = true
			}
		}
	}
	slices.Sort(times)
	xCount, yCount := min(12, len(times)), min(10, len(rows))
	var points []map[string]any
	for x := range xCount {
		at := times[x*(len(times)-1)/max(1, xCount-1)]
		for y := range yCount {
			i := y * (len(rows) - 1) / (yCount - 1)
			if value, ok := values[i][at]; ok {
				points = append(points, map[string]any{"x": at, "y": "≤ " + rows[i].label, "value": value})
			}
		}
	}
	return points, xCount < len(times) || yCount < len(rows) || count(data["omitted_series"]) > 0
}

func chartPoints(b Block, data map[string]any) ([]map[string]any, bool) {
	points := []map[string]any{}
	raw := list(data["points"])
	xKeys, yKeys := map[string]bool{}, map[string]bool{}
	cells := map[[2]string]bool{}
	groups := map[string]int{}
	for _, item := range raw {
		row := record(item)
		if itemID(row["x"]) == "" || itemID(row["y"]) == "" {
			continue
		}
		if b.Kind == "heatmap" {
			x, y := itemID(row["x"]), itemID(row["y"])
			key := [2]string{x, y}
			if _, ok := numberValue(row["value"]); !ok || cells[key] || (!xKeys[x] && len(xKeys) >= 24) || (!yKeys[y] && len(yKeys) >= 24) {
				continue
			}
			xKeys[x], yKeys[y], cells[key] = true, true, true
		} else {
			group := str(row["series"])
			total, exists := groups[group]
			if !exists && len(groups) >= 3 || total >= min(120, cmp.Or(b.Limit, 120)) {
				continue
			}
			if _, ok := numberValue(row["x"]); !ok {
				continue
			}
			if _, ok := numberValue(row["y"]); !ok {
				continue
			}
			groups[group] = total + 1
		}
		points = append(points, choose(row, "x", "y", "value", "series", "label"))
	}
	return points, len(points) < len(raw)
}

func chartLinks(b Block, data map[string]any) ([]map[string]any, []string, bool) {
	links, nodes := []map[string]any{}, []string{}
	raw := list(data["links"])
	has := map[string]bool{}
	adj := map[string][]string{}
	wouldCycle := func(from, to string) bool {
		stack, seen := []string{to}, map[string]bool{to: true}
		for i := 0; i < len(stack); i++ {
			if stack[i] == from {
				return true
			}
			for _, next := range adj[stack[i]] {
				if !seen[next] {
					stack = append(stack, next)
					seen[next] = true
				}
			}
		}
		return false
	}
	for _, item := range raw {
		if len(links) == min(40, cmp.Or(b.Limit, 40)) {
			break
		}
		row := record(item)
		from, to, value := str(row["from"]), str(row["to"]), count(row["value"])
		if from == "" || to == "" || value <= 0 || len(nodes)+boolInt(!has[from])+boolInt(!has[to]) > 20 || wouldCycle(from, to) {
			continue
		}
		for _, node := range []string{from, to} {
			if !has[node] {
				nodes, has[node] = append(nodes, node), true
			}
		}
		links = append(links, map[string]any{"from": from, "to": to, "value": value})
		adj[from] = append(adj[from], to)
	}
	return links, nodes, len(links) < len(raw)
}
