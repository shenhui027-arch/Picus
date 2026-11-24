package pages

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

type chartMetricGroup struct {
	name  string
	items []ResolvedField
}

func chartEvidence(blocks []Block) []EvidenceRow {
	var rows []EvidenceRow
	for _, b := range blocks {
		if !b.ChartStats {
			continue
		}
		for _, ref := range blockRefs(b) {
			if !slices.ContainsFunc(rows, func(row EvidenceRow) bool { return row.Ref == ref }) {
				rows = append(rows, EvidenceRow{Ref: ref})
			}
		}
	}
	return rows
}

func chartMetricBlocks(chart ResolvedBlock, groups []chartMetricGroup) []ResolvedBlock {
	width := chart.Width
	switch len(groups) {
	case 3:
		width = "one-third"
	default:
		if len(groups) > 1 {
			width = "half"
		}
	}
	blocks := make([]ResolvedBlock, 0, len(groups))
	for i, group := range groups {
		blocks = append(blocks, ResolvedBlock{Key: fmt.Sprintf("%s-metrics-%d", chart.Key, i+1), Type: "stats",
			Title: cmp.Or(group.name, chart.Title, "关键指标"), Width: width, State: "ok", Cover: chart.Cover && i == 0,
			Refs: []string{group.items[0].Ref}, Data: map[string]any{"items": group.items}})
	}
	return blocks
}

type chartRollup struct {
	n                       int
	first, last, peak, mean float64
	magnitude               float64
}

func (r *chartRollup) add(value float64) {
	if r.n == 0 {
		r.first, r.peak = value, value
	}
	r.n++
	r.last, r.peak = value, max(r.peak, value)
	r.magnitude = max(r.magnitude, math.Abs(value))
	r.mean = r.mean*(float64(r.n-1)/float64(r.n)) + value/float64(r.n)
}

func seriesRollup(kind string, row map[string]any, points []sample) chartRollup {
	var r chartRollup
	for _, p := range points {
		if p.value != nil {
			r.add(*p.value)
		}
	}
	if kind != "query_promql" {
		return r
	}
	// The range tool computes these fields before sampling the stored result.
	if n := int(count(row["points"]) - count(row["null_points"])); n > r.n && r.n > 0 {
		r.n = n
		r.peak, r.mean = math.NaN(), math.NaN()
	}
	for key, target := range map[string]*float64{"first": &r.first, "last": &r.last, "max": &r.peak, "avg": &r.mean} {
		if value, ok := numberValue(row[key]); ok {
			*target = value
			r.magnitude = max(r.magnitude, math.Abs(value))
		}
	}
	if value, ok := numberValue(row["min"]); ok {
		r.magnitude = max(r.magnitude, math.Abs(value))
	}
	return r
}

type chartLine struct {
	view   map[string]any
	rollup chartRollup
}

func reportUnit(unit string, magnitude float64) string {
	if unit == "ratio" {
		if _, ok := convertUnit(magnitude, unit, "%"); ok {
			return "%"
		}
	}
	if oneOf(unit, "s", "ms") {
		seconds, _ := convertUnit(magnitude, unit, "s")
		if seconds > 0 && seconds < 1 {
			if _, ok := convertUnit(magnitude, unit, "ms"); ok {
				return "ms"
			}
		}
		if seconds >= 1 {
			return "s"
		}
	}
	return unit
}

func reportLineGroup(lines []chartLine, ref, unit string, metrics *[]chartMetricGroup) string {
	if len(lines) == 0 {
		return unit
	}
	unit = cmp.Or(unit, str(lines[0].view["unit"]))
	var magnitude float64
	for _, line := range lines {
		if peak, ok := convertUnit(line.rollup.magnitude, str(line.view["original_unit"]), unit); ok {
			magnitude = max(magnitude, peak)
		}
	}
	axisUnit := reportUnit(unit, magnitude)
	for _, line := range lines {
		view := line.view
		from := str(view["unit"])
		if _, ok := convertUnit(line.rollup.magnitude, str(view["original_unit"]), axisUnit); ok && from != axisUnit {
			points, _ := view["points"].([][2]any)
			if view["original_points"] == nil {
				view["original_points"] = slices.Clone(points)
			}
			for i, p := range points {
				if value, ok := numberValue(p[1]); ok {
					points[i][1], _ = convertUnit(value, from, axisUnit)
				}
			}
			view["unit"] = axisUnit
		}
		if metrics == nil {
			continue
		}
		r := line.rollup
		original := str(view["original_unit"])
		display := str(view["unit"])
		if original == "" {
			original = display
		}
		group := chartMetricGroup{name: str(view["label"])}
		group.add(ref, "最新值", "series.last", r.last, original, display)
		if r.n > 1 {
			group.add(ref, "峰值", "series.max", r.peak, original, display)
			group.add(ref, "平均值", "series.avg", r.mean, original, display)
			before := len(group.items)
			group.add(ref, "较首点变化", "series.delta", r.last-r.first, original, display)
			if display == "%" && len(group.items) > before {
				group.items[before].Unit = "pp"
			}
		}
		if len(group.items) > 0 {
			*metrics = append(*metrics, group)
		}
	}
	return axisUnit
}

func (g *chartMetricGroup) add(ref, label, pick string, value float64, unit, display string) {
	if _, valid := numberValue(value); !valid {
		return
	}
	if converted, ok := convertUnit(value, unit, display); ok {
		g.items = append(g.items, ResolvedField{Label: label, Ref: ref, Pick: pick, Value: converted,
			Unit: display, OriginalValue: value, OriginalUnit: unit, State: "ok"})
	}
}

