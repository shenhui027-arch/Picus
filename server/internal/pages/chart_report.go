package pages

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"net"
	"picus/internal/telemetry"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

type chartMetricGroup struct {
	label observationLabel
	items []ResolvedField
}

type observationLabel struct {
	text   string
	key    string
	params map[string]string
}

func appendChartEvidence(blocks []Block, key string) []Block {
	if len(blocks) >= pageBlockLimit {
		return blocks
	}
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
	if len(rows) == 0 {
		return blocks
	}
	key = UniqueBlockKey(blocks, key)
	return append(blocks, Block{Key: key, Type: "evidence", TitleKey: "blocks.defaultTitle.evidence", Width: "full", EvidenceRows: rows})
}

// UniqueBlockKey keeps automatically added blocks distinct from template panels.
func UniqueBlockKey(blocks []Block, base string) string {
	key := base
	for n := 2; slices.ContainsFunc(blocks, func(b Block) bool { return b.Key == key }); n++ {
		key = fmt.Sprintf("%s-%d", base, n)
	}
	return key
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
		refs := []string{group.items[0].Ref}
		for _, item := range group.items {
			if item.Compare != nil {
				refs = appendRef(refs, item.Compare.Ref)
			}
		}
		blocks = append(blocks, ResolvedBlock{Key: fmt.Sprintf("%s-metrics-%d", chart.Key, i+1), Type: "stats",
			Title: group.label.text, TitleKey: group.label.key, TitleParams: group.label.params,
			Width: width, State: "ok", Cover: chart.Cover && i == 0,
			Refs: refs, Data: map[string]any{"items": group.items}})
	}
	return blocks
}

type chartRollup struct {
	n                int
	last, peak, mean float64
	magnitude        float64
}

