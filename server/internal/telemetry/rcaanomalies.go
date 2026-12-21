package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/rca"
)

const (
	// Four family scrape probes and twenty-two shared queries cover every object without per-node requests.
	rcaMaxMetricQueries  = 26
	rcaMetricConcurrency = 4
	rcaMaxMetricSeries   = 2500
	rcaMaxSeriesPoints   = 600
	rcaMetricsTimeout    = 25 * time.Second
	rcaFocusAbove        = 40
	rcaFocusMax          = 80
	// Fifteen seconds preserves the collector resolution; baseline gives way before fault-window resolution.
	rcaMinStepSeconds   = 15
	rcaBaselineDuration = 60 * time.Minute
	// Four scrapes tolerate jitter; a minute is the minimum smoothing window for fast collectors.
	rcaRateWindowSeconds = 60
	rcaRateScrapes       = 4
	// One hundred requests give P99's one-percent tail at least one observation; this is only a resolution floor.
	rcaP99MinRequests = 100
	// Ten minutes exposes slow scrape cadences without reading the full detection baseline.
	rcaScrapeProbeSeconds = 600
	// Five seconds resolves supported collector cadences while bounding each source's probe points.
	rcaScrapeProbeStepSeconds = 5
	// Three distinct samples provide two adjacent differences instead of relying on a single gap.
	rcaMinScrapeSamples = 3
	// Fifteen seconds is the collector default when a source has too little cadence evidence.
	rcaDefaultScrapeSeconds = 15
	// Below half the limit, an upward resource deviation is not evidence of capacity pressure.
	rcaSaturationMinShare = 0.5
)

// RCAWindow is a store window; endpoints are UTC times and the end is exclusive.
type RCAWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// RCAOnset keeps absent numbers nullable on the wire.
type RCAOnset struct {
	Status      string        `json:"status"`
	Direction   string        `json:"direction"`
	Start       time.Time     `json:"onset_start"`
	End         time.Time     `json:"onset_end"`
	DetectedAt  time.Time     `json:"detected_at"`
	RecoveredAt time.Time     `json:"recovered_at"`
	Shape       string        `json:"shape"`
	Score       *float64      `json:"score"`
	Baseline    *float64      `json:"baseline"`
	Peak        *float64      `json:"peak"`
	Quality     rca.Quality   `json:"quality"`
	Why         string        `json:"why,omitempty"`
	Episodes    []RCAOnset    `json:"episodes,omitempty"` // independent summaries for incident-wide gating
	Earlier     []time.Time   `json:"earlier,omitempty"`
	Known       []RCAWindow   `json:"known,omitempty"`
	Step        time.Duration `json:"step,omitempty"`
	RateWindow  time.Duration `json:"rate_window,omitempty"`
}

// Value restores missing numeric observations as NaN for the pure ranking functions.
// Preserve every episode because an early recovery cannot disprove a later fault.
// Keep historical coverage and smoothing because missing history cannot establish that an alert was healthy.
func (o RCAOnset) Value() rca.Onset {
	value := func(v *float64) float64 {
		if v == nil {
			return math.NaN()
		}
		return *v
	}
	out := rca.Onset{Status: o.Status, Direction: o.Direction, Start: o.Start, End: o.End,
		DetectedAt: o.DetectedAt, RecoveredAt: o.RecoveredAt, Shape: o.Shape, Score: value(o.Score), Baseline: value(o.Baseline),
		Peak: value(o.Peak), Quality: o.Quality, Why: o.Why, Earlier: o.Earlier, Step: o.Step, RateWindow: o.RateWindow}
	for _, known := range o.Known {
		out.Known = append(out.Known, rca.Window{Start: known.Start, End: known.End})
	}
	for _, episode := range o.Episodes {
		out.Episodes = append(out.Episodes, episode.Value())
	}
	return out
}

// RCAMetric carries both a detection and the query that reproduces its input.
type RCAMetric struct {
	Metric        string         `json:"metric"`
	Kind          rca.MetricKind `json:"kind"`
	Source        string         `json:"source,omitempty"`
	ExtraFailures *float64       `json:"extra_failures_per_second,omitempty"`
	Onset         RCAOnset       `json:"onset"`
	Query         string         `json:"query"`
}

// RCAObject is one service, virtual datastore, or host with the observations available for it.
type RCAObject struct {
	Name           string        `json:"name"`
	Kind           string        `json:"kind"`
	Hosts          []string      `json:"hosts,omitempty"`
	Missing        []string      `json:"missing,omitempty"`
	Metrics        []RCAMetric   `json:"metrics"`
	Changes        []rca.Change  `json:"changes"`
	HistoryCovered time.Duration `json:"-"`
}

// MarshalJSON reports covered history in whole seconds rather than duration nanoseconds.
func (o RCAObject) MarshalJSON() ([]byte, error) {
	type object RCAObject
	return json.Marshal(struct {
		object
		HistoryCoveredSeconds int64 `json:"history_covered_seconds"`
	}{object(o), int64(o.HistoryCovered / time.Second)})
}

