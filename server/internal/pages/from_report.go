package pages

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/config"
	"picus/internal/redact"
	"picus/internal/textutil"
)

// ReportPage supplies saved report fields and the references that were available at publication.
// It is assembled by the investigation service, with no model-authored page structure.
type ReportPage struct {
	Title, Headline, Conclusion, Status, LegacyRefutation              string
	Object, AlertName                                                  string
	ReportRef, IncidentRef, CandidatesRef, TopologyRef, TopologyCenter string
	Refs                                                               []string
	TimelineRefs                                                       []string
	TopologyHighlight                                                  []string
	HasObject                                                          bool
	HasAgreement                                                       bool
	Verdicts                                                           []Verdict
	Checks                                                             []Item
	Evidence                                                           []EvidenceRow
	Gaps                                                               []Item
	// Incident framing (报告体系重设计 §8.2): the page title is Headline, the KPIs are the incident's.
	Impact          string
	Actions         []Recommendation // the report's proposed actions, as the actions block and header recommendations
	DurationSeconds *int64
	Peak            *IncidentPeak
	Threshold       *IncidentThreshold
	AffectedCount   *int
	GrafanaURL      string
	GrafanaSource   *config.ExploreRef
	Period          *Period
	ConfirmedBy     string
	ConfirmedAt     string
	Process         *ProcessFacts // evidence, gaps, checks and run time: moved out of the KPIs into the process block
}

// InvestigationVerdict classifies saved conclusions independently of their wording or review state.
func InvestigationVerdict(status string, rootCause, noFault bool) string {
	switch {
	case status == "inconclusive":
		return "inconclusive"
	case rootCause:
		return "root_cause"
	case noFault:
		return "no_fault"
	default:
		return "inconclusive"
	}
}

func highlightIDs(ids []string) json.RawMessage {
	if len(ids) == 0 {
		return nil
	}
	raw, _ := json.Marshal(ids)
	return raw
}

func literalReportTitle(title string) string {
	return strings.NewReplacer("{{", "｛｛", "}}", "｝｝").Replace(title)
}

// ReportChartLimit is how many metric charts a report shows: enough for the signal that fired and
// the one or two that explain it, few enough to stay on the first screen.
const ReportChartLimit = 3

func reportPromSource(s Source) bool {
	return s.Kind == "platform" && strings.HasPrefix(s.Ref, "prom:")
}

func reportPromRange(s Source) map[string]any {
	if s.Kind != "query_promql" || s.State == "error" || s.Truncated || s.Forbidden || s.Expired {
		return nil
	}
	var data map[string]any
	if json.Unmarshal(s.Result, &data) != nil || data["mode"] != "range" || str(data["query"]) == "" {
		return nil
	}
	return data
}

// ReportSeriesPeak uses the saved maximum of the first cited, unambiguous range series.
// The tool may downsample its points, so only use the samples alone when they are complete.
func ReportSeriesPeak(evidence []EvidenceRow, sources map[string]Source) *IncidentPeak {
	for _, row := range evidence {
		s := sources[row.Ref]
		data := reportPromRange(s)
		series := list(data["series"])
		if len(series) != 1 || count(data["omitted_series"]) > 0 || count(data["series_total"]) > 1 || len(list(data["warnings"])) > 0 {
			continue
		}
		line := record(series[0])
		identity := promChartIdentity(str(data["query"]))
		metric := cmp.Or(identity.name, labelsOf(line)["__name__"])
		if metric == "" {
			continue
		}
		value, ok := numberValue(line["max"])
		if !ok {
			points := samplesOf(list(line["samples"]))
			if total, known := numberValue(line["points"]); !known || total != float64(len(points)) {
				continue
			}
			for _, point := range points {
				if point.value != nil && (!ok || *point.value > value) {
					value, ok = *point.value, true
				}
			}
		}
		if ok {
			unit := cmp.Or(str(line["unit"]), str(data["unit"]), identity.unit, unitOf(s, identity.metric, "series"))
			if !short(unit, 24) {
				unit = ""
			}
			return &IncidentPeak{Metric: metric, Value: value, Unit: unit, SeriesRef: row.Ref}
		}
	}
	return nil
}