func (r *chartRollup) add(value float64) {
	if r.n == 0 {
		r.peak = value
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
	for key, target := range map[string]*float64{"last": &r.last, "max": &r.peak, "avg": &r.mean} {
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

type chartCoverageSummary struct {
	Observed [2]float64 `json:"observed"`
	Total    int        `json:"total"`
	Partial  int        `json:"partial"`
}

func (s *chartCoverageSummary) add(observed [2]float64, partial bool) {
	if s.Total == 0 {
		s.Observed = observed
	} else {
		s.Observed = [2]float64{min(s.Observed[0], observed[0]), max(s.Observed[1], observed[1])}
	}
	s.Total++
	if partial {
		s.Partial++
	}
}

// points still contains every available observation, before report sampling.
// The PromQL tool may itself have sampled its result. In that case use its
// explicit gaps and original count, never the spacing of the retained points.
func seriesCoverage(window [2]float64, step float64, row map[string]any, points []sample, rawCount int) telemetry.SeriesCoverage {
	if saved := record(row["coverage"]); saved != nil {
		var c telemetry.SeriesCoverage
		if exportDecode(saved, &c) && c.Gaps != nil && c.Queried == window {
			return c
		}
	}
	observed := make([]float64, 0, len(points))
	for _, p := range points {
		if p.value != nil {
			observed = append(observed, p.at)
		}
	}
	first, last := observed[0], observed[len(observed)-1]
	if window == [2]float64{} {
		// Without an evaluation grid anchored to the query, only the
		// interval between actual observations can establish missing steps.
		window = [2]float64{first, last}
	}
	c := telemetry.SeriesCoverage{Queried: window, Observed: [2]float64{first, last}}
	total, nulls := count(row["points"]), count(row["null_points"])
	if step > 0 && (total <= float64(rawCount) || total-nulls <= float64(len(observed))) {
		return *telemetry.MeasureSeriesCoverage(window, step, observed)
	}
	lastExpected := window[1]
	if step > 0 {
		steps := math.Floor((window[1] - window[0]) / step)
		lastExpected = window[0] + steps*step
		c.Partial = total < steps+1
	}
	c.Partial = c.Partial || nulls > 0 || count(row["omitted_data_gaps"]) > 0 || len(points) != len(observed) || first > window[0] || last < lastExpected
	for _, raw := range list(row["data_gaps"]) {
		gap := record(raw)
		start, ok := timestamp(gap["start"])
		if !ok {
			continue
		}
		end, ok := timestamp(gap["end"])
		if !ok {
			end = start
		}
		c.Gaps = append(c.Gaps, [2]float64{start, end})
		c.Partial = true
	}
	if !c.Partial && step > 0 {
		c.Gaps = [][2]float64{}
	}
	return c
}

func reportText(language, simplified, traditional, english string) string {
	switch language {
	case "en":
		return english
	case "zh-TW":
		return traditional
	default:
		return simplified
	}
}

func reportChartMetadata(block Block, resolved *ResolvedBlock, language string) {
	if resolved.State != "ok" || !oneOf(block.Type, "chart", "sparkline") {
		return
	}
	data := record(resolved.Data)
	series, _ := data["series"].([]map[string]any)
	var summary chartCoverageSummary
	for _, line := range series {
		if coverage, ok := line["coverage"].(telemetry.SeriesCoverage); ok {
			summary.add(coverage.Observed, coverage.Partial)
		}
	}
	// show_ui charts are already materialized and decoded from frozen JSON.
	for _, raw := range list(data["series"]) {
		coverage := record(record(raw)["coverage"])
		if observed := list(coverage["observed"]); len(observed) == 2 {
			summary.add([2]float64{count(observed[0]), count(observed[1])}, trueValue(coverage["partial"]))
		}
	}
	if summary.Total > 0 {
		data["coverage"] = summary
	}
	if block.Ref == "prom:"+AlertChartRef {
		// Drawn from the alert rule, not from anything the investigation queried.
		addChartNotice(data, reportText(language, "告警指标，仅作背景，不是调查证据",
			"告警指標，僅作背景，不是調查證據", "Alert metric for context, not investigation evidence"))
	}
	if block.TitleKey != "templates.titles.error-latency-dual-axis" || block.SecondaryRef != nil {
		return
	}
	if str(data["unit"]) == "%" {
		resolved.Title = reportText(language, "错误率", "錯誤率", "Error rate")
	} else {
		resolved.Title = reportText(language, "延迟", "延遲", "Latency")
	}
	resolved.TitleKey = ""
	addChartNotice(data, missingChartSignal(str(data["unit"]), language))
}

// addChartNotice puts a notice at the start of the chart caption.
func addChartNotice(data map[string]any, notice string) {
	highlight := record(data["highlight"])
	if highlight == nil {
		highlight = map[string]any{}
		data["highlight"] = highlight
	}
	highlight["text"] = strings.Join(appendRef([]string{notice}, str(highlight["text"])), " · ")
}

func missingChartSignal(unit, language string) string {
	if unit == "%" {
		return reportText(language, "延迟无可绘数据", "延遲缺少可繪資料", "Latency unavailable")
	}
	return reportText(language, "错误率无可绘数据", "錯誤率缺少可繪資料", "Error rate unavailable")
}

// rc.5 stored the same generated notice in the header and at the start of the chart caption.
// Project the new layout onto the authorized response without changing the frozen version.
func projectLegacyChartCoverage(snapshot *Snapshot, points []string, language string) {
	removed := map[int]bool{}
	for i := range snapshot.Blocks {
		block := &snapshot.Blocks[i]
		data := record(block.Data)
		if !oneOf(block.Type, "chart", "sparkline") || data["coverage"] != nil {
			continue
		}
		highlight := record(data["highlight"])
		caption := str(highlight["text"])
		if caption == "" {
			continue
		}
		index := -1
		for at, point := range slices.Backward(points) {
			if (strings.HasPrefix(point, "实际样本时段 ") || strings.HasPrefix(point, "實際樣本時段 ") || strings.HasPrefix(point, "Observed window ")) &&
				(caption == point || strings.HasPrefix(caption, point+" · ")) {
				index = at
				break
			}
		}
		if index < 0 {
			continue
		}
		var summary chartCoverageSummary
		for _, line := range list(data["series"]) {
			coverage := record(record(line)["coverage"])
			observed := list(coverage["observed"])
			if len(observed) == 2 {
				summary.add([2]float64{count(observed[0]), count(observed[1])}, trueValue(coverage["partial"]))
			}
		}
		if summary.Total == 0 {
			continue
		}
		point := points[index]
		removed[index] = true
		text := strings.TrimPrefix(strings.TrimPrefix(caption, point), " · ")
		if notice := missingChartSignal(str(data["unit"]), language); strings.HasSuffix(point, " · "+notice) {
			text = strings.Join(appendRef([]string{notice}, text), " · ")
		}
		data, highlight = maps.Clone(data), maps.Clone(highlight)
		highlight["text"] = text
		data["highlight"], data["coverage"] = highlight, summary
		block.Data = data
	}
	if len(removed) > 0 && len(snapshot.Header.Points) > 0 {
		kept := make([]string, 0, len(snapshot.Header.Points)-len(removed))
		for i, point := range snapshot.Header.Points {
			if !removed[i] {
				kept = append(kept, point)
			}
		}
		snapshot.Header.Points = kept
	}
}

func (l chartLine) label() observationLabel {
	params, _ := l.view["label_params"].(map[string]string)
	return observationLabel{str(l.view["label"]), str(l.view["label_key"]), params}
}

func (r *resolver) evidenceObservation(s Source, entry map[string]any) {
	data, err := r.object(s)
	if err != nil {
		return
	}
	counts := map[string]float64{}
	putCount := func(key string, raw any) {
		if value, ok := numberValue(raw); ok {
			counts[key] = value
		}
	}
	switch s.Kind {
	case "query_promql":
		identity := promChartIdentity(str(data["query"]))
		pick := "value"
		raw := list(data["items"])
		total := data["total"]
		if str(data["mode"]) == "range" {
			pick, raw, total = "series.last", list(data["series"]), data["series_total"]
		}
		if _, ok := numberValue(total); !ok && raw != nil {
			total = float64(len(raw)) + count(data["omitted_series"])
		}
		if len(raw) == 1 && count(total) == 1 {
			row := record(raw[0])
			labels := labelsOf(row)
			value, ok := numberValue(row[strings.TrimPrefix(pick, "series.")])
			if !ok && pick == "series.last" {
				rollup := seriesRollup(s.Kind, row, samplesOf(list(row["samples"])))
				value, ok = rollup.last, rollup.n > 0
			}
			if ok {
				label := chartSeriesName(identity, s, data, row, labels, "")
				unit := cmp.Or(str(row["unit"]), str(data["unit"]), unitOf(s, metricOf(s, data, labels, pick), pick), identity.unit)
				display := reportUnit(unit, math.Abs(value))
				value, _ = convertUnit(value, unit, display)
				entry["observation"] = ResolvedField{Label: label.text, LabelKey: label.key, LabelParams: label.params,
					Ref: s.Ref, Pick: pick, Value: value, Unit: display, State: "ok"}
				return
			}
		}
		putCount("series", total)
	case "log_stats":
		putCount("logLines", data["total"])
		for _, raw := range list(data["levels"]) {
			if row := record(raw); str(row["level"]) == "error" {
				putCount("errorLines", row["count"])
			}
		}
	case "query_logql", "log_samples":
		putCount("logLines", data["returned"])
	case "query_traces":
		putCount("traces", data["returned"])
		putCount("errorTraces", data["traces_with_error"])
	case "get_trace":
		if value, ok := numberValue(data["duration_ms"]); ok {
			entry["observation"] = ResolvedField{LabelKey: "pages.metrics.duration", Ref: s.Ref, Pick: "duration_ms",
				Value: value, Unit: "ms", State: "ok"}
		}
	case "get_restarts":
		putCount("restarts", data["total"])
	}
	if len(counts) > 0 {
		entry["observed_counts"] = counts
	}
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

func reportLineGroup(lines []chartLine, ref, unit string, threshold ResolvedField, metrics *[]chartMetricGroup) string {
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
		original := str(view["original_unit"])
		if _, ok := convertUnit(line.rollup.magnitude, original, axisUnit); ok && str(view["unit"]) != axisUnit {
			points, _ := view["points"].([][2]any)
			// The block may already have requested a different display unit.
			// Convert from the same frozen samples used by the metric rollup.
			raw, _ := view["original_points"].([][2]any)
			if raw == nil {
				raw = slices.Clone(points)
				view["original_points"] = raw
			}
			for i, p := range raw {
				if value, ok := numberValue(p[1]); ok {
					points[i][1], _ = convertUnit(value, original, axisUnit)
				}
			}
			view["unit"] = axisUnit
		}
		if metrics == nil || str(view["role"]) != SeriesActual {
			continue
		}
		r := line.rollup
		display := str(view["unit"])
		if original == "" {
			original = display
		}
		group := chartMetricGroup{label: line.label()}
		polarity := str(view["polarity"])
		group.add(ref, "latest", "series.last", r.last, original, display, polarity)
		if r.n > 1 {
			group.add(ref, "peak", "series.max", r.peak, original, display, polarity)
			group.add(ref, "average", "series.avg", r.mean, original, display, polarity)
		}
		matching := map[string]chartLine{}
		ambiguous := map[string]bool{}
		labels, _ := view["labels"].(map[string]string)
		for _, other := range lines {
			role := str(other.view["role"])
			otherLabels, _ := other.view["labels"].(map[string]string)
			if oneOf(role, SeriesBaseline, SeriesPrevious) && maps.Equal(labels, otherLabels) {
				_, exists := matching[role]
				ambiguous[role] = exists
				matching[role] = other
			}
		}
		for i := range group.items {
			item := &group.items[i]
			candidates := map[string]ResolvedField{"threshold": threshold}
			for role, other := range matching {
				if ambiguous[role] {
					continue
				}
				values := map[string]float64{"series.last": other.rollup.last, "series.max": other.rollup.peak, "series.avg": other.rollup.mean}
				candidates[role] = ResolvedField{Ref: ref, State: "ok", Value: values[item.Pick],
					Unit: cmp.Or(str(other.view["original_unit"]), str(other.view["unit"]))}
			}
			item.setCompare(candidates)
		}
		if len(group.items) > 0 {
			*metrics = append(*metrics, group)
		}
	}
	return axisUnit
}

func (g *chartMetricGroup) add(ref, labelKey, pick string, value float64, unit, display, polarity string) {
	if _, valid := numberValue(value); !valid {
		return
	}
	if converted, ok := convertUnit(value, unit, display); ok {
		g.items = append(g.items, ResolvedField{LabelKey: "pages.metrics." + labelKey, Ref: ref, Pick: pick, Value: converted,
			Unit: display, OriginalValue: value, OriginalUnit: unit, Polarity: polarity, State: "ok"})
	}
}

func chartValueMetrics(ref, pick string, rows []map[string]any, polarity string) chartMetricGroup {
	group := chartMetricGroup{label: observationLabel{key: "blocks.defaultTitle.stats"}}
	if len(rows) == 0 {
		return group
	}
	label := "shownItems"
	if pick == "histogram" {
		label = "shownCells"
	} else if pick == "points" {
		label = "shownPoints"
	}
	group.add(ref, label, pick, float64(len(rows)), "count", "count", "neutral")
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
	group.add(ref, "maximum", pick, rollup.peak, unit, display, polarity)
	if rollup.n > 1 && pick != "histogram" {
		group.add(ref, "average", pick, rollup.mean, unit, display, polarity)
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
	name       string
	metric     string
	labelKey   string
	quantile   string
	unit       string
	scope      map[string]string
	metrics    []*labels.Matcher
	byEndpoint bool
}

var chartObjectLabels = []string{"service_name", "service", "component", "hostname", "host", "pod", "job"}

func chartObject(labels map[string]string, fallback string) string {
	for _, key := range chartObjectLabels {
		if name := strings.TrimSpace(labels[key]); name != "" && !IsProtocolText(name) {
			return chartObjectName(name)
		}
	}
	return chartObjectName(cmp.Or(fallback, labels["instance"]))
}

func chartObjectName(name string) string {
	name = strings.TrimSpace(name)
	if host, port, err := net.SplitHostPort(name); err == nil {
		if _, err := strconv.ParseUint(port, 10, 16); err == nil {
			return host
		}
	}
	return name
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
				if m.Name == labels.MetricName {
					out.metrics = append(out.metrics, m)
				}
				if m.Type == labels.MatchEqual && m.Value != "" && (slices.Contains(chartObjectLabels, m.Name) || m.Name == "instance") {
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
			out.name, out.metric = name, name
			out.unit = unitOf(Source{}, strings.TrimSuffix(name, "_bucket"), "series")
		}
	}
	root := unwrapPromQL(expr)
	if agg, ok := root.(*parser.AggregateExpr); ok && (agg.Op == parser.TOPK || agg.Op == parser.BOTTOMK) {
		root = unwrapPromQL(agg.Expr)
	}
	if unit := errorRatioUnit(root); unit != "" {
		out.name, out.labelKey, out.unit = "Error rate", "errorRate", unit
	} else if call, ok := root.(*parser.Call); ok && call.Func.Name == "histogram_quantile" {
		if latencyMetric(out.metric, out.unit) {
			out.name, out.labelKey, out.unit = "Latency", "latency", cmp.Or(out.unit, "s")
			parser.Inspect(call.Args[1], func(node parser.Node, _ []parser.Node) error {
				if agg, ok := node.(*parser.AggregateExpr); ok && !agg.Without {
					out.byEndpoint = out.byEndpoint || slices.ContainsFunc(agg.Grouping, func(key string) bool {
						return oneOf(key, "span_name", "http_route", "route", "http_target", "operation")
					})
				}
				return nil
			})
			if q, ok := unwrapPromQL(call.Args[0]).(*parser.NumberLiteral); ok && q.Val >= 0 && q.Val <= 1 {
				out.quantile = "P" + strconv.FormatFloat(q.Val*100, 'f', -1, 64)
				out.name, out.labelKey = out.quantile+" Latency", "quantileLatency"
			}
		}
	} else {
		for agg, ok := root.(*parser.AggregateExpr); ok && (agg.Op == parser.AVG || agg.Op == parser.MIN || agg.Op == parser.MAX); agg, ok = root.(*parser.AggregateExpr) {
			root = unwrapPromQL(agg.Expr)
		}
		if _, ok := root.(*parser.VectorSelector); ok {
			switch {
			case oneOf(out.unit, "ratio", "%") && errorRateMetric(out.metric):
				out.name, out.labelKey = "Error rate", "errorRate"
			case !strings.HasSuffix(out.metric, "_bucket") && latencyMetric(out.metric, out.unit):
				out.name, out.labelKey = "Latency", "latency"
			}
		}
	}
	return out
}

func latencyMetric(metric, unit string) bool {
	return telemetry.IsAPMLatencyMetric(metric) || unitScales[unit].dimension == "time" &&
		(strings.Contains(metric, "latency") || strings.Contains(metric, "duration") || strings.Contains(metric, "request_time") || strings.Contains(metric, "response_time"))
}

func errorRateMetric(metric string) bool {
	metric = "_" + strings.ToLower(metric) + "_"
	return strings.Contains(metric, "_error_rate_") || strings.Contains(metric, "_error_ratio_") ||
		strings.Contains(metric, "_errors_ratio_") || strings.Contains(metric, "_error_percent_") ||
		strings.Contains(metric, "_error_pct_") || strings.Contains(metric, "_5xx_")
}

func metricPolarity(metric, signal string) string {
	if oneOf(signal, "error", "warn", "errorRate", "latency", "quantileLatency") {
		return "lower_better"
	}
	metric = "_" + strings.ToLower(metric) + "_"
	switch {
	case strings.Contains(metric, "_error_budget_"), strings.Contains(metric, "_availability_"), strings.Contains(metric, "_success_rate_"), strings.Contains(metric, "_success_ratio_"):
		return "higher_better"
	case errorRateMetric(strings.Trim(metric, "_")),
		strings.Contains(metric, "_restarts_"), strings.Contains(metric, "_latency_"),
		strings.Contains(metric, "_error_spans_"):
		return "lower_better"
	}
	return "neutral"
}

func logSemantic(level string) string {
	switch strings.ToLower(level) {
	case "error", "fatal", "critical", "panic":
		return "error"
	case "warn", "warning":
		return "warn"
	case "info", "informational":
		return "info"
	}
	return ""
}

func chartSeriesName(identity chartIdentity, s Source, data, row map[string]any, labels map[string]string, by string) observationLabel {
	parts := []string{}
	name := str(row["label"])
	if identity.labelKey == "" {
		name = cmp.Or(name, strings.ReplaceAll(cmp.Or(labels["__name__"], s.Metric, str(data["metric"])), "_", " "))
	}
	for _, part := range []string{
		labels[by],
		cmp.Or(labels["service_name"], labels["service"], identity.scope["service_name"], identity.scope["service"], s.Object, str(data["object"])),
		cmp.Or(labels["pod"], labels["instance"], labels["host"], identity.scope["pod"], identity.scope["instance"], identity.scope["host"]),
		name,
	} {
		if IsProtocolText(part) {
			continue
		}
		if part = strings.TrimSpace(SafeText(part)); part != "" && !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	}
	if name == "" && identity.labelKey != "" {
		prefix := strings.Join(parts, " · ")
		if prefix != "" {
			prefix = truncate(prefix, 56) + " · "
		}
		return observationLabel{prefix + identity.name, "pages.signals." + identity.labelKey,
			map[string]string{"prefix": prefix, "quantile": identity.quantile, "suffix": ""}}
	}
	if name == "" && identity.name != "" {
		parts = append(parts, strings.ReplaceAll(identity.name, "_", " "))
	}
	if len(parts) == 0 {
		if label := labelName(labels); label != "" && !IsProtocolText(label) {
			return observationLabel{text: truncate(SafeText(label), 80)}
		}
		return observationLabel{text: "Series", key: "pages.signals.series", params: map[string]string{"suffix": ""}}
	}
	return observationLabel{text: truncate(strings.Join(parts, " · "), 80)}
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
		if params, ok := line.view["label_params"].(map[string]string); ok {
			params["suffix"] = strings.TrimPrefix(label, name)
		}
	}
}
