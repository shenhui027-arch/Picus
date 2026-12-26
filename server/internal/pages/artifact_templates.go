package pages

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/telemetry"
)

func artifactTemplates() []PageTemplate {
	series := []SlotSource{prom("series"), platform("series"), {"log_stats", "series"}}
	scalar := []SlotSource{prom("value"), prom("series.last"), platform("value")}
	metric := append(slices.Clone(scalar), SlotSource{"log_stats", "count"}, SlotSource{"get_restarts", "count"}, SlotSource{"get_trace", "duration_ms"})
	templates := []PageTemplate{
		{
			Key: GeneralAnalysisKey, Version: 1, Title: "通用分析", Entrypoints: []string{"assistant"}, Category: TemplateCategoryAnalysis,
			Sections: []TemplateSection{
				{Number: "1", TitleKey: "doc.sections.keyFindings", BlockKeys: []string{"conclusion", "metrics", "main", "evidence"}},
			},
			Purpose: "汇总已有观测", Notes: "按引用顺序取首组可绘时序。至少有两个可核验数值才显示指标卡，最多四项。依据表收录可用结果，无依据时直接用文字回答。",
			Slots: []TemplateSlot{optional("trend", "指标时序", series...), optional("metric1", "关键指标一", metric...), optional("metric2", "关键指标二", metric...),
				optional("metric3", "关键指标三", metric...), optional("metric4", "关键指标四", metric...), optional("evidence", "授权依据", SlotSource{"*", ""})},
			Blocks: []TemplateBlock{
				{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"evidence"}},
				{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", OptionalSlots: []string{"metric1", "metric2", "metric3", "metric4"}},
				{Key: "main", Type: "chart", Kind: "line", Palette: "trend", TitleKey: "pages.panels.metricTrend", Width: "full", Slots: []string{"trend"}},
				{Key: "evidence", Type: "evidence", TitleKey: "blocks.defaultTitle.evidence", Width: "full", Slots: []string{"evidence"}},
			}, Cover: []string{"main", "metrics", "conclusion"},
		},
		{
			Key: "trend-comparison", Version: 1, Title: "趋势对比", Entrypoints: []string{"assistant"}, Category: TemplateCategoryChart,
			Purpose: "对比同组时序", Notes: "取第一组时序，按来源标签绘制最多三条同单位序列。单序列仍可绘制，无时序时转通用分析。",
			Slots:  []TemplateSlot{optional("series", "同口径时序", series...)},
			Blocks: []TemplateBlock{{Key: "trend", Type: "chart", Kind: "line", TitleKey: "templates.titles.trend-comparison", Palette: "trend", Width: "full", Slots: []string{"series"}}},
			Cover:  []string{"trend"},
		},
		{
			Key: "error-latency-dual-axis", Version: 1, Title: "错误率与延迟", Entrypoints: []string{"assistant"}, Category: TemplateCategoryAnalysis,
			Sections: []TemplateSection{
				{Number: "1", TitleKey: "doc.sections.requestsErrorsLatency", BlockKeys: []string{"signals"}},
			},
			Purpose: "双轴观察错误率与延迟", Notes: "识别错误比例或百分比以及带时间单位的延迟时序。错误率在左、延迟在右，只有一路时使用单轴。",
			Slots:  []TemplateSlot{optional("error_rate", "错误率时序", prom("series"), platform("series")), optional("latency", "延迟时序", prom("series"), platform("series"))},
			Blocks: []TemplateBlock{{Key: "signals", Type: "chart", Kind: "line", TitleKey: "templates.titles.error-latency-dual-axis", Palette: "signals", Width: "full", OptionalSlots: []string{"error_rate", "latency"}}},
			Cover:  []string{"signals"},
		},
		{
			Key: "top-n-ranking", Version: 1, Title: "TopN 排行", Entrypoints: []string{"assistant"}, Category: TemplateCategoryChart,
			Purpose: "按数值降序排列分类", Notes: "取第一组有效分类或即时向量，按真实数值降序取前十项。分类数据缺失时转通用分析。",
			Slots:  []TemplateSlot{optional("items", "即时向量或分类", prom("vector.topk"), platform("categories"), SlotSource{"log_stats", "services"})},
			Blocks: []TemplateBlock{{Key: "ranking", Type: "chart", Kind: "bar", TitleKey: "templates.titles.top-n-ranking", Palette: "rank", Orientation: "horizontal", Width: "full", Slots: []string{"items"}}},
			Cover:  []string{"ranking"},
		},
		{
			Key: "distribution-heatmap", Version: 1, Title: "分布热力图", Entrypoints: []string{"assistant"}, Category: TemplateCategoryChart,
			Purpose: "展示真实分布或累计桶", Notes: "接受平台坐标点或一组按 le 分桶的 PromQL 时序。桶按上界排列，保留累计值和空洞。数据不足时转通用分析。",
			Slots:  []TemplateSlot{optional("buckets", "分布点或累计桶", prom("histogram"), platform("points"))},
			Blocks: []TemplateBlock{{Key: "heatmap", Type: "chart", Kind: "heatmap", TitleKey: "templates.titles.distribution-heatmap", Palette: "heat", Width: "full", Slots: []string{"buckets"}}},
			Cover:  []string{"heatmap"},
		},
		{
			Key: "capacity-waterline", Version: 1, Title: "容量与水位", Entrypoints: []string{"assistant"}, Category: TemplateCategoryPeriodic,
			Sections: []TemplateSection{
				{Number: "1", TitleKey: "doc.sections.resourceWaterline", BlockKeys: []string{"waterline", "trend"}},
			},
			Purpose: "查看当前水位和容量趋势", Notes: "仪表只接收可确认的比例或百分比。面积图取第一组时序并保留原单位，两块独立降级。",
			Slots: []TemplateSlot{optional("waterline", "比例或百分比", scalar...), optional("trend", "容量时序", series...)},
			Blocks: []TemplateBlock{
				{Key: "waterline", Type: "chart", Kind: "gauge", TitleKey: "pages.panels.waterline", Palette: "capacity", Width: "one-third", Slots: []string{"waterline"}},
				{Key: "trend", Type: "chart", Kind: "area", TitleKey: "pages.panels.capacityTrend", Palette: "capacity", Width: "two-thirds", Slots: []string{"trend"}},
			}, Cover: []string{"waterline", "trend"},
		},
		{
			Key: "before-after", Version: 1, Title: "变更前后对比", Entrypoints: []string{"assistant"}, Category: TemplateCategoryAnalysis,
			Sections: []TemplateSection{
				{Number: "1", TitleKey: "doc.sections.beforeAfter", BlockKeys: []string{"comparison", "evidence"}},
			},
			Purpose: "比较同一测量的前后变化", Notes: "按观测时间配对互不重叠的同对象、同指标、同单位结果。缺任一侧或口径不同时只保留可引用依据。",
			Slots: []TemplateSlot{optional("before", "变更前观测", scalar...), optional("after", "变更后观测", scalar...)},
			Blocks: []TemplateBlock{
				{Key: "comparison", Type: "comparison", TitleKey: "templates.titles.before-after", Width: "full", Slots: []string{"before", "after"}},
				{Key: "evidence", Type: "evidence", TitleKey: "pages.panels.comparisonEvidence", Width: "full", OptionalSlots: []string{"before", "after"}},
			}, Cover: []string{"comparison", "evidence"},
		},
	}
	for i := range templates {
		templates[i].ObservationLayout = true
		templates[i].AssistantEligible = true
	}
	return templates
}

