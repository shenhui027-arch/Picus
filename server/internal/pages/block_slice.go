package pages

import "time"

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
	var columns []any
	if key == "rows" {
		for _, column := range list(d["columns"]) {
			c := record(column)
			if name := str(c["key"]); keyPattern.MatchString(name) {
				columns = append(columns, map[string]any{"key": name, "label": str(c["label"])})
			}
		}
		out["columns"] = columns
	}
	selected := make([]any, 0, len(s.Rows))
	seen := map[int]bool{}
	samples := 0
	for _, i := range s.Rows {
		if i < 0 || i >= len(rows) || seen[i] {
			return nil, false
		}
		seen[i] = true
		if key == "rows" {
			// A stored row can contain auxiliary fields without a visible column.
			visible := map[string]any{}
			for _, column := range columns {
				k := str(record(column)["key"])
				if v, ok := record(rows[i])[k]; ok {
					switch v.(type) {
					case string, float64, int, bool, nil:
						visible[k] = v
					}
				}
			}
			if len(visible) == 0 {
				return nil, false
			}
			selected = append(selected, visible)
			continue
		}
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
				samples++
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
		selected = append(selected, series)
	}
	if key == "series" && samples == 0 {
		return nil, false
	}
	out[key] = selected
	return out, true
}