// UnmarshalJSON restores covered history to a duration for tool-side baseline checks.
func (o *RCAObject) UnmarshalJSON(data []byte) error {
	type object RCAObject
	var wire struct {
		object
		HistoryCoveredSeconds int64 `json:"history_covered_seconds"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*o = RCAObject(wire.object)
	o.HistoryCovered = time.Duration(wire.HistoryCoveredSeconds) * time.Second
	return nil
}

// RCAEdge describes observations of calls in one direction.
type RCAEdge struct {
	Client         string      `json:"client"`
	Server         string      `json:"server"`
	ConnectionType string      `json:"connection_type,omitempty"`
	Metrics        []RCAMetric `json:"metrics"`
}

// RCABudget reports the actual batch and any observations omitted by a limit.
type RCABudget struct {
	Queries int `json:"queries"`
	Series  int `json:"series"`
	Points  int `json:"points"`
	// Resolution fields report the minimum among active families; queries use their own family settings.
	StepSeconds           int       `json:"step_seconds"`
	ScrapeIntervalSeconds int       `json:"scrape_interval_seconds"`
	RateWindowSeconds     int       `json:"rate_window_seconds"`
	Baseline              RCAWindow `json:"baseline"`
	MaxQueries            int       `json:"max_queries"`
	MaxSeries             int       `json:"max_series"`
	MaxPointsPerSeries    int       `json:"max_points_per_series"`
	TimeoutSeconds        int       `json:"timeout_seconds"`
	Incomplete            []string  `json:"incomplete"`
}

// RCAScope is where a service of a given name runs; "" when the data does not say.
type RCAScope struct {
	Namespace   string `json:"namespace,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// Compare orders scopes by namespace and then environment.
func (s RCAScope) Compare(other RCAScope) int {
	return cmp.Or(cmp.Compare(s.Namespace, other.Namespace), cmp.Compare(s.Environment, other.Environment))
}

// RCAScopeConflict is a service name that stands for services in more than one scope.
type RCAScopeConflict struct {
	Service string     `json:"service"`
	Scopes  []RCAScope `json:"scopes"`
}

func rcaScopeConflicts(scopes map[string][]RCAScope) []RCAScopeConflict {
	var conflicts []RCAScopeConflict
	for name, observed := range scopes {
		var known RCAScope
		conflict := false
		for _, scope := range observed {
			if scope.Namespace != "" {
				conflict = conflict || known.Namespace != "" && known.Namespace != scope.Namespace
				known.Namespace = scope.Namespace
			}
			if scope.Environment != "" {
				conflict = conflict || known.Environment != "" && known.Environment != scope.Environment
				known.Environment = scope.Environment
			}
		}
		if conflict {
			distinct := make([]RCAScope, 0, len(observed))
			for _, scope := range observed {
				if scope != (RCAScope{}) {
					distinct = append(distinct, scope)
				}
			}
			slices.SortFunc(distinct, RCAScope.Compare)
			conflicts = append(conflicts, RCAScopeConflict{Service: name, Scopes: slices.Compact(distinct)})
		}
	}
	slices.SortFunc(conflicts, func(a, b RCAScopeConflict) int { return cmp.Compare(a.Service, b.Service) })
	return conflicts
}

// RCAAnomaliesResponse preserves observations separately from the ranking of root causes.
type RCAAnomaliesResponse struct {
	Window    RCAWindow           `json:"window"`
	Baseline  RCAWindow           `json:"baseline"`
	Services  []RCAObject         `json:"services"`
	Resources []RCAObject         `json:"resources"`
	Edges     []RCAEdge           `json:"edges"`
	Hosts     map[string][]string `json:"hosts"`
	Affected  []string            `json:"affected"`
	Missing   []string            `json:"missing"`
	Budget    RCABudget           `json:"budget"`
	// Own request queries must be complete for the alert, or for the whole query without an alert.
	RequestsComplete bool `json:"requests_complete"`

	Ambiguous []RCAScopeConflict `json:"ambiguous,omitempty"`
	Scoped    *RCAScope          `json:"scoped,omitempty"`
	Resolved  []RCAScopeConflict `json:"resolved,omitempty"`
}

type rcaMetricQuery struct {
	id, query, family       string
	spanServiceLabel        string
	step, rateWindowSeconds int
	matrix                  model.Matrix
	err                     error
	warnings                []string
	// trimmed counts the locally dropped series by the same object key used for metric assembly.
	trimmed map[string]int
	// upstream covers store errors, warnings, and responses outside the requested point budget.
	upstream    bool
	queried     bool
	alt         *rcaMetricQuery
	altOnly     map[string]bool // Objects whose own observations come from the alternate span dialect.
	scope       *ServiceScope   // Decode scope labels using the catalog that built the query.
	scopeLabels []string        // Labels added to the original grouping.
}

func (q *rcaMetricQuery) incompleteFor(object string) bool {
	return q.upstream || q.trimmed[object] > 0
}

func (q *rcaMetricQuery) queryFor(object string) string {
	if q.altOnly[object] {
		return q.alt.query
	}
	return q.query
}

func (q *rcaMetricQuery) identityQuery() bool {
	return q.id == "edge_requests" || q.id == "scopes" || q.id == "instances"
}

var rcaHostResourceIDs = []string{"cpu_used", "cpu_total", "memory_used", "memory_total", "filesystem_used", "filesystem_total"}

func (d *dialectCatalog) rcaQueries(scrapes map[string]int, host *Dialect, trace traceMetrics, focus []string) []rcaMetricQuery {
	spanWin := promDuration(max(rcaRateWindowSeconds, rcaRateScrapes*scrapes["span"]))
	graphWin := promDuration(max(rcaRateWindowSeconds, rcaRateScrapes*scrapes["service_graph"]))
	hostWin := promDuration(max(rcaRateWindowSeconds, rcaRateScrapes*scrapes["host"]))
	scope := activeServiceScope()
	scopeLabels := slices.Concat(scope.Namespace.Labels, scope.Environment.Labels)
	var pattern string
	if len(focus) > 0 {
		names := slices.Clone(focus)
		slices.Sort(names)
		for i, name := range names {
			names[i] = regexp.QuoteMeta(name)
		}
		pattern = fmt.Sprintf("%q", strings.Join(names, "|"))
	}
	selector := func(label, matchers string) string {
		if pattern != "" {
			matchers = strings.TrimPrefix(matchers+","+label+"=~"+pattern, ",")
		}
		if matchers == "" {
			return ""
		}
		return "{" + matchers + "}"
	}
	spanSelector := func(matchers string) string { return selector(trace.service, matchers) }
	grouped := func(id, family, by, expr string, args ...any) rcaMetricQuery {
		q := rcaMetricQuery{id: id, family: family, scope: scope, spanServiceLabel: trace.service}
		labels := strings.Split(by, ", ")
		base := len(labels)
		for _, endpoint := range q.scopeEndpoints() {
			for _, label := range scopeLabels {
				label = endpoint.prefix + label
				if !slices.Contains(labels, label) {
					labels = append(labels, label)
				}
			}
		}
		q.scopeLabels = labels[base:]
		q.query = fmt.Sprintf(expr, append([]any{strings.Join(labels, ", ")}, args...)...)
		return q
	}
	const rate = "sum by (%s) (rate(%s[%s]))"
	const histogram = "histogram_quantile(0.99, sum by (%s) (rate(%s[%s])))"
	seconds := func(expr string, milliseconds bool) string {
		if milliseconds {
			return "(" + expr + ") / 1000"
		}
		return expr
	}
	graphP99 := func(id, dims, metric string, milliseconds bool) rcaMetricQuery {
		if metric == "" {
			return rcaMetricQuery{id: id, family: "service_graph"}
		}
		if id == "incoming_p99" {
			metric += selector("server", "")
		}
		return grouped(id, "service_graph", dims, seconds(histogram, milliseconds), metric, graphWin)
	}
	queries := []rcaMetricQuery{
		grouped("requests", "span", trace.service, rate, trace.span.requests+spanSelector(traceInboundKinds), spanWin),
		grouped("failures", "span", trace.service, rate, trace.span.requests+spanSelector(traceInboundKinds+","+trace.statusCode+traceErrors), spanWin),
		grouped("p99", "span", trace.service+", le", seconds(histogram, trace.span.durationMillis), trace.span.duration+spanSelector(traceInboundKinds), spanWin),
		grouped("edge_requests", "service_graph", "client, server, connection_type, virtual_node", rate, trace.graph.requests, graphWin),
		grouped("edge_failures", "service_graph", "client, server, connection_type, virtual_node", rate, trace.graph.failed, graphWin),
		graphP99("client_p99", "client, server, virtual_node, le", trace.graph.clientDuration, trace.graph.clientDurationMillis),
		graphP99("server_p99", "client, server, virtual_node, le", trace.graph.duration, trace.graph.durationMillis),
		grouped("incoming_requests", "service_graph", "server", rate, trace.graph.requests+selector("server", ""), graphWin),
		grouped("incoming_failures", "service_graph", "server", rate, trace.graph.failed+selector("server", ""), graphWin),
		graphP99("incoming_p99", "server, le", trace.graph.clientDuration, trace.graph.clientDurationMillis),
		grouped("instances", "span", trace.service+", service_instance_id", `group by (%s) (%s{%s,service_instance_id!=""})`, trace.span.requests, traceInboundKinds),
		grouped("hosts", "span", trace.service+", host_name", `group by (%s) (%s)`, trace.span.requests+spanSelector(traceInboundKinds+`,host_name!=""`)),
		grouped("scopes", "span", trace.service, `group by (%s) (%s{%s})`, trace.span.requests, traceInboundKinds),
	}
	if host != nil && host.Scrape != nil {
		for _, capability := range host.Capabilities {
			if capability.Use != "rca" {
				continue
			}
			query, _, err := d.renderCapability(host, capability, nil, nil, hostWin)
			if err == nil {
				queries = append(queries, rcaMetricQuery{id: capability.ID, family: "host", query: query})
			}
		}
	}

	queries = append(queries,
		grouped("connections_used", "application", "service_name", `sum by (%s) (db_client_connections_usage%s)`, selector("service_name", `state="used"`)),
		grouped("connections_max", "application", "service_name", `sum by (%s) (db_client_connections_max%s)`, selector("service_name", "")),
		grouped("process_memory", "application", "service_name", `sum by (%s) (process_memory_usage_bytes%s)`, selector("service_name", "")),
	)
	for i := range queries {
		queries[i].rateWindowSeconds = max(rcaRateWindowSeconds, rcaRateScrapes*scrapes[queries[i].family])
	}
	return queries
}

func (d *dialectCatalog) hostScrapeQuery(shift string, start time.Time, seconds, step int) string {
	var probes []string
	for _, owner := range d.byObject[ObjectHost] {
		if s := owner.Scrape; s != nil {
			probes = append(probes, fmt.Sprintf(`max by (%[1]s) (timestamp(%[2]s{%[1]s!=""}%[3]s))`,
				s.SourceLabel, d.metrics[s.Metric].actual, shift))
		}
	}
	return fmt.Sprintf(`((%s) >= %.6f)[%s:%s]`,
		strings.Join(probes, " or "), float64(start.UnixMicro())/1e6, promDuration(seconds), promDuration(step))
}

func (d *dialectCatalog) hostScrapeResult(matrix model.Matrix) (*Dialect, model.Matrix) {
	hosts := d.byObject[ObjectHost]
	streams := make(map[*Dialect]model.Matrix)
	for _, stream := range matrix {
		for _, owner := range hosts {
			if s := owner.Scrape; s != nil && stream.Metric[model.LabelName(s.SourceLabel)] != "" {
				streams[owner] = append(streams[owner], stream)
				break
			}
		}
	}
	for _, owner := range hosts {
		if len(streams[owner]) != 0 {
			return owner, streams[owner]
		}
	}
	return nil, nil
}

func (m *Module) rcaAnomalies(w http.ResponseWriter, r *http.Request, _ auth.User) {
	// Keep timeout explanations in sync with this route's own deadline without mutating the module.
	module := *m
	module.timeout = rcaMetricsTimeout
	m = &module
	fault, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	prom, base, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), rcaMetricsTimeout)
	defer cancel()
	directory := activeDialects.Load()
	trace, _ := m.traceMetricProbeAt(ctx, prom, base, fault)
	var host *Dialect
	families := []struct {
		id, name, selector, labels string
		scrape                     int
		err                        error
		warnings                   []string
	}{
		{id: "span", name: "Span 指标", selector: fmt.Sprintf(`%s{%s}`, trace.span.requests, traceInboundKinds), labels: trace.service},
		{id: "service_graph", name: "服务图", selector: trace.graph.requests, labels: "client, server"},
		{id: "host", name: "主机资源"},
		{id: "application", name: "应用资源", selector: `{__name__=~"db_client_connections_usage|process_memory_usage_bytes"}`, labels: "service_name"},
	}
	if trace.alt != nil {
		families[0].selector = fmt.Sprintf(`{__name__=~%q,%s}`, trace.span.requests+"|"+trace.alt.span.requests, traceInboundKinds)
		families[0].labels = strings.Join(slices.Compact([]string{trace.service, trace.alt.service, "__name__"}), ", ")
	}
	group := new(errgroup.Group)
	group.SetLimit(rcaMetricConcurrency)
	for i := range families {
		group.Go(func() error {
			family := &families[i]
			probeAt := fault.start
			var query string
			if family.id == "host" {
				// Probe all host dialects on the same bounded grid.
				seconds := fault.seconds()
				step := max(rcaScrapeProbeStepSeconds, (seconds+rcaMaxSeriesPoints-2)/(rcaMaxSeriesPoints-1))
				// Align the final subquery evaluation to the last millisecond inside the fault window.
				end := fault.end.Add(-time.Nanosecond).UnixMilli()
				offset := end % (int64(step) * 1000)
				probeAt = time.UnixMilli(end - offset)
				var shift string
				if offset != 0 {
					shift = fmt.Sprintf(" offset -%dms", offset)
				}
				query = directory.hostScrapeQuery(shift, fault.start, seconds, step)
			} else {
				// Aggregate by source before the subquery to avoid per-series probe cardinality.
				query = fmt.Sprintf(`max by (%s) (timestamp(%s))[%s:%s]`, family.labels, family.selector,
					promDuration(rcaScrapeProbeSeconds), promDuration(rcaScrapeProbeStepSeconds))
			}
			probe, warnings, probeErr := prom.Query(ctx, query, probeAt)
			family.err, family.warnings = probeErr, []string(warnings)
			if matrix, ok := probe.(model.Matrix); ok {
				if family.id == "host" {
					host, matrix = directory.hostScrapeResult(matrix)
				}
				family.scrape = rcaScrapeInterval(matrix)
			}
			return nil
		})
	}
	_ = group.Wait()
	scrapes := map[string]int{}
	scrape := 0
	var probeNotes, probeMissing []string
	var firstProbeErr error
	var hostMissing string
	probeFailures := 0
	for _, family := range families {
		for _, warning := range family.warnings {
			probeNotes = append(probeNotes, family.name+"采样间隔："+warning)
		}
		if family.err != nil {
			status, _, message, _ := m.classify(prometheusSource, family.err)
			var promErr *v1.Error
			// Other 4xx responses are ErrClient even though the shared classifier exposes them as 502.
			if status >= http.StatusBadRequest && status < http.StatusInternalServerError ||
				errors.As(family.err, &promErr) && promErr.Type == v1.ErrClient {
				if family.id == "host" {
					hostMissing = "主机指标探测被后端拒绝：" + message
					probeNotes = append(probeNotes, hostMissing)
					probeMissing = append(probeMissing, hostMissing)
					continue
				}
				family.scrape = rcaDefaultScrapeSeconds
				probeNotes = append(probeNotes, fmt.Sprintf("%s采样间隔探测被后端拒绝，已回退默认 %d 秒", family.name, rcaDefaultScrapeSeconds))
			} else {
				if firstProbeErr == nil {
					firstProbeErr = family.err
				}
				probeFailures++
				note := family.name + "采样间隔探测失败，已跳过该指标族：" + message
				if family.id == "host" {
					hostMissing = note
				}
				probeNotes = append(probeNotes, note)
				probeMissing = append(probeMissing, note)
				continue
			}
		} else if family.id == "host" && host == nil {
			hostMissing = "故障时段的指标里没有主机指标"
			probeMissing = append(probeMissing, hostMissing)
			continue
		} else if family.scrape == 0 {
			family.scrape = rcaDefaultScrapeSeconds
			probeNotes = append(probeNotes, fmt.Sprintf("%s采样间隔探测没有结果或不同采样时刻不足 %d 个，已回退到默认 %d 秒并继续查询", family.name, rcaMinScrapeSamples, rcaDefaultScrapeSeconds))
		}
		scrapes[family.id] = family.scrape
		if scrape == 0 || family.scrape < scrape {
			scrape = family.scrape
		}
	}
	if probeFailures == len(families) {
		m.fail(w, r, prometheusSource, firstProbeErr)
		return
	}
	step := max(rcaMinStepSeconds, scrape, (fault.seconds()+rcaMaxSeriesPoints-2)/(rcaMaxSeriesPoints-1))
	capacity := time.Duration(rcaMaxSeriesPoints-1)*time.Duration(step)*time.Second - fault.end.Sub(fault.start)
	baseline := min(rcaBaselineDuration, max(time.Duration(0), capacity))
	span := timeRange{start: fault.start.Add(-baseline), end: fault.end}
	body := RCAAnomaliesResponse{
		Window: RCAWindow{fault.start, fault.end}, Baseline: RCAWindow{span.start, fault.start},
		Services: []RCAObject{}, Resources: []RCAObject{}, Edges: []RCAEdge{}, Hosts: map[string][]string{},
		Affected: []string{}, Missing: append([]string{}, probeMissing...),
		Budget: RCABudget{Queries: len(families), StepSeconds: step, ScrapeIntervalSeconds: scrape,
			RateWindowSeconds: max(rcaRateWindowSeconds, rcaRateScrapes*scrape), Baseline: RCAWindow{span.start, fault.start},
			MaxQueries: rcaMaxMetricQueries, MaxSeries: rcaMaxMetricSeries, MaxPointsPerSeries: rcaMaxSeriesPoints,
			TimeoutSeconds: int(rcaMetricsTimeout / time.Second), Incomplete: probeNotes},
	}
	if baseline < rcaBaselineDuration {
		body.Budget.Incomplete = append(body.Budget.Incomplete, fmt.Sprintf("保留完整故障窗，基线从 60 分钟缩短至 %.1f 分钟", fault.start.Sub(span.start).Minutes()))
	}
	queries := directory.rcaQueries(scrapes, host, trace.traceMetrics, nil)
	var alternates []rcaMetricQuery
	if trace.alt != nil {
		alternates = directory.rcaQueries(scrapes, nil, *trace.alt, nil)
	}
	// Reserve the whole primary batch before either stage can spend budget on the alternate.
	for i := range queries {
		q := &queries[i]
		q.step = max(step, scrapes[q.family])
		if scrapes[q.family] == 0 || q.query == "" {
			continue
		}
		if body.Budget.Queries >= rcaMaxMetricQueries {
			body.Budget.Incomplete = append(body.Budget.Incomplete, "指标查询次数达到上限")
			break
		}
		body.Budget.Queries++
		q.queried = true
	}
	for i := range queries {
		q := &queries[i]
		if trace.alt == nil || q.family != "span" || !q.queried {
			continue
		}
		q.alt = &alternates[i]
		q.alt.step = q.step
		if body.Budget.Queries >= rcaMaxMetricQueries {
			body.Budget.Incomplete = append(body.Budget.Incomplete, q.id+"：查询次数达到上限，已跳过备用 Span 方言")
			continue
		}
		body.Budget.Queries++
		q.alt.queried = true
	}
	run := func(identities bool) {
		var batch errgroup.Group
		batch.SetLimit(rcaMetricConcurrency)
		read := func(q *rcaMetricQuery) {
			batch.Go(func() error {
				matrix, warnings, err := m.rangeMatrix(ctx, prom, q.query, span, q.step)
				q.matrix, q.warnings, q.err = matrix, []string(warnings), err
				q.upstream = err != nil || len(warnings) > 0
				if q.family == "span" && q.spanServiceLabel != "service" {
					for _, stream := range matrix {
						if name := stream.Metric[model.LabelName(q.spanServiceLabel)]; name != "" {
							stream.Metric["service"] = name
						}
					}
				}
				return nil
			})
		}
		for i := range queries {
			q := &queries[i]
			if q.queried && q.identityQuery() == identities {
				read(q)
				if q.alt != nil && q.alt.queried {
					read(q.alt)
				}
			}
		}
		_ = batch.Wait()
	}
	run(true)
	merge := func(q *rcaMetricQuery, primaryRequests model.Matrix) {
		if q.alt == nil || !q.alt.queried {
			return
		}
		alt := q.alt
		for _, warning := range alt.warnings {
			body.Budget.Incomplete = append(body.Budget.Incomplete, q.id+"（备用 Span 方言）："+warning)
		}
		if alt.err != nil {
			body.Budget.Incomplete = append(body.Budget.Incomplete, q.id+"（备用 Span 方言）："+m.upstream(prometheusSource, alt.err).Error())
			return
		}
		q.upstream = q.upstream || alt.upstream
		identity := func(metric model.Metric) string {
			scope := rcaMetricScope(metric, q.scope, "")
			return fmt.Sprintf("%q/%q/%q", metric["service"], scope.Namespace, scope.Environment)
		}
		// A sparse failure counter must follow the dialect chosen for the service's requests.
		other := alt.matrix
		if q.id == "failures" || q.id == "p99" {
			other = mergeDialects(slices.Clone(primaryRequests), other, identity)[len(primaryRequests):]
		}
		primaryCount := len(q.matrix)
		q.matrix = mergeDialects(q.matrix, other, identity)
		q.altOnly = make(map[string]bool)
		for _, stream := range q.matrix[primaryCount:] {
			name := string(stream.Metric["service"])
			q.altOnly[name] = true
			if alt.spanServiceLabel != q.spanServiceLabel {
				if alt.spanServiceLabel != "service" {
					delete(stream.Metric, model.LabelName(alt.spanServiceLabel))
				}
				stream.Metric[model.LabelName(q.spanServiceLabel)] = stream.Metric["service"]
			}
		}
		for _, stream := range q.matrix[:primaryCount] {
			delete(q.altOnly, string(stream.Metric["service"]))
		}
	}
	params := r.URL.Query()
	alert := params.Get("service")
	filter := rcaScopeFilter{alert: alert, want: RCAScope{
		Namespace:   strings.TrimSpace(params.Get("namespace")),
		Environment: strings.TrimSpace(params.Get("environment")),
	}}
	for i := range queries {
		q := &queries[i]
		if q.id == "scopes" {
			merge(q, nil)
			if filter.want != (RCAScope{}) && q.queried && q.err == nil {
				scopes := rcaMetricScopes(*q, nil)
				body.Scoped = filter.observe(scopes)
				body.Resolved = rcaScopeConflicts(scopes)
			}
		}
	}
	var graph []RCAEdge
	focusAllowed := false
	for _, q := range queries {
		if q.id != "edge_requests" {
			continue
		}
		focusAllowed = q.queried && !q.upstream
		for _, stream := range filter.selectSeries(q) {
			client, server := string(stream.Metric["client"]), string(stream.Metric["server"])
			if client != "" && server != "" && stream.Metric["virtual_node"] != "client" {
				graph = append(graph, RCAEdge{Client: client, Server: server,
					ConnectionType: string(stream.Metric["connection_type"])})
			}
		}
	}
	downstream := RCAClosure(alert, graph, false)
	if focus, omitted := rcaMetricFocus(alert, graph, downstream); focusAllowed && len(focus) > 0 {
		body.Budget.Incomplete = append(body.Budget.Incomplete, fmt.Sprintf("已分析 %d 个相关对象，其余 %d 个未取数", len(focus), omitted))
		focused := directory.rcaQueries(scrapes, host, trace.traceMetrics, focus)
		var altFocused []rcaMetricQuery
		if trace.alt != nil {
			altFocused = directory.rcaQueries(scrapes, nil, *trace.alt, focus)
		}
		for i := range queries {
			q := &queries[i]
			if !q.identityQuery() {
				q.query = focused[i].query
				if q.alt != nil {
					q.alt.query = altFocused[i].query
				}
			}
		}
	}
	run(false)
	var primaryRequests model.Matrix
	for i := range queries {
		q := &queries[i]
		q.matrix = filter.selectSeries(*q)
		if q.alt != nil && q.id != "scopes" {
			q.alt.matrix = filter.selectSeries(*q.alt)
		}
		if q.id == "requests" {
			primaryRequests = q.matrix
		}
	}
	for i := range queries {
		q := &queries[i]
		if q.id != "scopes" {
			merge(q, primaryRequests)
		}
		if q.id == "scopes" && len(body.Resolved) > 0 {
			remaining := map[string]bool{}
			for _, conflict := range rcaScopeConflicts(rcaMetricScopes(*q, nil)) {
				remaining[conflict.Service] = true
			}
			body.Resolved = slices.DeleteFunc(body.Resolved, func(c RCAScopeConflict) bool { return remaining[c.Service] })
		}
	}
	successes := 0
	var firstErr error
	for i := range queries {
		q := &queries[i]
		if q.err != nil {
			if q.id == "scopes" {
				continue
			}
			if firstErr == nil {
				firstErr = q.err
			}
			body.Missing = append(body.Missing, q.id+"："+m.upstream(prometheusSource, q.err).Error())
			continue
		}
		if q.id != "scopes" && q.queried {
			successes++
		}
		for _, warning := range q.warnings {
			body.Budget.Incomplete = append(body.Budget.Incomplete, q.id+"："+warning)
		}
	}
	if successes == 0 && firstErr != nil {
		m.fail(w, r, prometheusSource, firstErr)
		return
	}
	rcaTrimMetrics(&body.Budget, queries, alert, downstream)
	if ctx.Err() != nil {
		body.Budget.Incomplete = append(body.Budget.Incomplete, "指标查询达到总超时，未取得的信号保持缺失")
	}
	m.assembleRCAAnomalies(&body, queries, graph, span, fault, alert, hostMissing)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func rcaMetricFocus(alert string, graph []RCAEdge, downstream map[string]bool) ([]string, int) {
	if alert == "" {
		return nil, 0
	}
	all, related := map[string]bool{}, maps.Clone(downstream)
	for _, edge := range graph {
		all[edge.Client], all[edge.Server] = true, true
		if edge.Server == alert {
			related[edge.Client] = true
		}
	}
	if len(all) <= rcaFocusAbove || len(related) > rcaFocusMax {
		return nil, 0
	}
	for name := range related {
		delete(all, name)
	}
	return rcaNames(related), len(all)
}

func rcaMetricObject(metric model.Metric) string {
	client, server := string(metric["client"]), string(metric["server"])
	if client != "" && server != "" {
		return rca.EdgeName(client, server)
	}
	return cmp.Or(server, string(metric["service"]), string(metric["service_name"]), string(metric["host_name"]))
}

func rcaTrimMetrics(budget *RCABudget, queries []rcaMetricQuery, alert string, downstream map[string]bool) {
	priority := func(stream *model.SampleStream) int {
		level := 2
		for _, label := range []model.LabelName{"service", "client", "server", "service_name"} {
			name := string(stream.Metric[label])
			if alert != "" && name == alert {
				return 0
			}
			if alert != "" && downstream[name] {
				level = 1
			}
		}
		return level
	}
	for i := range queries {
		q := &queries[i]
		sort.SliceStable(q.matrix, func(a, b int) bool {
			left, right := q.matrix[a], q.matrix[b]
			return left.Metric.String() < right.Metric.String()
		})
	}
	// Protect the alert and its downstream closure across the shared budget before keeping unrelated series.
	selected := make([]model.Matrix, len(queries))
	remaining := rcaMaxMetricSeries
	for level := 0; level < 3; level++ {
		for i := range queries {
			for _, stream := range queries[i].matrix {
				if priority(stream) != level {
					continue
				}
				if remaining == 0 {
					q := &queries[i]
					if q.trimmed == nil {
						q.trimmed = make(map[string]int)
					}
					q.trimmed[rcaMetricObject(stream.Metric)]++
					continue
				}
				selected[i] = append(selected[i], stream)
				remaining--
			}
		}
	}
	for i := range queries {
		q := &queries[i]
		if len(q.matrix) > len(selected[i]) {
			budget.Incomplete = append(budget.Incomplete, fmt.Sprintf("%s：序列预算不足，略去 %d 条序列", q.id, len(q.matrix)-len(selected[i])))
		}
		q.matrix = selected[i]
		budget.Series += len(q.matrix)
		for _, series := range q.matrix {
			budget.Points += min(len(series.Values), rcaMaxSeriesPoints)
			if len(series.Values) > rcaMaxSeriesPoints {
				q.upstream = true
				budget.Incomplete = append(budget.Incomplete, q.id+"：上游返回超出点数预算的序列，仅保留查询网格内的点")
			}
		}
		var partialP99 bool
		q.matrix, partialP99 = rcaMergeMetricScopes(*q)
		if partialP99 {
			budget.Incomplete = append(budget.Incomplete, q.id+"：同名服务有多个兼容作用域，P99 只取其中一条")
		}
	}
}

type rcaMetricEndpoint struct {
	name   model.LabelName
	prefix string
}

func (q rcaMetricQuery) scopeEndpoints() []rcaMetricEndpoint {
	switch q.family {
	case "span":
		return []rcaMetricEndpoint{{model.LabelName(cmp.Or(q.spanServiceLabel, "service")), ""}}
	case "application":
		return []rcaMetricEndpoint{{"service_name", ""}}
	case "service_graph":
		if strings.HasPrefix(q.id, "incoming_") {
			return []rcaMetricEndpoint{{"server", "server_"}}
		}
		return []rcaMetricEndpoint{{"client", "client_"}, {"server", "server_"}}
	}
	return nil
}

func rcaMetricScope(metric model.Metric, scope *ServiceScope, prefix string) RCAScope {
	first := func(labels []string) string {
		for _, label := range labels {
			if value := metric[model.LabelName(prefix+label)]; value != "" {
				return string(value)
			}
		}
		return ""
	}
	return RCAScope{Namespace: first(scope.Namespace.Labels), Environment: first(scope.Environment.Labels)}
}

func rcaMetricScopes(q rcaMetricQuery, names map[string]bool) map[string][]RCAScope {
	scopes := map[string][]RCAScope{}
	for _, stream := range q.matrix {
		name := string(stream.Metric["service"])
		if name != "" && (names == nil || names[name]) {
			if scope := rcaMetricScope(stream.Metric, q.scope, ""); scope != (RCAScope{}) {
				scopes[name] = append(scopes[name], scope)
			}
		}
	}
	return scopes
}

type rcaScopeFilter struct {
	alert string
	want  RCAScope
	known map[string]RCAScope
}

// Observe dimension presence before dropping any scope rows.
func (f *rcaScopeFilter) observe(scopes map[string][]RCAScope) *RCAScope {
	f.known = make(map[string]RCAScope, len(scopes))
	var effective RCAScope
	for name, observed := range scopes {
		var known RCAScope
		for _, scope := range observed {
			known.Namespace = cmp.Or(known.Namespace, scope.Namespace)
			known.Environment = cmp.Or(known.Environment, scope.Environment)
			if f.alert == "" || name == f.alert {
				if scope.Namespace == f.want.Namespace {
					effective.Namespace = f.want.Namespace
				}
				if scope.Environment == f.want.Environment {
					effective.Environment = f.want.Environment
				}
			}
		}
		f.known[name] = known
	}
	if effective == (RCAScope{}) {
		return nil
	}
	return &effective
}

func (f rcaScopeFilter) matches(name string, scope RCAScope) bool {
	compatible := func(want, got, known string) bool {
		return want == "" || got == want || got == "" && known == ""
	}
	known := f.known[name]
	return compatible(f.want.Environment, scope.Environment, known.Environment) &&
		(f.alert == "" || name != f.alert || compatible(f.want.Namespace, scope.Namespace, known.Namespace))
}

func (f rcaScopeFilter) selectSeries(q rcaMetricQuery) model.Matrix {
	if f.want == (RCAScope{}) || q.scope == nil {
		return q.matrix
	}
	endpoints := q.scopeEndpoints()
	var selected model.Matrix
	for _, stream := range q.matrix {
		blocked := slices.ContainsFunc(endpoints, func(endpoint rcaMetricEndpoint) bool {
			name := string(stream.Metric[endpoint.name])
			return !f.matches(name, rcaMetricScope(stream.Metric, q.scope, endpoint.prefix))
		})
		if !blocked {
			selected = append(selected, stream)
		}
	}
	return selected
}

func rcaMergeMetricScopes(q rcaMetricQuery) (model.Matrix, bool) {
	if q.id == "scopes" || len(q.scopeLabels) == 0 || len(q.matrix) == 0 {
		return q.matrix, false
	}
	quantile := strings.HasSuffix(q.id, "p99")
	presence := q.id == "instances" || q.id == "hosts"
	partialP99 := false
	byMetric := make(map[string]*model.SampleStream, len(q.matrix))
	for _, stream := range q.matrix {
		metric := maps.Clone(stream.Metric)
		for _, label := range q.scopeLabels {
			delete(metric, model.LabelName(label))
		}
		key := metric.String()
		if previous, ok := byMetric[key]; ok {
			if quantile {
				partialP99 = true
				if rcaUsableSampleCount(stream.Values) > rcaUsableSampleCount(previous.Values) {
					previous.Values = stream.Values
				}
			} else {
				previous.Values = rcaMergeMetricSamples(previous.Values, stream.Values, presence)
			}
			continue
		}
		stripped := *stream
		stripped.Metric = metric
		byMetric[key] = &stripped
	}
	merged := make(model.Matrix, 0, len(byMetric))
	for _, key := range slices.Sorted(maps.Keys(byMetric)) {
		merged = append(merged, byMetric[key])
	}
	return merged, partialP99
}

func rcaUsableSampleCount(values []model.SamplePair) int {
	count := 0
	for _, p := range values {
		if rcaFinite(float64(p.Value)) {
			count++
		}
	}
	return count
}

func rcaMergeMetricSamples(left, right []model.SamplePair, presence bool) []model.SamplePair {
	points := make([]model.SamplePair, 0, max(len(left), len(right)))
	for len(left) > 0 && len(right) > 0 {
		a, b := left[0], right[0]
		switch {
		case a.Timestamp < b.Timestamp:
			points, left = append(points, a), left[1:]
		case b.Timestamp < a.Timestamp:
			points, right = append(points, b), right[1:]
		default:
			if math.IsNaN(float64(a.Value)) {
				a.Value = b.Value
			} else if !presence && !math.IsNaN(float64(b.Value)) {
				a.Value += b.Value
			}
			points, left, right = append(points, a), left[1:], right[1:]
		}
	}
	return append(append(points, left...), right...)
}

type rcaObjectSeries map[string]rca.Series

// rcaScrapeInterval keeps the slowest source lower median so a lone gap cannot inflate a two-difference cadence.
func rcaScrapeInterval(matrix model.Matrix) int {
	slowest := 0.0
	for _, stream := range matrix {
		seen := map[float64]bool{}
		timestamps := make([]float64, 0, len(stream.Values))
		for _, sample := range stream.Values {
			at := float64(sample.Value)
			if rcaFinite(at) && !seen[at] {
				seen[at] = true
				timestamps = append(timestamps, at)
			}
		}
		if len(timestamps) < rcaMinScrapeSamples {
			continue
		}
		sort.Float64s(timestamps)
		differences := make([]float64, len(timestamps)-1)
		for i := range differences {
			differences[i] = timestamps[i+1] - timestamps[i]
		}
		sort.Float64s(differences)
		median := differences[(len(differences)-1)/2]
		slowest = max(slowest, median)
	}
	return int(math.Ceil(slowest))
}

func rcaGrid(stream *model.SampleStream, span timeRange, step int) rca.Series {
	count := min(rcaMaxSeriesPoints, span.seconds()/step+1)
	s := rca.Series{Start: span.start, Step: time.Duration(step) * time.Second, Values: make([]float64, count)}
	for i := range s.Values {
		s.Values[i] = math.NaN()
	}
	if stream != nil {
		for _, p := range stream.Values {
			i := int(time.UnixMilli(int64(p.Timestamp)).Sub(span.start).Round(s.Step) / s.Step)
			if i >= 0 && i < len(s.Values) {
				s.Values[i] = float64(p.Value)
			}
		}
	}
	return s
}

func rcaFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func rcaHasFault(s rca.Series, fault timeRange) bool {
	for i, v := range s.Values {
		if rcaFinite(v) && !s.At(i).Before(fault.start) && s.At(i).Before(fault.end) {
			return true
		}
	}
	return false
}

// rcaLatencyOnset requires minimum tail sampling in each rate window; it cannot correct coarse histogram interpolation.
// A histogram rate window repeats the same slow-request burst, so intermittent evidence must discount its smoothing tail.
func rcaLatencyOnset(s, requests rca.Series, rateWindowSeconds int, fault timeRange, options rca.OnsetOptions) rca.Onset {
	s.Values = append([]float64(nil), s.Values...)
	s.RateWindow = time.Duration(rateWindowSeconds) * time.Second
	lowVolume, lowFault := false, false
	for i := range s.Values {
		if i >= len(requests.Values) || !rcaFinite(requests.Values[i]) || requests.Values[i] < 0 {
			s.Values[i] = math.NaN()
			continue
		}
		if requests.Values[i]*float64(rateWindowSeconds) < rcaP99MinRequests {
			s.Values[i] = math.NaN()
			lowVolume = true
			at := s.At(i)
			lowFault = lowFault || !at.Before(fault.start) && at.Before(fault.end)
		}
	}
	options.Smoothing = time.Duration(rateWindowSeconds) * time.Second
	onset := rca.DetectOnset(rca.MetricLatency, s, options)
	if onset.Status == rca.StatusMissing || onset.Status == rca.StatusInsufficient {
		onset.Baseline, onset.Peak = math.NaN(), math.NaN()
	}
	onset.Quality.LowVolume = lowVolume
	for i := range onset.Episodes {
		onset.Episodes[i].Quality.LowVolume = lowVolume
	}
	if !rcaHasFault(s, fault) {
		onset = rca.Onset{Status: rca.StatusMissing, Why: "故障窗内没有可用的延迟数据",
			Baseline: math.NaN(), Peak: math.NaN(), Quality: onset.Quality}
		if lowFault {
			onset.Status = rca.StatusInsufficient
		}
	}
	if lowVolume && onset.Status == rca.StatusInsufficient {
		onset.Why = fmt.Sprintf("请求量不足：每个 rate 窗口至少需要 %d 次请求，低于下限的 P99 点已按缺点处理", rcaP99MinRequests)
	}
	return onset
}

// rcaLatencyQuery reproduces the sampling gate because sparse windows cannot resolve P99's one-percent tail.
func rcaLatencyQuery(latency, requests, labels string, rateWindowSeconds int) string {
	return fmt.Sprintf(`(%s) and on (%s) ((sum by (%s) (%s)) * %d >= %d)`,
		latency, labels, labels, requests, rateWindowSeconds, rcaP99MinRequests)
}

// Keep all episode verdicts across the telemetry boundary so the alert gate can inspect the complete incident history.
// Recurrence and judgeable history must survive serialization so repeated failures are not mistaken for health.
func rcaWireOnset(o rca.Onset) RCAOnset {
	number := func(v float64) *float64 {
		if !rcaFinite(v) {
			return nil
		}
		return &v
	}
	out := RCAOnset{Status: o.Status, Direction: o.Direction, Start: o.Start, End: o.End,
		DetectedAt: o.DetectedAt, RecoveredAt: o.RecoveredAt, Shape: o.Shape, Quality: o.Quality, Why: o.Why,
		Earlier: o.Earlier, Step: o.Step, RateWindow: o.RateWindow}
	for _, known := range o.Known {
		out.Known = append(out.Known, RCAWindow{Start: known.Start, End: known.End})
	}
	if o.Status != rca.StatusMissing {
		out.Baseline, out.Peak = number(o.Baseline), number(o.Peak)
	}
	if o.Status == rca.StatusAnomalous {
		out.Score = number(o.Score)
	}
	for _, episode := range o.Episodes {
		out.Episodes = append(out.Episodes, rcaWireOnset(episode))
	}
	return out
}

func rcaMissingMetric(metric string, kind rca.MetricKind, query, why string) RCAMetric {
	return RCAMetric{Metric: metric, Kind: kind, Query: query, Onset: RCAOnset{Status: rca.StatusMissing, Why: why,
		Quality: rca.Quality{MissingRatio: 1}}}
}

func rcaRatio(a, b rca.Series) rca.Series {
	out := rca.Series{Start: b.Start, Step: b.Step, RateWindow: max(a.RateWindow, b.RateWindow), Values: make([]float64, len(b.Values))}
	for i, denominator := range b.Values {
		out.Values[i] = math.NaN()
		if i < len(a.Values) && rcaFinite(a.Values[i]) && rcaFinite(denominator) && denominator > 0 {
			out.Values[i] = a.Values[i] / denominator
		}
	}
	return out
}

// RCAClosure is alert and every service reachable from it along edges (against them when reverse).
func RCAClosure(alert string, edges []RCAEdge, reverse bool) map[string]bool {
	out := map[string]bool{alert: true}
	queue := []string{alert}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, edge := range edges {
			from, to := edge.Client, edge.Server
			if reverse {
				from, to = to, from
			}
			if from == at && !out[to] {
				out[to] = true
				queue = append(queue, to)
			}
		}
	}
	return out
}