func draftPick(t PageTemplate, slot TemplateSlot, s Source, r *resolver, explicit *string) (string, bool) {
	pick, ok := templatePick(slot, s, promMode(r, s, s.Ref), explicit)
	if !ok && explicit == nil && s.Kind == "log_stats" && IsCustomTemplate(t.Key) &&
		slices.Contains(slot.Sources, SlotSource{"log_stats", "services"}) &&
		slices.Contains(slot.Sources, SlotSource{"log_stats", "categories"}) {
		// Studio offers both service rankings and time buckets from the same query.
		// Prefer level buckets for stacks and service totals for the other charts.
		for _, tb := range t.Blocks {
			if tb.Type != "chart" || !oneOf(tb.Kind, "bar", "stacked_bar", "pie", "donut") || !slices.Contains(tb.Slots, slot.Key) {
				continue
			}
			first, second := "services", "categories"
			if tb.Kind == "stacked_bar" {
				first, second = second, first
			}
			data, _ := r.object(s)
			for _, candidate := range []string{first, second} {
				values, _, err := chartValues(Block{Type: tb.Type, Kind: tb.Kind, Pick: candidate}, s, data)
				if err == nil && len(values) > 0 {
					return candidate, true
				}
			}
			return first, true // a valid empty query yields a missing workflow panel
		}
	}
	if !ok {
		return pick, ok
	}
	switch {
	case oneOf(t.Key, "capacity-waterline", "capacity-forecast") && slot.Key == "waterline":
		return pick, artifactUnit(r, s, slot.Key, pick) != ""
	case pick == "histogram":
		data, _ := r.object(s)
		return pick, len(histogramRows(data)) >= 2
	default:
		return pick, true
	}
}