func grafanaExploreURL(base string, source *config.ExploreRef, query string, window [2]float64) string {
	if source == nil || source.UID == "" || source.Type == "" || source.OrgID <= 0 || window[0] >= window[1] || query == "" {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return ""
	}
	panes, _ := json.Marshal(map[string]any{"picus": map[string]any{
		"datasource": source.UID,
		"queries": []map[string]any{{
			"refId": "A", "datasource": map[string]string{"uid": source.UID, "type": source.Type},
			"expr": query, "queryType": "range", "range": true,
		}},
		"range": map[string]string{"from": strconv.FormatInt(int64(window[0]), 10), "to": strconv.FormatInt(int64(window[1]), 10)},
	}})
	u = u.JoinPath("explore")
	u.RawQuery = url.Values{"schemaVersion": {"1"}, "orgId": {strconv.FormatInt(source.OrgID, 10)}, "panes": {string(panes)}}.Encode()
	u.Fragment = ""
	return u.String()
}

// reportMetricCharts turns the range queries the report cites into time-series charts, in the
// order the report cites them. Each chart reads the publication-time samples, marks the incident
// period, and draws the alert threshold when the query matches the alerting signal. A query whose
// result cannot be plotted (instant, truncated, fewer than two samples) stays evidence only.
func reportMetricCharts(r ReportPage, sources map[string]Source, lang string) []Block {
	var highlight json.RawMessage
	if r.Period != nil {
		start, startOK := timestamp(r.Period.Start)
		end, endOK := timestamp(r.Period.End)
		if startOK && endOK && start <= end {
			highlight, _ = json.Marshal(map[string]string{"start": r.Period.Start, "end": r.Period.End})
		}
	}
	var charts []Block
	seen := map[string]bool{}
	for _, row := range r.Evidence {
		source := sources[row.Ref]
		data := reportPromRange(source)
		query := str(data["query"])
		ref := "prom:" + row.Ref
		frozen := sources[ref]
		if data == nil || seen[query] || frozen.Kind != "platform" {
			continue
		}
		var fetched map[string]any
		if json.Unmarshal(frozen.Result, &fetched) != nil || len(list(fetched["series"])) == 0 {
			continue
		}
		seen[query] = true
		chart := Block{
			Type: "chart", Kind: "line", Key: fmt.Sprintf("metric-%d", len(charts)+1),
			Ref: ref, Pick: "series", Highlight: highlight,
		}
		if masked, _ := redact.String(query); masked == query && !strings.Contains(query, redact.Placeholder) {
			window := rangeWindow(data)
			if window == [2]float64{} && source.Meta != nil {
				from, fromOK := timestamp(source.Meta.WindowStart)
				to, toOK := timestamp(source.Meta.WindowEnd)
				if fromOK && toOK {
					window = [2]float64{from, to}
				}
			}
			chart.exploreURL = grafanaExploreURL(r.GrafanaURL, r.GrafanaSource, query, window)
		}
		identity := promChartIdentity(query)
		chart.Title = reportChartTitle(identity, lang)
		if chart.Title == "" {
			chart.TitleKey = "pages.panels.metricTrend"
		}
		if t := r.Threshold; t != nil && t.matchesChart(query, identity.metric, list(fetched["series"])) {
			chart.ThresholdRef = &Field{Ref: r.ReportRef, Pick: "metric_threshold", Unit: t.Unit}
		}
		charts = append(charts, chart)
		if len(charts) == ReportChartLimit {
			break
		}
	}
	width := [...]string{"full", "full", "half", "one-third"}[len(charts)]
	for i := range charts {
		charts[i].Width = width
	}
	if len(charts) > 0 {
		// The first chart is the report's face in the gallery.
		charts[0].Cover = true
	}
	return charts
}

func (t IncidentThreshold) matchesChart(query, metric string, series []any) bool {
	if t.RuleExpr == "" || len(t.Scope) == 0 || t.Metric != "" && t.Metric != metric {
		return false
	}
	rule, err := parser.ParseExpr(t.RuleExpr)
	if err != nil {
		return false
	}
	comparison, ok := unwrapPromQL(rule).(*parser.BinaryExpr)
	if !ok || !comparison.Op.IsComparisonOperator() || comparison.ReturnBool {
		return false
	}
	// A filtering comparison against a number preserves the original vector's values.
	signal := comparison.LHS
	if promNumber(comparison.LHS, t.Value) {
		signal = comparison.RHS
	} else if !promNumber(comparison.RHS, t.Value) {
		return false
	}
	if signal.Type() != parser.ValueTypeVector {
		return false
	}
	chart, err := parser.ParseExpr(query)
	if err != nil {
		return false
	}
	for _, line := range series {
		actual := labelsOf(record(line))
		for key, value := range t.Scope {
			if got, exists := actual[key]; exists && got != value {
				return false
			}
		}
	}
	// Compare the full parsed expression, or its measured vector with the final alert
	// comparison removed. The chart must pin the alert's labels in either case.
	if !scopeReportSignal(chart, t.Scope, false) || !scopeReportSignal(signal, t.Scope, true) {
		return false
	}
	return samePromExpression(chart, signal) || samePromExpression(chart, rule)
}