func rcaNames(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		if name != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Rate-based observations retain their smoothing lag so propagation comparisons allow for delayed detection.
func (m *Module) assembleRCAAnomalies(body *RCAAnomaliesResponse, queries []rcaMetricQuery, graph []RCAEdge, span, fault timeRange, alert, hostMissing string) {
	byID := map[string]*rcaMetricQuery{}
	series := map[string]rcaObjectSeries{}
	names, own := map[string]bool{}, map[string]bool{}
	datastores := map[string]bool{}
	edges := map[string]RCAEdge{}
	if alert != "" {
		// Keep topology intact when the metric budget drops an edge's observations.
		for _, edge := range graph {
			edges[rca.EdgeName(edge.Client, edge.Server)] = edge
			names[edge.Client], names[edge.Server] = true, true
			if edge.ConnectionType == "database" || edge.ConnectionType == "messaging_system" {
				datastores[edge.Server] = true
			}
		}
	}
	for i := range queries {
		q := &queries[i]
		step := q.step
		byID[q.id], series[q.id] = q, rcaObjectSeries{}
		if q.id == "scopes" {
			continue
		}
		if q.id == "requests" {
			body.RequestsComplete = q.queried && !q.incompleteFor(alert) && (alert != "" || len(q.trimmed) == 0)
		}
		for _, stream := range q.matrix {
			name := rcaMetricObject(stream.Metric)
			client, server := string(stream.Metric["client"]), string(stream.Metric["server"])
			// Tempo stands in a client named "user" (virtual_node="client") for requests that enter
			// the system from outside: it is no object of the system and has nothing to measure.
			if stream.Metric["virtual_node"] == "client" {
				continue
			}
			if client != "" && server != "" {
				edge := edges[name]
				edge.Client, edge.Server = client, server
				if connection := string(stream.Metric["connection_type"]); connection != "" {
					edge.ConnectionType = connection
					if connection == "database" || connection == "messaging_system" {
						datastores[server] = true
					}
				}
				edges[name] = edge
				names[client], names[server] = true, true
			} else if server != "" {
				names[name] = true
			} else if stream.Metric["service"] != "" || stream.Metric["service_name"] != "" {
				names[name] = true
				if (q.id == "requests" || q.id == "failures" || q.id == "p99") && rcaHasFault(rcaGrid(stream, span, step), fault) {
					own[name] = true
				}
			}
			if name == "" {
				continue
			}
			grid := rcaGrid(stream, span, step)
			// Only rate-based observations carry smoothing lag; raw gauges have no rate window.
			if strings.Contains(q.query, "rate(") {
				grid.RateWindow = time.Duration(q.rateWindowSeconds) * time.Second
			}
			if previous, ok := series[q.id][name]; ok && (q.id == "edge_requests" || q.id == "edge_failures") {
				for j, value := range grid.Values {
					if rcaFinite(value) {
						if !rcaFinite(previous.Values[j]) {
							previous.Values[j] = value
						} else {
							previous.Values[j] += value
						}
					}
				}
				grid = previous
			}
			series[q.id][name] = grid
		}
	}
	allEdges := make([]RCAEdge, 0, len(edges))
	for _, edge := range edges {
		allEdges = append(allEdges, edge)
	}
	sort.Slice(allEdges, func(i, j int) bool {
		return rca.EdgeName(allEdges[i].Client, allEdges[i].Server) < rca.EdgeName(allEdges[j].Client, allEdges[j].Server)
	})
	inScope := names
	if alert != "" {
		down, up := RCAClosure(alert, allEdges, false), RCAClosure(alert, allEdges, true)
		inScope = map[string]bool{}
		for name := range down {
			inScope[name] = true
		}
		for name := range up {
			inScope[name] = true
		}
	}
	if q := byID["scopes"]; q != nil && q.queried && q.err == nil {
		body.Ambiguous = rcaScopeConflicts(rcaMetricScopes(*q, inScope))
	}
	options := func(kind rca.MetricKind) rca.OnsetOptions {
		opt := anomaly.OnsetOptions(kind)
		opt.FaultStart, opt.FaultEnd = fault.start, fault.end
		return opt
	}
	metric := func(name, id, title string, kind rca.MetricKind) RCAMetric {
		q := byID[id]
		s := series[id][name]
		expr := q.queryFor(name)
		if q.err != nil {
			return rcaMissingMetric(title, kind, expr, m.upstream(prometheusSource, q.err).Error())
		}
		if kind == rca.MetricLatency {
			if q.query == "" {
				return rcaMissingMetric(title, kind, "", "数据源未提供该延迟直方图")
			}
			requestID, labels := "requests", cmp.Or(q.spanServiceLabel, "service")
			switch id {
			case "client_p99", "server_p99":
				requestID, labels = "edge_requests", "client, server"
			case "incoming_p99":
				requestID, labels = "incoming_requests", "server"
			}
			requests := byID[requestID]
			if requests.altOnly[name] {
				labels = q.alt.spanServiceLabel
				expr = q.alt.query
			}
			rateWindowSeconds := q.rateWindowSeconds
			labels = strings.Join(append([]string{labels}, q.scopeLabels...), ", ")
			query := rcaLatencyQuery(expr, requests.queryFor(name), labels, rateWindowSeconds)
			if requests.err != nil {
				return rcaMissingMetric(title, kind, query, "无法核实延迟的请求量："+m.upstream(prometheusSource, requests.err).Error())
			}
			if q.incompleteFor(name) || requests.incompleteFor(name) || requests.altOnly[name] != q.altOnly[name] {
				return rcaMissingMetric(title, kind, query, "延迟或请求量查询不完整，无法核实 P99 的采样量")
			}
			if len(s.Values) == 0 || !rcaHasFault(series[requestID][name], fault) {
				return rcaMissingMetric(title, kind, query, "故障窗内没有延迟数据或同窗请求量")
			}
			onset := rcaLatencyOnset(s, series[requestID][name], rateWindowSeconds, fault, options(kind))
			return RCAMetric{Metric: title, Kind: kind, Query: query, Onset: rcaWireOnset(onset)}
		}
		if !rcaHasFault(s, fault) {
			return rcaMissingMetric(title, kind, expr, "故障窗内没有可用的指标数据")
		}
		return RCAMetric{Metric: title, Kind: kind, Query: expr, Onset: rcaWireOnset(rca.DetectOnset(kind, s, options(kind)))}
	}
	errorMetric := func(name, totalID, failedID string) RCAMetric {
		total, failed := byID[totalID], byID[failedID]
		step := total.step
		failedExpr := failed.queryFor(name)
		if total.altOnly[name] {
			failedExpr = failed.alt.query
		}
		query := "(" + failedExpr + ") / (" + total.queryFor(name) + ")"
		denominator := series[totalID][name]
		for _, q := range []*rcaMetricQuery{total, failed} {
			if q.err != nil {
				return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, m.upstream(prometheusSource, q.err).Error())
			}
			if q.incompleteFor(name) {
				return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, "请求量或错误量查询不完整，错误率未知")
			}
		}
		if total.altOnly[name] && (!failed.alt.queried || failed.alt.err != nil || failed.alt.upstream) {
			return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, "备用 Span 方言的错误量查询不完整，错误率未知")
		}
		if !rcaHasFault(denominator, fault) {
			return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, "错误率的分子或分母未能取得")
		}
		numerator, ok := series[failedID][name]
		if !ok {
			numerator = rcaGrid(nil, span, step)
		}
		// rate() is converted to the counts of one grid step before the interval estimate.
		numerator.Values = append([]float64(nil), numerator.Values...)
		denominator.Values = append([]float64(nil), denominator.Values...)
		for i := range denominator.Values {
			denominator.Values[i] *= float64(step)
			numerator.Values[i] *= float64(step)
		}
		onset := rca.DetectErrorRateOnset(numerator, denominator, options(rca.MetricErrorRate))
		row := RCAMetric{Metric: "error_rate", Kind: rca.MetricErrorRate, Query: query, Onset: rcaWireOnset(onset)}
		if rcaFinite(onset.Baseline) && (onset.Status == rca.StatusNormal || onset.Status == rca.StatusAnomalous) {
			extra := 0.0
			for i, count := range denominator.Values {
				at := denominator.At(i)
				if !rcaFinite(count) || count <= 0 || at.Before(fault.start) || !at.Before(fault.end) {
					continue
				}
				failures := numerator.Values[i]
				if !rcaFinite(failures) {
					failures = 0
				}
				// Preserve the synchronous request count; separate peaks would overstate added failures.
				extra = max(extra, (min(max(failures, 0), count)-onset.Baseline*count)/float64(step))
			}
			row.ExtraFailures = &extra
		}
		return row
	}
	hosts := map[string]bool{}
	for _, stream := range byID["hosts"].matrix {
		name, host := string(stream.Metric["service"]), string(stream.Metric["host_name"])
		if inScope[name] && host != "" && rcaHasFault(rcaGrid(stream, span, byID["hosts"].step), fault) {
			body.Hosts[name] = append(body.Hosts[name], host)
			hosts[host] = true
		}
	}
	for name := range body.Hosts {
		sort.Strings(body.Hosts[name])
	}
	if alert == "" {
		for _, id := range rcaHostResourceIDs {
			for host := range series[id] {
				hosts[host] = true
			}
		}
	}
	if len(body.Hosts) == 0 {
		body.Missing = append(body.Missing, "服务与主机的 host_name 对应数据缺失，无法把主机资源归到服务")
	}
	for _, name := range rcaNames(inScope) {
		kind := rca.KindService
		if datastores[name] {
			kind = rca.KindDatastore
		}
		requests, failures, latency := "requests", "failures", "p99"
		if kind == rca.KindDatastore || !own[name] {
			requests, failures, latency = "incoming_requests", "incoming_failures", "incoming_p99"
		}
		object := RCAObject{Name: name, Kind: kind, Hosts: append([]string(nil), body.Hosts[name]...), Metrics: []RCAMetric{
			metric(name, requests, "rps", rca.MetricTraffic), errorMetric(name, requests, failures), metric(name, latency, "p99", rca.MetricLatency)}, Changes: []rca.Change{}}
		if requests == "incoming_requests" {
			for i := range object.Metrics {
				object.Metrics[i].Source = "callers"
			}
		}
		if kind == rca.KindService && !own[name] {
			object.Missing = []string{"metrics", "traces"}
		}
		if kind == rca.KindService {
			// Only own span request samples establish history; caller observations cannot prove it.
			history := series["requests"][name]
			for i, value := range history.Values {
				if history.At(i).Before(fault.start) && rcaFinite(value) {
					object.HistoryCovered += history.Step
				}
			}
		}
		if kind == rca.KindService && own[name] {
			object.Changes = rcaInstanceChanges(name, byID["instances"], span, fault, byID["instances"].step)
		}
		body.Services = append(body.Services, object)
	}
	for _, edge := range allEdges {
		if !inScope[edge.Client] || !inScope[edge.Server] {
			continue
		}
		name := rca.EdgeName(edge.Client, edge.Server)
		edge.Metrics = []RCAMetric{metric(name, "edge_requests", "rps", rca.MetricTraffic), errorMetric(name, "edge_requests", "edge_failures"),
			metric(name, "client_p99", "client_p99", rca.MetricLatency), metric(name, "server_p99", "server_p99", rca.MetricLatency)}
		body.Edges = append(body.Edges, edge)
	}
	resource := func(name, numeratorID, denominatorID, title string) RCAMetric {
		if denominatorID == "" {
			return metric(name, numeratorID, title, rca.MetricSaturation)
		}
		a, b := byID[numeratorID], byID[denominatorID]
		if a == nil {
			return rcaMissingMetric(title, rca.MetricSaturation, "", hostMissing)
		}
		query := "(" + a.query + ") / (" + b.query + ")"
		s := rcaRatio(series[numeratorID][name], series[denominatorID][name])
		for _, q := range []*rcaMetricQuery{a, b} {
			if q.err != nil {
				return rcaMissingMetric(title, rca.MetricSaturation, query, m.upstream(prometheusSource, q.err).Error())
			}
		}
		if !rcaHasFault(s, fault) {
			return rcaMissingMetric(title, rca.MetricSaturation, query, "没有这类资源的用量或上限数据")
		}
		return RCAMetric{Metric: title, Kind: rca.MetricSaturation, Query: query, Onset: rcaWireOnset(rca.DetectOnset(rca.MetricSaturation, s, options(rca.MetricSaturation)))}
	}
	for _, host := range rcaNames(hosts) {
		object := RCAObject{Name: host, Kind: rca.KindHost, Metrics: []RCAMetric{
			resource(host, "cpu_used", "cpu_total", "cpu_usage"), resource(host, "memory_used", "memory_total", "memory_usage"),
			resource(host, "filesystem_used", "filesystem_total", "filesystem_usage")}, Changes: []rca.Change{}}
		for _, row := range object.Metrics {
			if change := rcaSaturationChange(row, true, fault); change != nil {
				object.Changes = append(object.Changes, *change)
			}
		}
		body.Resources = append(body.Resources, object)
	}
	for i := range body.Services {
		object := &body.Services[i]
		if object.Kind == rca.KindDatastore || !own[object.Name] {
			continue
		}
		rows := []RCAMetric{resource(object.Name, "connections_used", "connections_max", "db_connections"), resource(object.Name, "process_memory", "", "process_memory")}
		body.Resources = append(body.Resources, RCAObject{Name: object.Name, Kind: object.Kind, Hosts: object.Hosts, Metrics: rows, Changes: []rca.Change{}})
		for _, row := range rows {
			if change := rcaSaturationChange(row, row.Metric == "db_connections", fault); change != nil {
				object.Changes = append(object.Changes, *change)
			}
		}
	}
	loc := m.loc
	if loc == nil {
		loc = time.UTC
	}
	rcaTrafficChanges(body, timeRange{start: fault.start.In(loc), end: fault.end.In(loc)})
	affected := map[string]bool{}
	for _, object := range append(append([]RCAObject(nil), body.Services...), body.Resources...) {
		for _, row := range object.Metrics {
			if row.Onset.Status == rca.StatusAnomalous {
				affected[object.Name] = true
				for _, host := range body.Hosts[object.Name] {
					affected[host] = true
				}
			}
		}
	}
	for _, edge := range body.Edges {
		for _, row := range edge.Metrics {
			if row.Onset.Status == rca.StatusAnomalous {
				affected[edge.Client], affected[edge.Server] = true, true
			}
		}
	}
	for name := range affected {
		for _, host := range body.Hosts[name] {
			affected[host] = true
		}
	}
	for service, serviceHosts := range body.Hosts {
		for _, host := range serviceHosts {
			if affected[host] {
				affected[service] = true
			}
		}
	}
	body.Affected = rcaNames(affected)
	body.Missing = append(body.Missing, "没有统一的发布、配置变更与重启记录；实例首次出现仅是取数窗内的观测")
}