func artifactUsable(r *resolver, ref string) bool {
	s, err := r.source(ref)
	if err != nil || oneOf(s.State, "empty", "error") {
		return false
	}
	data, err := r.object(s)
	return err == nil && (len(data) > 0 || present(s.Summary))
}

func bindArtifactRefs(t PageTemplate, refs []string, bindings map[string]TemplateBinding, r *resolver) {
	if t.Key == "before-after" {
		bindComparison(t.Slots[0], refs, bindings, r)
		return
	}
	usedMetrics := map[string]bool{}
	for key, binding := range bindings {
		if strings.HasPrefix(key, "metric") {
			usedMetrics[binding.Ref] = true
		}
	}
	for _, slot := range t.Slots {
		if _, bound := bindings[slot.Key]; bound {
			continue
		}
		if t.Key == "service-health" && !oneOf(slot.Key, "error_rate", "latency") ||
			t.Key == "capacity-forecast" && !oneOf(slot.Key, "waterline", "trend") {
			continue
		}
		isMetric := strings.HasPrefix(slot.Key, "metric")
		chart := slices.IndexFunc(t.Blocks, func(b TemplateBlock) bool {
			return b.Type == "chart" && (slices.Contains(b.Slots, slot.Key) || slices.Contains(b.OptionalSlots, slot.Key))
		})
		for _, ref := range refs {
			if !artifactUsable(r, ref) || isMetric && usedMetrics[ref] {
				continue
			}
			s, _ := r.source(ref)
			pick, ok := draftPick(t, slot, s, r, nil)
			if !ok {
				continue
			}
			binding := TemplateBinding{Ref: ref, Pick: pick}
			if chart >= 0 {
				tb := t.Blocks[chart]
				b := Block{Type: tb.Type, Kind: tb.Kind, Palette: tb.Palette}
				if _, populated := artifactChart(b, tb, map[string]TemplateBinding{slot.Key: binding}, r); !populated {
					continue
				}
			}
			if isMetric {
				f, err := r.field("stats", Field{Ref: ref, Pick: pick})
				if _, ok := numberValue(f.Value); err != nil || !ok {
					continue
				}
				usedMetrics[ref] = true
			}
			bindings[slot.Key] = binding
			break
		}
	}
}

func workflowObservationDraft(t PageTemplate, resolved map[string]TemplateBinding, sources map[string]Source) Draft {
	d := Draft{Bindings: resolved}
	if IsCustomTemplate(t.Key) && len(t.Slots) == 0 && len(resolved) == 0 && len(sources) > 0 {
		d.Refs = slices.Sorted(maps.Keys(sources))
	}
	return d
}