// scopeReportSignal checks the chart's exact selectors or specializes the rule to the alert's
// group. Adding a selector is safe only through operators that evaluate that group independently.
func scopeReportSignal(expr parser.Expr, scope map[string]string, specialize bool) bool {
	valid, found := true, false
	parser.Inspect(expr, func(node parser.Node, path []parser.Node) error {
		switch n := node.(type) {
		case *parser.AggregateExpr:
			slices.Sort(n.Grouping)
		case *parser.VectorSelector:
			found = true
			for key, value := range scope {
				pinned := false
				for _, matcher := range n.LabelMatchers {
					if matcher.Name != key {
						continue
					}
					if !matcher.Matches(value) {
						valid = false
						return nil
					}
					pinned = pinned || matcher.Type == labels.MatchEqual
				}
				if !pinned && (!specialize || !preservesAlertGroup(path, key)) {
					valid = false
					return nil
				}
				// Once the label is pinned, compatible matchers on it are redundant.
				n.LabelMatchers = slices.DeleteFunc(n.LabelMatchers, func(m *labels.Matcher) bool { return m.Name == key })
				n.LabelMatchers = append(n.LabelMatchers, &labels.Matcher{Type: labels.MatchEqual, Name: key, Value: value})
			}
		}
		return nil
	})
	return valid && found
}