func chartValueMetrics(ref, pick, name string, rows []map[string]any) chartMetricGroup {
	group := chartMetricGroup{name: name}
	if len(rows) == 0 {
		return group
	}
	label := "显示项数"
	if pick == "histogram" {
		label = "显示单元数"
	} else if pick == "points" {
		label = "显示点数"
	}
	group.add(ref, label, pick, float64(len(rows)), "count", "count")
	unit := str(rows[0]["unit"])
	var rollup chartRollup
	for _, row := range rows {
		value, ok := numberValue(row["value"])
		if !ok || str(row["unit"]) != unit {
			return group
		}
		rollup.add(value)
	}
	display := reportUnit(unit, rollup.magnitude)
	group.add(ref, "最大值", pick, rollup.peak, unit, display)
	if rollup.n > 1 && pick != "histogram" {
		group.add(ref, "平均值", pick, rollup.mean, unit, display)
	}
	return group
}

func reportValueUnits(rows []map[string]any, unit string) string {
	if len(rows) == 0 {
		return unit
	}
	base := cmp.Or(unit, str(rows[0]["unit"]))
	var magnitude float64
	for _, row := range rows {
		from := cmp.Or(str(row["unit"]), base)
		value, ok := convertUnit(count(row["value"]), from, base)
		if !ok {
			return unit
		}
		magnitude = max(magnitude, math.Abs(value))
	}
	display := reportUnit(base, magnitude)
	for _, row := range rows {
		from := cmp.Or(str(row["unit"]), base)
		if value, ok := numberValue(row["value"]); ok {
			if from != display {
				if row["original_value"] == nil {
					row["original_value"], row["original_unit"] = value, from
				}
				row["value"], _ = convertUnit(value, from, display)
			}
			if display != "" {
				row["unit"] = display
			}
		}
	}
	return display
}

type chartIdentity struct {
	name  string
	unit  string
	scope map[string]string
}

func promChartIdentity(query string) chartIdentity {
	var out chartIdentity
	expr, err := parser.ParseExpr(query)
	if err != nil {
		return out
	}
	out.scope = map[string]string{}
	names := map[string]bool{}
	selectorCount := 0
	matchCount := map[string]int{}
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		if selector, ok := node.(*parser.VectorSelector); ok {
			selectorCount++
			if selector.Name != "" {
				names[selector.Name] = true
			}
			for _, m := range selector.LabelMatchers {
				if m.Type == labels.MatchEqual && m.Value != "" && oneOf(m.Name, "service_name", "service", "pod", "instance", "host") {
					matchCount[m.Name]++
					if prev, found := out.scope[m.Name]; !found || prev == m.Value {
						out.scope[m.Name] = m.Value
					} else {
						out.scope[m.Name] = ""
					}
				}
			}
		}
		return nil
	})
	for key := range out.scope {
		if matchCount[key] != selectorCount {
			delete(out.scope, key)
		}
	}
	if len(names) == 1 {
		for name := range names {
			out.name = name
			out.unit = unitOf(Source{}, strings.TrimSuffix(name, "_bucket"), "series")
		}
	}
	if unit := errorRatioUnit(query); unit != "" {
		out.name, out.unit = "错误率", unit
	} else if call, ok := expr.(*parser.Call); ok && call.Func.Name == "histogram_quantile" {
		if rateMetric(call.Args[1]) == "traces_spanmetrics_latency_bucket" || unitScales[out.unit].dimension == "time" {
			out.name, out.unit = "延迟", cmp.Or(out.unit, "s")
			if q, ok := call.Args[0].(*parser.NumberLiteral); ok {
				out.name = "P" + strconv.FormatFloat(q.Val*100, 'f', -1, 64) + " 延迟"
			}
		}
	}
	return out
}

func chartSeriesName(identity chartIdentity, s Source, data, row map[string]any, labels map[string]string, by string) string {
	parts := []string{}
	for _, part := range []string{
		labels[by],
		cmp.Or(labels["service_name"], labels["service"], identity.scope["service_name"], identity.scope["service"], s.Object, str(data["object"])),
		cmp.Or(labels["pod"], labels["instance"], labels["host"], identity.scope["pod"], identity.scope["instance"], identity.scope["host"]),
		cmp.Or(str(row["label"]), strings.ReplaceAll(cmp.Or(labels["__name__"], s.Metric, str(data["metric"]), identity.name), "_", " ")),
	} {
		if IsProtocolText(part) {
			continue
		}
		if part = strings.TrimSpace(SafeText(part)); part != "" && !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		if label := labelName(labels); !IsProtocolText(label) {
			return cmp.Or(truncate(SafeText(label), 80), "序列")
		}
		return "序列"
	}
	return truncate(strings.Join(parts, " · "), 80)
}

func distinguishReportLines(lines []chartLine) {
	counts := map[string]int{}
	for _, line := range lines {
		counts[str(line.view["label"])]++
	}
	used := map[string]bool{}
	for i, line := range lines {
		name := str(line.view["label"])
		if counts[name] < 2 {
			continue
		}
		labels, _ := line.view["labels"].(map[string]string)
		var details []string
		for key, value := range labels {
			if value != "" && !strings.Contains(name, value) && !IsProtocolText(value) && oneOf(key, "namespace", "job", "container", "method", "status", "status_code", "le") {
				details = append(details, key+"="+SafeText(value))
			}
		}
		slices.Sort(details)
		label := name
		if len(details) > 0 {
			label += " · " + truncate(strings.Join(details, ", "), 48)
		}
		if label == name || used[label] {
			label = fmt.Sprintf("%s #%d", label, i+1)
		}
		used[label] = true
		line.view["label"] = label
	}
}