func artifactBlocks(t PageTemplate, d Draft, bindings map[string]TemplateBinding, r *resolver, header *Header) ([]Block, []string) {
	var blocks []Block
	dropped := []string{}
	var evidence []EvidenceRow
	isBlankCustom := IsCustomTemplate(t.Key) && len(t.Slots) == 0
	if (t.Key == GeneralAnalysisKey || isBlankCustom) && slices.ContainsFunc(draftRefs(d), func(ref string) bool { return artifactUsable(r, ref) }) {
		for _, ref := range draftRefs(d) {
			if len(evidence) == 20 {
				break
			}
			if !slices.ContainsFunc(evidence, func(row EvidenceRow) bool { return row.Ref == ref }) {
				evidence = append(evidence, EvidenceRow{Ref: ref})
			}
		}
	}
	for _, tb := range t.Blocks {
		b := tb.baseBlock()
		b.Cover = slices.Contains(t.Cover, tb.Key)
		var populated bool
		switch b.Type {
		case "callout":
			if header.Summary == "" {
				continue
			}
			if len(evidence) > 0 {
				b.Refs = draftRefs(d)
			}
			b.Points, b.Tone = []string{header.Summary}, header.Tone
			populated = len(b.Refs) > 0
		case "text":
			if isBlankCustom && len(evidence) > 0 {
				var body string
				var refs []string
				if present(header.Summary) && !IsProtocolText(header.Summary) {
					body, refs = header.Summary, draftRefs(d)
				} else {
					for _, row := range evidence {
						if s, err := r.source(row.Ref); err == nil && present(s.Summary) && !IsProtocolText(s.Summary) {
							body, refs = s.Summary, []string{row.Ref}
							break
						}
					}
				}
				if body != "" {
					literal := strings.NewReplacer("{{", "｛｛", "}}", "｝｝")
					b.Refs = refs
					b.Body = SafeText(truncate(strings.TrimSpace(literal.Replace(body)), 200))
					populated = present(b.Body)
				}
			}
		case "evidence":
			b.EvidenceRows = evidence
			if t.Key == "before-after" {
				b.EvidenceRows = comparisonEvidence(t, t.Slots[0], draftRefs(d), r)
			}
			populated = len(b.EvidenceRows) > 0
		case "stats":
			for _, key := range tb.OptionalSlots {
				binding := bindings[key]
				if binding.Ref == "" {
					continue
				}
				field, err := r.field("stats", Field{Ref: binding.Ref, Pick: binding.Pick})
				if _, ok := numberValue(field.Value); err == nil && ok {
					s, _ := r.source(binding.Ref)
					item := Item{Label: truncate(cmp.Or(field.Labels["__name__"], s.Metric), 32), Ref: binding.Ref, Pick: binding.Pick}
					if item.Label == "" || s.Kind == "query_promql" {
						item.Label = ""
						item.LabelKey = "pages.metrics.observed"
						switch s.Kind {
						case "log_stats":
							item.LabelKey = "pages.metrics.logVolume"
						case "get_restarts":
							item.LabelKey = "pages.metrics.restarts"
						case "get_trace":
							item.LabelKey = "pages.metrics.duration"
						}
					}
					b.Items = append(b.Items, item)
				}
			}
			populated = len(b.Items) >= 2
		case "comparison":
			before, after := bindings["before"], bindings["after"]
			if field, ok := comparableFields(r, before, after); ok {
				b.Items = []Item{{LabelKey: "pages.metrics.observed", BeforeRef: before.Ref, AfterRef: after.Ref, Pick: before.Pick, Unit: field.OriginalUnit, Direction: "neutral"}}
				populated = true
			}
		case "chart":
			b, populated = artifactChart(b, tb, bindings, r)
		}
		if populated {
			blocks = append(blocks, b)
		} else {
			dropped = append(dropped, tb.Key)
		}
	}
	if !oneOf(t.Key, GeneralAnalysisKey, "before-after") {
		blocks = appendChartEvidence(blocks, "evidence")
	}
	if isBlankCustom && len(blocks) == 0 && len(evidence) > 0 {
		blocks = append(blocks, Block{Key: "evidence", Type: "evidence", TitleKey: "blocks.defaultTitle.evidence", Width: "full", EvidenceRows: evidence})
	}
	if t.Key == "capacity-waterline" && len(blocks) == 2 {
		blocks[0].Width = "full"
	}
	if header.Title != "" || header.Summary != "" || len(header.Points) > 0 {
		header.Refs = draftRefs(d)
	}
	return blocks, dropped
}

