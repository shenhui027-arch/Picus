package pages

import (
	"cmp"
	"math"
	"slices"
)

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