// rcaTrafficChanges keeps transferred load on the capacity bottleneck, using the same rule as candidate ranking.
func rcaTrafficChanges(body *RCAAnomaliesResponse, fault timeRange) {
	byName := map[string]rca.ObjectSignals{}
	var names []string
	for _, group := range [][]RCAObject{body.Services, body.Resources} {
		for _, object := range group {
			signals, exists := byName[object.Name]
			if !exists {
				signals = rca.ObjectSignals{Name: object.Name, Kind: object.Kind, Hosts: object.Hosts, Missing: object.Missing}
				names = append(names, object.Name)
			}
			signals.Changes = append(signals.Changes, object.Changes...)
			for _, row := range object.Metrics {
				signals.Onsets = append(signals.Onsets, rca.MetricOnset{Metric: row.Metric, Kind: row.Kind, Source: row.Source,
					Onset: row.Onset.Value(), Query: row.Query, ExtraFailures: row.ExtraFailures})
			}
			byName[object.Name] = signals
		}
	}
	objects := make([]rca.ObjectSignals, 0, len(names))
	for _, name := range names {
		objects = append(objects, byName[name])
	}
	edges := make([]rca.CallEdge, 0, len(body.Edges))
	for _, row := range body.Edges {
		edge := rca.CallEdge{Client: row.Client, Server: row.Server}
		for _, metric := range row.Metrics {
			edge.Onsets = append(edge.Onsets, rca.MetricOnset{Metric: metric.Metric, Kind: metric.Kind, Source: metric.Source,
				Onset: metric.Onset.Value(), Query: metric.Query, ExtraFailures: metric.ExtraFailures})
		}
		edges = append(edges, edge)
	}
	traffic := rca.TrafficChanges(objects, edges, rca.Window{Start: fault.start, End: fault.end})
	for _, group := range [][]RCAObject{body.Services, body.Resources} {
		for i := range group {
			object := &group[i]
			object.Changes = append(object.Changes, traffic[object.Name]...)
		}
	}
}