func comparisonEvidence(t PageTemplate, slot TemplateSlot, refs []string, r *resolver) []EvidenceRow {
	var rows []EvidenceRow
	for _, ref := range refs {
		if s, err := r.source(ref); err == nil && artifactUsable(r, ref) {
			if _, ok := draftPick(t, slot, s, r, nil); ok {
				rows = append(rows, EvidenceRow{Ref: ref})
			}
		}
		if len(rows) == 20 {
			break
		}
	}
	return rows
}

func artifactChart(b Block, tb TemplateBlock, bindings map[string]TemplateBinding, r *resolver) (Block, bool) {
	b.ChartStats = true
	if len(tb.Slots) > 0 {
		binding := bindings[tb.Slots[0]]
		b.Ref, b.Pick = binding.Ref, binding.Pick
		if tb.Key == "waterline" {
			s, _ := r.source(b.Ref)
			b.Unit = artifactUnit(r, s, "waterline", b.Pick)
			if b.Unit == "" {
				return b, false
			}
		}
		if tb.Key == "ranking" {
			b.Limit = 10
		}
		if !artifactUsable(r, b.Ref) {
			return b, false
		}
		_, _, state, err := r.fetch(b, nil)
		return b, err == nil && state == "ok"
	}
	// The dual-axis layout accepts either signal as a stand-alone chart.
	for _, key := range tb.OptionalSlots {
		binding := bindings[key]
		if !artifactUsable(r, binding.Ref) {
			continue
		}
		s, _ := r.source(binding.Ref)
		unit := artifactUnit(r, s, key, binding.Pick)
		single := b
		single.Ref, single.Pick, single.Unit = binding.Ref, binding.Pick, unit
		_, _, state, err := r.fetch(single, nil)
		if unit == "" || err != nil || state != "ok" {
			continue
		}
		if b.Ref == "" {
			b = single
		} else if b.Ref != binding.Ref {
			b.SecondaryRef = &Field{Ref: binding.Ref, Pick: binding.Pick, Unit: unit}
		}
	}
	return b, b.Ref != ""
}

func artifactUnit(r *resolver, s Source, signal, pick string) string {
	if s.Ref == "" {
		return ""
	}
	data, _ := r.object(s)
	unit := cmp.Or(s.Unit, str(data["unit"]))
	name := cmp.Or(s.Metric, str(data["metric"]))
	if name == "" {
		if series := list(data["series"]); len(series) > 0 {
			name = labelsOf(record(series[0]))["__name__"]
		}
	}
	query := str(data["query"])
	if names := metricName.FindStringSubmatch(query); len(names) > 1 {
		name = cmp.Or(name, names[1])
	}
	if unit == "" {
		switch {
		case strings.HasSuffix(name, "_ratio"):
			unit = "ratio"
		case strings.HasSuffix(name, "_percent") || strings.HasSuffix(name, "_pct"):
			unit = "%"
		default:
			unit = unitOf(s, name, pick)
		}
	}
	switch signal {
	case "waterline":
		f, err := r.field("stats", Field{Ref: s.Ref, Pick: pick})
		value, ok := numberValue(f.Value)
		pct, comparable := convertUnit(value, unit, "%")
		if err == nil && ok && comparable && pct >= 0 && pct <= 100 {
			return unit
		}
	case "error_rate":
		if oneOf(unit, "%", "ratio") && errorRateMetric(name) {
			return unit
		}
		identity := promChartIdentity(cmp.Or(query, name))
		if identity.labelKey == "errorRate" {
			return cmp.Or(unit, identity.unit)
		}
	case "latency":
		if unitScales[unit].dimension == "time" && (strings.Contains(name, "latency") || strings.Contains(name, "duration")) {
			return unit
		}
		if identity := promChartIdentity(query); oneOf(identity.labelKey, "latency", "quantileLatency") {
			return identity.unit
		}
	}
	return ""
}

