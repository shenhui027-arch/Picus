package pages

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

func chartSeries(b Block, s Source, data map[string]any, visible map[string]bool) ([]chartLine, bool, error) {
	series := []chartLine{}
	raw := list(data["series"])
	window := rangeWindow(data)
	var identity chartIdentity
	frozenProm := reportPromSource(s)
	prom := s.Kind == "query_promql" || frozenProm
	if prom {
		identity = promChartIdentity(str(data["query"]))
	}
	sourceStep := cmp.Or(count(data["step_seconds"]), count(record(data["timeline"])["step_seconds"]))
	if s.Meta != nil {
		sourceStep = cmp.Or(sourceStep, float64(s.Meta.StepSeconds))
		if window == [2]float64{} {
			q := s.Meta.ReportChartQuery()
			if !q.Start.IsZero() && q.Start.Before(q.End) {
				window = [2]float64{float64(q.Start.UnixMilli()), float64(q.End.UnixMilli())}
			}
		}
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
		step := cmp.Or(count(row["step_ms"]), sourceStep*1000)
		irregular := row["sampling"] == "irregular" || data["sampling"] == "irregular"
		if irregular {
			step = 0
		}
		rawCount := len(points)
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
		if !prom || window == [2]float64{} {
			clipped = clipped || len(sampled) < len(points) || count(row["points"]) > float64(len(points))
		} else if frozenProm {
			clipped = clipped || len(sampled) < len(points)
		}
		if !slices.ContainsFunc(sampled, func(p sample) bool { return p.value != nil }) {
			continue
		}
		metric := cmp.Or(str(data["metric"]), metricOf(s, data, labels, "series"))
		// A custom series may declare its only unit on the block. Its samples
		// and rollup are in that unit before report axes are scaled.
		unit := cmp.Or(str(row["unit"]), str(data["unit"]), unitOf(s, metric, "series"), identity.unit, b.Unit)
		display := cmp.Or(b.Unit, unit)
		pointValues := make([][2]any, 0, len(sampled))
		var originals [][2]any
		for _, p := range sampled {
			var raw, value any
			if p.value != nil {
				v := *p.value
				raw = v
				if display != unit {
					converted, ok := convertUnit(v, unit, display)
					if !ok {
						return nil, false, Issue{Code: "pick_incompatible", Hint: "series units are not compatible"}
					}
					v = converted
				}
				value = v
			}
			pointValues = append(pointValues, [2]any{p.at, value})
			if display != unit {
				originals = append(originals, [2]any{p.at, raw})
			}
		}
		resolved := map[string]any{"label": label.text, "labels": labels, "original_unit": unit, "unit": display}
		role := str(row["role"])
		if !oneOf(role, SeriesActual, SeriesPrevious, SeriesBaseline, SeriesForecast) {
			role = SeriesActual
		}
		resolved["role"] = role
		if irregular {
			resolved["sampling"] = "irregular"
		} else if step > 0 {
			resolved["step_ms"] = int64(step)
		}
		if !irregular && window != [2]float64{} && (prom || step > 0 && s.Kind == "platform") {
			coverage := seriesCoverage(window, step, row, points, rawCount)
			resolved["coverage"] = coverage
			if prom && coverage.Partial && coverage.Observed[0] < coverage.Observed[1] {
				// Use null endpoints for the query domain, leaving unobserved time blank.
				pointValues = extendSeriesDomain(pointValues, window)
				originals = extendSeriesDomain(originals, window)
			}
		} else if step > 0 && len(sampled) < rawCount {
			// Log buckets may align to either edge of the query. Check the
			// original, internal intervals before displaying a thinned series.
			coverage := seriesCoverage([2]float64{}, step, row, points, rawCount)
			if window != [2]float64{} {
				coverage.Queried = window
			}
			resolved["coverage"] = coverage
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
