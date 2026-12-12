package pages

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"picus/internal/telemetry"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/config"
	"picus/internal/redact"
	"picus/internal/textutil"
	"picus/internal/topology/catalog"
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
	Location        *time.Location
	Period          *Period
	ChartPeriod     *Period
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

func prepareReportCopy(s string, limit int) string {
	s = strings.TrimSpace(SafeText(s))
	if limit > 0 && !short(s, limit) {
		s = textutil.ClipRunes(s, limit-1)
	}
	return s
}

func inconclusiveTitle(object, name, lang string) (subject, suffix string) {
	suffix = reportText(lang, "未得出结论", "未得出結論", "No conclusion reached")
	name, object = strings.TrimSpace(name), strings.TrimSpace(object)
	if name != object && !strings.HasPrefix(name, object+" ") && object != "" {
		name = strings.TrimSpace(object + " " + name)
	}
	return prepareReportCopy(literalReportTitle(name), headerTitleLimit-len([]rune(suffix))-3), suffix
}

// AlertChartRef names the chart source of the alert's own signal ("prom:" + AlertChartRef), drawn
// when the investigation cited no range query so the report still shows the metric that fired.
const AlertChartRef = "alert-signal"

// AlertSignalQuery turns an alert rule into the query for its firing group: the measured vector
// with the threshold comparison removed and the group's labels pinned. matchesChart accepts it, so
// the chart carries the alert threshold. ok is false when the rule cannot be pinned safely.
func AlertSignalQuery(ruleExpr string, scope map[string]string) (string, bool) {
	if ruleExpr == "" || len(scope) == 0 {
		return "", false
	}
	rule, err := parser.ParseExpr(ruleExpr)
	if err != nil {
		return "", false
	}
	comparison, ok := unwrapPromQL(rule).(*parser.BinaryExpr)
	if !ok || !comparison.Op.IsComparisonOperator() || comparison.ReturnBool {
		return "", false
	}
	var signal parser.Expr
	switch {
	case isPromNumberLiteral(comparison.RHS):
		signal = comparison.LHS
	case isPromNumberLiteral(comparison.LHS):
		signal = comparison.RHS
	default:
		return "", false
	}
	if signal.Type() != parser.ValueTypeVector || !scopeReportSignal(signal, scope, true) {
		return "", false
	}
	return unwrapPromQL(signal).String(), true
}