// An error ratio must divide the failing subset by the same population, with identical
// aggregation, windows and other filters.
func errorRatioUnit(expr parser.Expr) string {
	expr = unwrapPromQL(expr)
	unit := "ratio"
	if binary, ok := expr.(*parser.BinaryExpr); ok && binary.Op == parser.MUL {
		if n, ok := unwrapPromQL(binary.LHS).(*parser.NumberLiteral); ok && n.Val == 100 {
			expr, unit = binary.RHS, "%"
		} else if n, ok := unwrapPromQL(binary.RHS).(*parser.NumberLiteral); ok && n.Val == 100 {
			expr, unit = binary.LHS, "%"
		}
	}
	var traffic *parser.BinaryExpr
	if gate, ok := unwrapPromQL(expr).(*parser.BinaryExpr); ok && gate.Op == parser.LAND && defaultVectorMatch(gate) {
		traffic, _ = unwrapPromQL(gate.RHS).(*parser.BinaryExpr)
		if traffic == nil || traffic.Op != parser.GTR || traffic.ReturnBool || !promNumber(traffic.RHS, 0) {
			return ""
		}
		expr = gate.LHS
	}
	div, ok := unwrapPromQL(expr).(*parser.BinaryExpr)
	if !ok || div.Op != parser.DIV || !defaultVectorMatch(div) ||
		traffic != nil && !samePromExpression(traffic.LHS, div.RHS) {
		return ""
	}
	numerator := unwrapPromQL(div.LHS)
	if fallback, ok := numerator.(*parser.BinaryExpr); ok && fallback.Op == parser.LOR && defaultVectorMatch(fallback) {
		zero, _ := unwrapPromQL(fallback.RHS).(*parser.BinaryExpr)
		if zero == nil || zero.Op != parser.MUL ||
			!(promNumber(zero.LHS, 0) && samePromExpression(zero.RHS, div.RHS) ||
				promNumber(zero.RHS, 0) && samePromExpression(zero.LHS, div.RHS)) {
			return ""
		}
		numerator = unwrapPromQL(fallback.LHS)
	}
	left, right := rateSelector(numerator), rateSelector(div.RHS)
	if left == nil || right == nil || left.Name == "" || left.Name != right.Name {
		return ""
	}
	for i, matcher := range left.LabelMatchers {
		if !failureMatcher(left.Name, matcher) || slices.ContainsFunc(right.LabelMatchers, func(m *labels.Matcher) bool { return m.Name == matcher.Name }) {
			continue
		}
		original := left.LabelMatchers
		left.LabelMatchers = slices.Delete(slices.Clone(original), i, i+1)
		same := samePromExpression(numerator, div.RHS)
		left.LabelMatchers = original
		if same {
			return unit
		}
	}
	return ""
}

func defaultVectorMatch(expr *parser.BinaryExpr) bool {
	m := expr.VectorMatching
	return m != nil && !m.On && len(m.MatchingLabels) == 0 && len(m.Include) == 0
}

func samePromExpression(a, b parser.Expr) bool {
	return unwrapPromQL(a).String() == unwrapPromQL(b).String()
}

func promNumber(expr parser.Expr, value float64) bool {
	n, ok := unwrapPromQL(expr).(*parser.NumberLiteral)
	return ok && n.Val == value
}

func failureMatcher(metric string, m *labels.Matcher) bool {
	if (m.Type == labels.MatchEqual || m.Type == labels.MatchRegexp) &&
		telemetry.APMErrorMatcher(metric, m.Name, m.Value, m.Type == labels.MatchRegexp) {
		return true
	}
	if !httpStatusLabel(m.Name) || !requestCountMetric(metric) {
		return false
	}
	switch m.Type {
	case labels.MatchEqual:
		return len(m.Value) == 3 && m.Value[0] == '5' && m.Value[1] >= '0' && m.Value[1] <= '9' && m.Value[2] >= '0' && m.Value[2] <= '9'
	case labels.MatchRegexp:
		return oneOf(m.Value, "5..", "5[0-9]{2}", "5[0-9][0-9]", `5\d\d`, `5\d{2}`)
	}
	return false
}

