package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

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

// The namespace belongs to the alert service. The environment covers its whole graph.
func rcaRequestedScope(params url.Values) RCAScope {
	want := RCAScope{Environment: strings.TrimSpace(params.Get("environment"))}
	if params.Get("service") != "" {
		want.Namespace = strings.TrimSpace(params.Get("namespace"))
	}
	return want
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

	Ambiguous       []RCAScopeConflict `json:"ambiguous,omitempty"`
	Scoped          *RCAScope          `json:"scoped,omitempty"`
	RequestedScope  *RCAScope          `json:"requested_scope,omitempty"`
	ScopeUnverified bool               `json:"scope_unverified,omitempty"`
	ScopeExcluded   bool               `json:"scope_excluded,omitempty"`
	Resolved        []RCAScopeConflict `json:"resolved,omitempty"`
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

func (d *dialectCatalog) rcaQueries(scrapes map[string]int, host *Dialect, trace traceMetrics, focus []string, want RCAScope) []rcaMetricQuery {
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
			dimensions := scopeLabels
			if strings.HasPrefix(id, "incoming_") && endpoint.prefix == "client_" {
				// Split incoming histograms only when filtering callers by environment.
				// Otherwise Prometheus must compute one P99 across all callers.
				if want.Environment == "" {
					continue
				}
				dimensions = scope.Environment.Labels
			}
			for _, label := range dimensions {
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

func (m *Module) readRCAMetrics(ctx context.Context, prom v1.API, queries []rcaMetricQuery, span timeRange, identities bool) {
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

func (m *Module) mergeRCAAlternate(budget *RCABudget, q *rcaMetricQuery, primaryRequests model.Matrix) {
	if q.alt == nil || !q.alt.queried {
		return
	}
	alt := q.alt
	for _, warning := range alt.warnings {
		budget.Incomplete = append(budget.Incomplete, q.id+"（备用 Span 方言）："+warning)
	}
	if alt.err != nil {
		budget.Incomplete = append(budget.Incomplete, q.id+"（备用 Span 方言）："+m.upstream(prometheusSource, alt.err).Error())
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
	params := r.URL.Query()
	alert := params.Get("service")
	filter := rcaScopeFilter{alert: alert, want: rcaRequestedScope(params)}
	queries := directory.rcaQueries(scrapes, host, trace.traceMetrics, nil, filter.want)
	var alternates []rcaMetricQuery
	if trace.alt != nil {
		alternates = directory.rcaQueries(scrapes, nil, *trace.alt, nil, filter.want)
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
	m.readRCAMetrics(ctx, prom, queries, span, true)
	for i := range queries {
		q := &queries[i]
		if q.id == "scopes" {
			m.mergeRCAAlternate(&body.Budget, q, nil)
			if filter.want != (RCAScope{}) && q.queried && q.err == nil {
				scopes := rcaMetricScopes(*q, nil)
				body.Scoped = filter.observe(scopes)
				body.ScopeExcluded = slices.ContainsFunc(scopes[alert], func(s RCAScope) bool { return !filter.matches(alert, s) })
				body.Resolved = rcaScopeConflicts(scopes)
			}
		}
	}
	if filter.want != (RCAScope{}) {
		body.RequestedScope = &filter.want
		body.ScopeUnverified = body.Scoped == nil || *body.Scoped != filter.want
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
		focused := directory.rcaQueries(scrapes, host, trace.traceMetrics, focus, filter.want)
		var altFocused []rcaMetricQuery
		if trace.alt != nil {
			altFocused = directory.rcaQueries(scrapes, nil, *trace.alt, focus, filter.want)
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
	m.readRCAMetrics(ctx, prom, queries, span, false)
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
			m.mergeRCAAlternate(&body.Budget, q, primaryRequests)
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
	if filter.want.Environment != "" && !body.ScopeUnverified {
		for _, obj := range body.Services {
			if obj.Kind == rca.KindService && !slices.Contains(obj.Missing, "metrics") && filter.known[obj.Name].Environment == "" {
				body.ScopeUnverified = true
				break
			}
		}
	}
	if body.ScopeUnverified {
		body.Budget.Incomplete = append(body.Budget.Incomplete, "指标未能确认请求的作用域，已排除标签明确冲突的序列")
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}