func rcaSaturationChange(row RCAMetric, bounded bool, fault timeRange) *rca.Change {
	o := row.Onset
	if o.Status != rca.StatusAnomalous || o.Direction != "up" ||
		o.Shape != rca.ShapeStep && o.Shape != rca.ShapeRamp && o.Shape != rca.ShapeRecovered ||
		o.Shape == rca.ShapeRecovered && (o.RecoveredAt.IsZero() || !o.RecoveredAt.After(fault.start)) {
		return nil
	}
	if !bounded || o.Peak == nil || o.Baseline == nil || *o.Peak < rcaSaturationMinShare {
		return nil
	}
	detail := "资源用量异常上升"
	detail += fmt.Sprintf("（基线 %.3g，峰值 %.3g）", *o.Baseline, *o.Peak)
	detail += fmt.Sprintf("，峰值占上限 %.1f%%", *o.Peak*100)
	return &rca.Change{Kind: rca.ChangeSaturation, What: row.Metric, At: rca.Window{Start: o.Start, End: o.End}, Detail: detail, Query: row.Query,
		DetailMessages: []rca.Message{{Code: "change_saturation", Params: rca.Params{
			"baseline": rca.EvidenceNumber(*o.Baseline, 'g', 3), "peak": rca.EvidenceNumber(*o.Peak, 'g', 3), "percent": rca.EvidenceNumber(*o.Peak*100, 'f', 1),
		}}},
	}
}