func httpStatusLabel(name string) bool {
	return oneOf(name, "status", "status_code", "code", "http_status", "http_status_code", "http_response_status_code", "response_code")
}

func requestCountMetric(metric string) bool {
	return telemetry.APMMetricRole(metric) == "requests" ||
		(strings.Contains(metric, "request") || strings.Contains(metric, "response")) &&
			(strings.HasSuffix(metric, "_total") || strings.HasSuffix(metric, "_count"))
}

func unwrapPromQL(expr parser.Expr) parser.Expr {
	for {
		paren, ok := expr.(*parser.ParenExpr)
		if !ok {
			return expr
		}
		expr = paren.Expr
	}
}

func rateSelector(expr parser.Expr) *parser.VectorSelector {
	expr = unwrapPromQL(expr)
	if aggregate, ok := expr.(*parser.AggregateExpr); ok && aggregate.Op == parser.SUM {
		expr = unwrapPromQL(aggregate.Expr)
	}
	if call, ok := expr.(*parser.Call); ok && oneOf(call.Func.Name, "rate", "irate", "increase") {
		if window, ok := unwrapPromQL(call.Args[0]).(*parser.MatrixSelector); ok {
			selector, _ := window.VectorSelector.(*parser.VectorSelector)
			return selector
		}
	}
	return nil
}

func bindComparison(slot TemplateSlot, refs []string, bindings map[string]TemplateBinding, r *resolver) {
	before, after := bindings["before"], bindings["after"]
	candidates := make([]TemplateBinding, 0, len(refs))
	for _, ref := range refs {
		s, err := r.source(ref)
		if err == nil && artifactUsable(r, ref) {
			if pick, ok := templatePick(slot, s, promMode(r, s, ref), nil); ok {
				candidates = append(candidates, TemplateBinding{Ref: ref, Pick: pick})
			}
		}
	}
	left, right := candidates, candidates
	if before.Ref != "" {
		left = []TemplateBinding{before}
	}
	if after.Ref != "" {
		right = []TemplateBinding{after}
	}
	for _, a := range left {
		for _, b := range right {
			if _, ok := comparableFields(r, a, b); ok {
				bindings["before"], bindings["after"] = a, b
				return
			}
		}
	}
}

func comparableFields(r *resolver, before, after TemplateBinding) (ResolvedField, bool) {
	if before.Ref == "" || after.Ref == "" || before.Ref == after.Ref || before.Pick != after.Pick {
		return ResolvedField{}, false
	}
	a, _ := r.source(before.Ref)
	b, _ := r.source(after.Ref)
	left, right := observedWindow(r, a), observedWindow(r, b)
	if a.Kind != b.Kind || left[0] == 0 || right[0] == 0 || left[1] >= right[0] {
		return ResolvedField{}, false
	}
	f, e1 := r.field("comparison", Field{Ref: before.Ref, Pick: before.Pick})
	g, e2 := r.field("comparison", Field{Ref: after.Ref, Pick: after.Pick})
	_, numericF := numberValue(f.Value)
	_, numericG := numberValue(g.Value)
	return f, e1 == nil && e2 == nil && numericF && numericG && f.object != "" && f.metric != "" && f.OriginalUnit != "" &&
		f.object == g.object && f.metric == g.metric && f.OriginalUnit == g.OriginalUnit &&
		maps.Equal(f.Labels, g.Labels)
}

func observedWindow(r *resolver, s Source) [2]float64 {
	data, _ := r.object(s)
	if at, ok := timestamp(data["at"]); ok {
		return [2]float64{at, at}
	}
	return rangeWindow(data)
}

func rangeWindow(data map[string]any) [2]float64 {
	w := record(data["window"])
	start, startOK := timestamp(w["start"])
	end, endOK := timestamp(w["end"])
	if startOK && endOK && start <= end {
		return [2]float64{start, end}
	}
	return [2]float64{}
}
