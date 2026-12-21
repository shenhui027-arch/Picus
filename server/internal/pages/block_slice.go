package pages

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
	for _, k := range []string{"columns", "kind", "unit", "axis_units", "time_x"} {
		if v, ok := d[k]; ok {
			out[k] = v
		}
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
			for _, column := range list(d["columns"]) {
				k := str(record(column)["key"])
				if v, ok := record(rows[i])[k]; k != "" && ok {
					visible[k] = v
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