// Rolling deployments and restarts often precede an alert; old instances disappearing in the same lookback suggest replacement rather than expansion.
func rcaInstanceChanges(name string, query *rcaMetricQuery, span, fault timeRange, step int) []rca.Change {
	changes := []rca.Change{}
	previous, fresh := []time.Time{}, []string{}
	lookback := fault.start.Add(-anomaly.OnsetOptions(rca.MetricLatency).Backtrack)
	var first, latest time.Time
	for _, stream := range query.matrix {
		if string(stream.Metric["service"]) != name {
			continue
		}
		id := string(stream.Metric["service_instance_id"])
		if id == "" {
			continue
		}
		grid := rcaGrid(stream, span, step)
		var at, last time.Time
		for i, value := range grid.Values {
			if rcaFinite(value) {
				if at.IsZero() {
					at = grid.At(i)
				}
				if grid.At(i).Before(fault.end) {
					last = grid.At(i)
				}
			}
		}
		if at.IsZero() {
			continue
		}
		if at.Before(lookback) {
			previous = append(previous, last)
		} else if at.Before(fault.end) {
			fresh = append(fresh, id)
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if last.After(latest) {
				latest = last
			}
		}
	}
	sort.Strings(fresh)
	if len(previous) > 0 && len(fresh) > 0 {
		retired := 0
		for _, last := range previous {
			if !last.Before(lookback) && last.Before(latest) {
				retired++
			}
		}
		msg := rca.Message{Code: "change_expanded", Params: rca.Params{"previous": len(previous), "fresh": len(fresh)}}
		detail := fmt.Sprintf("回溯期前有 %d 个实例，回溯期及故障窗内首次观测到 %d 个新实例", len(previous), len(fresh))
		if retired > 0 {
			msg.Code = "change_replaced"
			msg.Params["retired"] = retired
			detail += fmt.Sprintf("，其中 %d 个旧实例停止上报，可能是实例更替", retired)
		} else {
			detail += "；旧实例未见同期消失，可能是扩容"
		}
		changes = append(changes, rca.Change{Kind: rca.ChangeInstances, What: strings.Join(fresh, "、"),
			At:     rca.Window{Start: first.Add(-time.Duration(step) * time.Second), End: first},
			Detail: detail, DetailMessages: []rca.Message{msg}, Query: query.queryFor(name)})
	}
	return changes
}
