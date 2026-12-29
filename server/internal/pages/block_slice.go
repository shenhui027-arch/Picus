package pages

import (
	"math"
	"time"
)

// A display number is meaningful only inside the authorized frozen source.
// Never infer a tool or time window from a caption or a client selection.
func (p *pageDetail) sliceBinding(b ResolvedBlock, raw map[string]any) map[string]any {
	ref, tool := str(raw["ref"]), str(raw["tool"])
	if len(b.Refs) != 1 || b.Refs[0] != "display:"+b.Key || len(ref) > 100 || !exportEvidenceID.MatchString(ref) || !keyPattern.MatchString(tool) {
		return nil
	}
	for _, src := range p.Snapshot.Sources {
		if src.Ref != b.Refs[0] || src.Kind != "show_ui" || src.Meta == nil || src.Meta.Datasource != tool {
			continue
		}
		out := map[string]any{"ref": ref, "tool": tool}
		for key, value := range map[string]string{"window_start": src.Meta.WindowStart, "window_end": src.Meta.WindowEnd, "captured_at": src.Meta.CapturedAt} {
			if _, err := time.Parse(time.RFC3339Nano, value); err == nil {
				out[key] = value
			}
		}
		if metric := str(raw["metric"]); keyPattern.MatchString(metric) {
			out["metric"] = metric
		}
		unit := str(raw["unit"])
		if _, known := unitScales[unit]; known || unit == "requests" {
			out["unit"] = unit
		}
		if origin := str(raw["origin"]); oneOf(origin, "source", "derived") {
			out["origin"] = origin
		}
		if aggregate := str(raw["aggregate"]); oneOf(aggregate, "sum", "avg", "min", "max", "count", "share") {
			out["aggregate"] = aggregate
			if n, ok := numberValue(raw["denominator"]); ok && n > 0 {
				out["denominator"] = n
			}
		}
		if raw["filtered"] == true {
			out["filtered"] = true
		}
		return out
	}
	return nil
}

// A chart names indices in its canonical source arrays. Never accept a JSON
// path or browser-supplied measurements. Build a fresh projection per selection.
func (s BlockSlice) project(b ResolvedBlock) (map[string]any, bool) {
	d := record(b.Data)
	key := ""
	switch {
	case s.Field == "rows" && b.Type == "table":
		key = "rows"
	case s.Field == "series" && b.Type == "chart" && s.From != nil && s.To != nil && oneOf(str(d["kind"]), "line", "area", ""):
		key = "series"
	case s.Field == "marks" && b.Type == "chart":
		switch str(d["kind"]) {
		case "bar", "stacked_bar":
			key = "categories"
		case "pie", "donut":
			key = "slices"
		case "scatter", "heatmap":
			key = "points"
		case "sankey":
			key = "links"
		}
	}
	if key == "" || len(s.Rows) == 0 || (key == "series" && d["time_x"] == false) {
		return nil, false
	}
	rows := list(d[key])
	out := map[string]any{}
	for _, k := range []string{"kind", "unit", "axis_units", "time_x"} {
		if v, ok := d[k]; ok {
			out[k] = v
		}
	}
	if key == "rows" {
		// Match detail and diff, including verification of packed figure details.
		view := visibleTableData(d)
		rows = list(view["rows"])
		out = map[string]any{"columns": view["columns"]}
	}
	selected := make([]any, 0, len(s.Rows))
	seen := map[int]bool{}
	var start, end, observed bool
	for _, i := range s.Rows {
		if i < 0 || i >= len(rows) || seen[i] {
			return nil, false
		}
		seen[i] = true
		if key != "series" {
			selected = append(selected, rows[i])
			continue
		}
		line := record(rows[i])
		values := make([]any, 0)
		for _, raw := range list(line["points"]) {
			point := list(raw)
			if len(point) != 2 {
				return nil, false
			}
			x, ok := point[0].(float64)
			if !ok {
				return nil, false
			}
			if x >= float64(*s.From) && x <= float64(*s.To) {
				values = append(values, point)
				start = start || x == float64(*s.From)
				end = end || x == float64(*s.To)
				observed = observed || point[1] != nil
			}
		}
		series := map[string]any{"points": values}
		for _, k := range []string{"label", "labels", "label_key", "unit", "axis"} {
			if k == "labels" && record(line[k])["picus_identity"] != nil {
				continue // Local chart linking has no meaning in a follow-up prompt.
			}
			if v, ok := line[k]; ok {
				series[k] = v
			}
		}
		if line["sampling"] == "irregular" {
			series["sampling"] = "irregular"
		} else if step := count(line["step_ms"]); step > 0 {
			series["step_ms"] = step
			if coverage := windowSeriesCoverage(line, values, *s.From, *s.To); coverage != nil {
				series["coverage"] = coverage
			}
		}
		selected = append(selected, series)
	}
	if key == "series" && (!start || !end || !observed) {
		return nil, false
	}
	out[key] = selected
	return out, true
}

// A frozen line may have been sampled for display. Clip the original gaps to
// the selected evaluations instead of treating removed points as missing data.
func windowSeriesCoverage(line map[string]any, points []any, from, to int64) map[string]any {
	step, _ := editNumber(line["step_ms"])
	source := list(record(line["coverage"])["gaps"])
	if step <= 0 || source == nil {
		return nil
	}
	first, last := math.Inf(1), math.Inf(-1)
	for _, raw := range points {
		p := list(raw)
		if len(p) == 2 && p[1] != nil {
			at, _ := editNumber(p[0])
			first, last = min(first, at), max(last, at)
		}
	}
	if first > last {
		return nil
	}
	gaps := make([]any, 0, len(source))
	for _, raw := range source {
		pair := list(raw)
		if len(pair) != 2 {
			return nil
		}
		start, okStart := editNumber(pair[0])
		end, okEnd := editNumber(pair[1])
		if !okStart || !okEnd || end < start {
			return nil
		}
		start += max(0, math.Ceil((float64(from)-start)/step)) * step
		end -= max(0, math.Ceil((end-float64(to))/step)) * step
		if start <= end {
			gaps = append(gaps, []any{start, end})
		}
	}
	return map[string]any{"queried": []any{float64(from), float64(to)}, "observed": []any{first, last},
		"gaps": gaps, "partial": len(gaps) > 0}
}