func preservesAlertGroup(path []parser.Node, key string) bool {
	for _, node := range path {
		switch n := node.(type) {
		case *parser.AggregateExpr:
			if n.Op == parser.COUNT_VALUES || slices.Contains(n.Grouping, key) == n.Without {
				return false
			}
		case *parser.BinaryExpr:
			if n.LHS.Type() == parser.ValueTypeVector && n.RHS.Type() == parser.ValueTypeVector {
				m := n.VectorMatching
				if m == nil || slices.Contains(m.MatchingLabels, key) != m.On {
					return false
				}
			}
		case *parser.Call:
			switch n.Func.Name {
			case "rate", "irate", "increase":
			case "histogram_quantile":
				if key == "le" {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// reportChartTitle names a chart by what the query measures and for whom: "frontend · P99 延迟",
// or the metric's own name when the query is not a recognised signal.
func reportChartTitle(identity chartIdentity, lang string) string {
	name := identity.metric
	switch identity.labelKey {
	case "errorRate":
		name = reportText(lang, "错误率", "錯誤率", "Error rate")
	case "latency":
		name = reportText(lang, "延迟", "延遲", "Latency")
	case "quantileLatency":
		name = identity.quantile + " " + reportText(lang, "延迟", "延遲", "latency")
	}
	if name == "" {
		return ""
	}
	usable := func(title string) bool {
		return title == strings.TrimSpace(SafeText(title)) && short(title, chartTitleLimit) && !IsProtocolText(title) && safeMarkdown(title)
	}
	for _, label := range []string{"service_name", "service", "pod", "instance", "host"} {
		if scope := identity.scope[label]; scope != "" && usable(scope+" · "+name) {
			return scope + " · " + name
		}
	}
	if !usable(name) {
		return ""
	}
	return name
}

// FromReport uses the stable block keys of rca-investigation. Missing source material is recorded
// in gaps; it cannot silently become a positive finding.
func FromReport(r ReportPage, sources map[string]Source, lang string, peakIsWindowMaximum bool) Document {
	refs := append([]string{r.ReportRef, r.IncidentRef}, r.Refs...)
	refs = slices.DeleteFunc(refs, func(ref string) bool { return ref == "" })
	slices.Sort(refs)
	refs = slices.Compact(refs)
	dropped := false
	copy := func(s string, limit int, refs []string) string {
		s = strings.TrimSpace(SafeText(s))
		if limit > 0 && !short(s, limit) {
			s = textutil.ClipRunes(s, limit-1)
		}
		if IsProtocolText(s) || !safeMarkdown(s) {
			dropped = true
			return ""
		}
		if _, _, _, err := Interpolate(s, refs, sources); err != nil {
			dropped = true
			return ""
		}
		return s
	}
	summary := copy(r.Headline, headerTitleLimit, refs)
	title := summary
	if title == "" {
		title = copy(literalReportTitle(r.Conclusion), headerTitleLimit, refs)
	}
	if title == "" && r.Status == "inconclusive" {
		suffix := reportText(lang, "未得出结论", "未得出結論", "No conclusion reached")
		name := strings.TrimSpace(cmp.Or(r.AlertName, r.Title))
		object := strings.TrimSpace(r.Object)
		if name != object && !strings.HasPrefix(name, object+" ") && object != "" {
			name = strings.TrimSpace(object + " " + name)
		}
		if name = copy(literalReportTitle(name), headerTitleLimit-len([]rune(suffix))-3, refs); name != "" {
			title = name + " · " + suffix
		} else {
			title = suffix
		}
	}
	if title == "" && r.ReportRef == "" {
		title = copy(literalReportTitle(r.Title), headerTitleLimit, refs)
	}
	header := Header{Title: title, Refs: refs}
	if title == "" {
		header.TitleKey = "pages.report.title"
	}
	if summary == "" {
		summary = copy(r.Conclusion, 40, refs)
	}
	header.Summary = summary
	titleKey := "pages.conclusion.title"
	tone := "info"
	if r.Status == "inconclusive" {
		titleKey = "pages.conclusion.insufficient_evidence"
		tone = "warn"
	}
	callout := Block{Type: "callout", Key: "conclusion", TitleKey: titleKey, Width: "two-thirds", Refs: refs, Tone: tone}
	if summary != "" && len([]rune(summary)) <= 30 {
		callout.Title = summary
		callout.TitleKey = ""
	} else if summary != "" {
		callout.Points = []string{summary}
	}
	peak := Item{LabelKey: "pages.metrics.observed", Ref: r.ReportRef, Pick: "metric_peak"}
	if r.Peak != nil {
		peak.Unit = r.Peak.Unit
		switch {
		case r.Peak.SeriesRef != "":
			peak.LabelKey = ""
			peak.Label = truncate(reportText(lang, "观测峰值", "觀測峰值", "Observed peak")+" · "+r.Peak.Metric, 32)
		case peakIsWindowMaximum:
			peak.LabelKey = "pages.metrics.incident_peak"
		default:
			peak.LabelKey = "pages.metrics.latest_alert_value"
		}
	}
	threshold := Item{Label: reportText(lang, "告警阈值", "告警門檻", "Alert threshold"), Ref: r.ReportRef, Pick: "metric_threshold"}
	if r.Threshold != nil {
		threshold.Unit = r.Threshold.Unit
		if r.Peak != nil && r.Peak.SeriesRef == "" {
			peak.Compare = map[string]Field{"threshold": {Ref: threshold.Ref, Pick: threshold.Pick, Unit: threshold.Unit}}
		}
	}
	items := []Item{
		{Label: reportText(lang, "事件时长", "事件時長", "Incident duration"), Ref: r.ReportRef, Pick: "incident_duration_seconds", Unit: "s"},
		peak,
		threshold,
		{Label: reportText(lang, "受影响服务", "受影響服務", "Affected services"), Ref: r.ReportRef, Pick: "affected_service_count"},
	}
	var reportData map[string]any
	_ = json.Unmarshal(sources[r.ReportRef].Result, &reportData)
	items = slices.DeleteFunc(items, func(item Item) bool {
		_, ok := numberValue(reportData[item.Pick])
		return !ok
	})
	if len(items) == 0 {
		callout.Width = "full"
	}
	blocks := []Block{callout}
	if len(items) > 0 {
		blocks = append(blocks, Block{Type: "stats", Key: "metrics", Width: "one-third", Cover: true, Items: items})
	}
	blocks = append(blocks, reportMetricCharts(r, sources, lang)...)
	if r.TopologyRef != "" && r.TopologyCenter != "" {
		block := Block{Type: "topology", Key: "topology", Width: "two-thirds",
			Title: reportText(lang, "事故拓扑", "事故拓撲", "Incident topology"),
			Ref:   r.TopologyRef, Center: r.TopologyCenter, Depth: 2, Highlight: highlightIDs(r.TopologyHighlight)}
		if meta := sources[r.TopologyRef].Meta; meta != nil && meta.Kind == TopologyReference {
			block.Title, block.TitleKey = "", "topology.referenceTitle"
		}
		blocks = append(blocks, block)
	}
	if r.CandidatesRef != "" {
		verdicts := slices.Clone(r.Verdicts)
		for i := range verdicts {
			verdicts[i].Reason = copy(verdicts[i].Reason, 60, verdicts[i].Refs)
		}
		blocks = append(blocks, Block{Type: "ranking", Key: "candidates", Width: "two-thirds", Cover: true,
			Ref: r.CandidatesRef, Pick: "candidates", Limit: 20, Verdicts: verdicts})
	}
	timeline := []string{r.ReportRef}
	if r.IncidentRef != "" {
		timeline = append(timeline, r.IncidentRef)
	}
	if r.CandidatesRef != "" {
		timeline = append(timeline, r.CandidatesRef)
	}
	timeline = append(timeline, r.TimelineRefs...)
	blocks = append(blocks, Block{Type: "timeline", Key: "timeline", Width: "one-third", Cover: true, Sources: timeline})
	var pairs []Pair
	if r.HasObject {
		pairs = append(pairs, Pair{LabelKey: "pages.impact.object", Ref: r.ReportRef, Pick: "object"})
	}
	if r.HasAgreement {
		pairs = append(pairs, Pair{LabelKey: "pages.impact.agreement", Ref: r.ReportRef, Pick: "agreement"})
	}
	if len(pairs) > 0 {
		blocks = append(blocks, Block{Type: "kv", Key: "impact", Width: "one-third", Pairs: pairs})
	}
	var checks []Item
	for _, check := range r.Checks {
		if check.Text = copy(check.Text, 40, check.Refs); check.Text != "" {
			checks = append(checks, check)
		}
	}
	if len(checks) > 0 {
		blocks = append(blocks, Block{Type: "checklist", Key: "verification", TitleKey: "pages.report.refutation_checks", Items: checks})
	}
	if len(r.Evidence) > 0 {
		rows := slices.Clone(r.Evidence[:min(len(r.Evidence), 20)])
		for i := range rows {
			rows[i].Finding = copy(rows[i].Finding, reportFindingLimit, []string{rows[i].Ref})
		}
		blocks = append(blocks, Block{Type: "evidence", Key: "evidence", TitleKey: "pages.stats.evidence", Fold: true, EvidenceRows: rows})
	}
	body := copy(strings.TrimSpace(r.Conclusion+"\n"+r.LegacyRefutation), 0, refs)
	if body != "" && body != summary {
		blocks = append(blocks, Block{Type: "text", Key: "context", TitleKey: "pages.report.conclusion_details", Body: body, Fold: true, Refs: refs})
	}
	gaps := make([]Item, 0, 8)
	for _, gap := range r.Gaps[:min(len(r.Gaps), 7)] {
		gap.Text = copy(gap.Text, 60, refs)
		if gap.Text != "" || gap.LabelKey != "" {
			gap.Result, gap.Refs = "unknown", refs
			gaps = append(gaps, gap)
		}
	}
	if dropped {
		gaps = append(gaps, Item{LabelKey: "pages.gaps.unverified_text", Result: "unknown"})
	}
	if len(gaps) > 0 {
		blocks = append(blocks, Block{Type: "checklist", Key: "gaps", TitleKey: "pages.stats.gaps", Fold: true, Items: gaps})
	}
	if len(r.Actions) > 0 {
		var items []Item
		for _, rec := range r.Actions[:min(8, len(r.Actions))] {
			if title := copy(literalReportTitle(rec.Text), reportActionLimit, refs); title != "" {
				items = append(items, Item{Kind: "manual", Title: title, Refs: []string{r.ReportRef}})
			}
		}
		if len(items) > 0 {
			blocks = append(blocks, Block{Type: "action_list", Key: "actions", Items: items})
		}
	}
	if r.Process != nil {
		blocks = append(blocks, Block{Type: "stats", Key: "process", Title: reportText(lang, "调查过程", "調查過程", "Investigation process"), Fold: true, Items: []Item{
			{LabelKey: "pages.stats.evidence", Ref: r.ReportRef, Pick: "evidence_count"},
			{LabelKey: "pages.stats.gaps", Ref: r.ReportRef, Pick: "gap_count"},
			{LabelKey: "pages.stats.checks", Ref: r.ReportRef, Pick: "check_count"},
			{LabelKey: "pages.stats.duration", Ref: r.ReportRef, Pick: "duration_ms"},
		}})
	}
	return Document{Header: header, Blocks: blocks}
}