func isPromNumberLiteral(expr parser.Expr) bool {
	_, ok := unwrapPromQL(expr).(*parser.NumberLiteral)
	return ok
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

type reportMetricChart struct {
	block  Block
	query  ReportChartQuery
	scope  string
	object string
}

// reportMetricCharts uses publication-time samples and the verified alert threshold.
func reportMetricCharts(r ReportPage, sources, frozen map[string]Source, lang string) []reportMetricChart {
	var highlight json.RawMessage
	if r.Period != nil {
		start, startOK := timestamp(r.Period.Start)
		end, endOK := timestamp(r.Period.End)
		if startOK && endOK && start <= end {
			highlight, _ = json.Marshal(map[string]string{"start": r.Period.Start, "end": r.Period.End})
		}
	}
	var charts []reportMetricChart
	resolver := newResolver(sources)
	seen := make(map[ReportChartQuery]bool)
	for _, source := range frozen {
		if source.Meta != nil {
			seen[source.Meta.ReportChartQuery()] = true
		}
	}
	// The alert's own signal comes last: it is only fetched when no cited range query was.
	rows := append(slices.Clone(r.Evidence), EvidenceRow{Ref: AlertChartRef})
	for _, row := range rows {
		ref := "prom:" + row.Ref
		source := sources[ref]
		if frozen[ref].Ref != "" || frozen[row.Ref].Ref != "" || source.Kind != "platform" {
			continue
		}
		source.Ref = ref
		fetched, err := resolver.object(source)
		if err != nil || len(list(fetched["series"])) == 0 {
			continue
		}
		meta := resolver.sourceMeta(source)
		meta.Query = cmp.Or(str(fetched["query"]), meta.Query)
		if meta.Query == "" {
			// Older callers may supply the range description in the cited step.
			if step := sources[row.Ref]; reportPromRange(step) != nil {
				step.Ref = row.Ref
				stepMeta := resolver.sourceMeta(step)
				meta.Query, meta.Datasource = stepMeta.Query, stepMeta.Datasource
				meta.WindowStart, meta.WindowEnd, meta.StepSeconds = stepMeta.WindowStart, stepMeta.WindowEnd, stepMeta.StepSeconds
			}
		}
		key := meta.ReportChartQuery()
		if key.Query == "" || seen[key] {
			continue
		}
		seen[key] = true
		query := key.Query
		chart := Block{
			Type: "chart", Kind: "line",
			Ref: ref, Pick: "series", Highlight: highlight,
		}
		if masked, _ := redact.String(query); masked == query && !key.Start.IsZero() && !key.End.IsZero() &&
			!strings.Contains(query, redact.Placeholder) {
			chart.exploreURL = grafanaExploreURL(r.GrafanaURL, r.GrafanaSource, query,
				[2]float64{float64(key.Start.UnixMilli()), float64(key.End.UnixMilli())})
		}
		identity := promChartIdentity(query)
		series := list(fetched["series"])
		scope := reportChartScope(identity, series)
		chart.Title = reportChartTitle(identity, scope, r.Object, "", lang)
		if t := r.Threshold; t != nil && t.matchesChart(query, identity.metric, series) {
			chart.ThresholdRef = &Field{Ref: r.ReportRef, Pick: "metric_threshold", Unit: t.Unit}
		}
		charts = append(charts, reportMetricChart{block: chart, query: key, scope: scope, object: r.Object})
	}
	sortReportMetricCharts(charts, cmp.Or(r.ChartPeriod, r.Period))
	return charts[:min(len(charts), ReportChartLimit-len(frozen))]
}

func reportPeriodTimes(period *Period) (start, end time.Time) {
	if period != nil {
		start, _ = time.Parse(time.RFC3339Nano, period.Start)
		end, _ = time.Parse(time.RFC3339Nano, period.End)
	}
	return
}

func sortReportMetricCharts(charts []reportMetricChart, period *Period) {
	start, end := reportPeriodTimes(period)
	slices.SortStableFunc(charts, func(a, b reportMetricChart) int {
		switch {
		case a.query.Overlaps(start, end) == b.query.Overlaps(start, end):
			return 0
		case a.query.Overlaps(start, end):
			return -1
		default:
			return 1
		}
	})
}

func layoutReportMetricCharts(charts []reportMetricChart, period *Period, lang string) []Block {
	start, end := reportPeriodTimes(period)
	width := [...]string{"full", "full", "half", "one-third"}[len(charts)]
	baseline := func(q ReportChartQuery) bool {
		return !start.IsZero() && !q.End.IsZero() && !q.End.After(start)
	}
	var blocks []Block
	for i, chart := range charts {
		b, q := chart.block, chart.query
		b.Key, b.Width, b.Cover = fmt.Sprintf("metric-%d", i+1), width, i == 0
		fault := q.Overlaps(start, end)
		if q.Query != "" && (fault || baseline(q)) && slices.ContainsFunc(charts, func(other reportMetricChart) bool {
			o := other.query
			return q.Datasource == o.Datasource && q.Query == o.Query &&
				(fault && baseline(o) || baseline(q) && o.Overlaps(start, end))
		}) {
			suffix := reportText(lang, "基线", "基線", "Baseline")
			if fault {
				suffix = reportText(lang, "故障窗", "故障窗", "Fault window")
			}
			identity := promChartIdentity(q.Query)
			b.Title = reportChartTitle(identity, cmp.Or(chart.scope, chartObject(identity.scope, "")), chart.object, " · "+suffix, lang)
			b.TitleKey = ""
		}
		blocks = append(blocks, b)
	}
	return blocks
}

// ReportChartSources returns only the series already frozen into a chart.
func (in Publication) ReportChartSources() map[string]Source {
	sources := make(map[string]Source)
	for _, s := range in.Snapshot.Sources {
		if (reportPromSource(s) || s.Kind == "query_promql") && slices.ContainsFunc(in.Document.Blocks, func(b Block) bool {
			return b.Type == "chart" && b.Ref == s.Ref
		}) {
			sources[s.Ref] = s
		}
	}
	return sources
}

// AddReportCharts resolves only the additional charts. All other blocks and their sources
// are copied from the current version, including thresholds verified during its publication.
func (in *Publication) AddReportCharts(r ReportPage, sources map[string]Source) (bool, error) {
	frozen := in.ReportChartSources()
	if len(frozen) >= ReportChartLimit {
		return false, nil
	}
	r.Period, r.Threshold = in.Snapshot.Header.Period, in.ReportThreshold
	r.ReportRef = fmt.Sprintf("report:%d", in.SourceID)
	var current []reportMetricChart
	resolved := make(map[string]ResolvedBlock)
	oldKeys := make(map[string]bool)
	for _, b := range in.Document.Blocks {
		if s, ok := frozen[b.Ref]; b.Type == "chart" && ok {
			var q ReportChartQuery
			if s.Meta != nil {
				q = s.Meta.ReportChartQuery()
			}
			current = append(current, reportMetricChart{block: b, query: q, object: r.Object})
			oldKeys[b.Key] = true
			if i := slices.IndexFunc(in.Snapshot.Blocks, func(r ResolvedBlock) bool { return r.Key == b.Key }); i >= 0 {
				resolved[b.Ref] = in.Snapshot.Blocks[i]
			}
		}
	}
	additions := reportMetricCharts(r, sources, frozen, in.Language)
	if len(additions) == 0 {
		return false, nil
	}
	available := maps.Clone(sources)
	in.addFrozenChartEvents(available)
	if r.Threshold != nil {
		for _, s := range in.Snapshot.Sources {
			if s.Ref == r.ReportRef {
				s.Result, _ = json.Marshal(map[string]float64{"metric_threshold": r.Threshold.Value})
				available[s.Ref] = s
				break
			}
		}
	}
	period := cmp.Or(r.ChartPeriod, r.Period)
	original := *in
	for _, addition := range additions {
		if len(in.Document.Blocks) >= pageBlockLimit || len(in.Snapshot.Blocks) >= pageBlockLimit {
			break
		}
		part, err := Resolve(Document{Header: Header{TitleKey: "pages.report.title"}, Blocks: []Block{addition.block},
			reportLocation: cmp.Or(r.Location, time.UTC)}, in.Language, available)
		var issue Issue
		if errors.As(err, &issue) && issue.Code == "snapshot_too_large" {
			continue
		}
		if err != nil {
			return false, err
		}
		if part.Blocks[0].State != "ok" {
			continue
		}
		resolved[addition.block.Ref] = part.Blocks[0]
		group := append(slices.Clone(current), addition)
		sortReportMetricCharts(group, period)
		blocks := layoutReportMetricCharts(group, period, in.Language)
		merged := original
		merged.Document.Blocks = slices.DeleteFunc(slices.Clone(original.Document.Blocks), func(b Block) bool { return oldKeys[b.Key] })
		merged.Snapshot.Blocks = slices.DeleteFunc(slices.Clone(original.Snapshot.Blocks), func(b ResolvedBlock) bool { return oldKeys[b.Key] })
		merged.Snapshot.Sources = slices.Clone(in.Snapshot.Sources)
		for _, s := range part.Sources {
			if !slices.ContainsFunc(merged.Snapshot.Sources, func(old Source) bool { return old.Ref == s.Ref }) {
				merged.Snapshot.Sources = append(merged.Snapshot.Sources, s)
			}
		}
		var displayed []ResolvedBlock
		for _, b := range blocks {
			view := resolved[b.Ref]
			view.Key, view.Width, view.Cover = b.Key, b.Width, b.Cover
			view.Title, view.TitleKey = b.Title, b.TitleKey
			displayed = append(displayed, view)
		}
		docAt := 1
		if len(merged.Document.Blocks) > 1 && merged.Document.Blocks[1].Key == "metrics" {
			docAt++
		}
		snapAt := min(docAt, len(merged.Snapshot.Blocks))
		merged.Document.Blocks = slices.Insert(merged.Document.Blocks, min(docAt, len(merged.Document.Blocks)), blocks...)
		merged.Snapshot.Blocks = slices.Insert(merged.Snapshot.Blocks, snapAt, displayed...)
		doc, docErr := json.Marshal(merged.Document)
		snapshot, snapErr := json.Marshal(merged.Snapshot)
		if err := errors.Join(docErr, snapErr); err != nil {
			return false, err
		}
		if len(doc) <= MaxDocumentBytes && len(snapshot) <= MaxSnapshotBytes {
			merged.frozenCover = nil
			*in, current = merged, group
		}
	}
	return len(current) > len(frozen), nil
}

func (in Publication) addFrozenChartEvents(sources map[string]Source) {
	events := make(map[string][]map[string]any)
	for _, b := range in.Snapshot.Blocks {
		if b.Type != "timeline" {
			continue
		}
		for _, raw := range list(record(b.Data)["events"]) {
			event := record(raw)
			ref := str(event["ref"])
			events[ref] = append(events[ref], event)
		}
	}
	for _, s := range in.Snapshot.Sources {
		rows := events[s.Ref]
		if len(rows) == 0 || !oneOf(s.Kind, "incident", "change", "alert", "get_restarts") {
			continue
		}
		data := map[string]any{"events": rows}
		if s.Kind == "get_restarts" {
			var items []map[string]any
			for _, row := range rows {
				if str(row["kind"]) == "restart" {
					items = append(items, map[string]any{"down_at": row["at"], "name": row["label"]})
				}
			}
			data = map[string]any{"items": items}
		}
		s.Result, _ = json.Marshal(data)
		sources[s.Ref] = s
	}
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
			// Sorted, so the pinned matchers print the same way each time and expressions compare equal.
			for _, key := range slices.Sorted(maps.Keys(scope)) {
				value := scope[key]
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

// reportChartScope prefers a common display name if the resulting series agree on it.
func reportChartScope(identity chartIdentity, series []any) string {
	scope := chartObject(identity.scope, "")
	if len(series) > 0 {
		name := chartObject(labelsOf(record(series[0])), scope)
		if name != "" && !slices.ContainsFunc(series[1:], func(line any) bool {
			return chartObject(labelsOf(record(line)), scope) != name
		}) {
			return name
		}
	}
	return scope
}

// reportChartTitle keeps the metric family intact when the object and the title exceed the limit.
func reportChartTitle(identity chartIdentity, scope, object, suffix, lang string) string {
	var name string
	switch identity.labelKey {
	case "errorRate":
		name = reportText(lang, "错误率", "錯誤率", "Error rate")
	case "latency":
		name = reportText(lang, "延迟", "延遲", "Latency")
	case "quantileLatency":
		name = identity.quantile + " " + reportText(lang, "延迟", "延遲", "latency")
		if identity.byEndpoint {
			name = reportText(lang, "各接口 "+name, "各端點 "+name, "per-endpoint "+name)
		}
	}
	if name == "" {
		name = catalog.ReportMetricTitle(identity.metrics, lang, telemetry.APMMetricRole)
	}
	if name == "" {
		name = reportText(lang, "监控指标", "監控指標", "Monitoring metrics")
		if family, _, found := strings.Cut(identity.metric, "_"); found && family != "" && len(family) <= 12 {
			name = family + reportText(lang, " 指标", " 指標", " metrics")
		}
		scope = cmp.Or(scope, chartObjectName(object))
	}
	limit := 24
	if lang == "en" {
		limit = chartTitleLimit
	}
	if !short(name+suffix, limit) {
		// A long English family name still fits on its own.
		return name
	}
	scope, _ = redact.String(literalReportTitle(strings.Join(strings.Fields(scope), " ")))
	usable := func(title string) bool {
		return title == strings.TrimSpace(SafeText(title)) && short(title, limit) && !IsProtocolText(title) && safeMarkdown(title)
	}
	if scope != "" && !strings.HasPrefix(strings.ToLower(name+" "), strings.ToLower(scope+" ")) &&
		usable(scope+" "+name+suffix) {
		return scope + " " + name + suffix
	}
	return name + suffix
}

// FromReport uses the stable block keys of rca-investigation. Missing source material is recorded
// in gaps; it cannot silently become a positive finding.
func FromReport(r ReportPage, sources map[string]Source, lang string, peakIsWindowMaximum bool) Document {
	refs := append([]string{r.ReportRef, r.IncidentRef}, r.Refs...)
	refs = slices.DeleteFunc(refs, func(ref string) bool { return ref == "" })
	slices.Sort(refs)
	refs = slices.Compact(refs)
	dropped := false
	checkCopy := func(s string, refs []string) bool {
		if IsProtocolText(s) || !safeMarkdown(s) {
			dropped = true
			return false
		}
		if _, _, _, err := Interpolate(s, refs, sources); err != nil {
			dropped = true
			return false
		}
		return true
	}
	copy := func(s string, limit int, refs []string) string {
		s = prepareReportCopy(s, limit)
		if !checkCopy(s, refs) {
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
		subject, suffix := inconclusiveTitle(r.Object, cmp.Or(r.AlertName, r.Title), lang)
		title = suffix
		if checkCopy(subject, refs) && subject != "" {
			title = subject + " · " + suffix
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
	charts := reportMetricCharts(r, sources, nil, lang)
	blocks = append(blocks, layoutReportMetricCharts(charts, cmp.Or(r.ChartPeriod, r.Period), lang)...)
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
	return Document{Header: header, Blocks: blocks, reportLocation: cmp.Or(r.Location, time.UTC)}
}
