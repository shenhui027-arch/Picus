package telemetry

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/rca"
)

// Thresholds of the service health verdict.
const (
	errorRateDegraded   = 0.01 // at or above: degraded
	p99DegradedSecs     = 2.0  // require matching operation traffic before degrading
	slowOperationMinRPS = 0.1  // exclusive lower bound for the service health verdict
	rateWindow          = 5 * time.Minute
	// knownLookback is the least span-metrics history a service is remembered over: a traced service
	// without requests in the selected range is listed as idle instead of falling back to a component.
	knownLookback = 7 * 24 * time.Hour
	// traceStaleAfter: the generator writes every few seconds, so a newest sample older than this
	// means it stopped writing rather than lagging behind.
	traceStaleAfter = 120 * time.Second

	demoEnvironment = "demo"
	demoSelector    = `{deployment_environment="demo"}`
)

const (
	statusOK       = "ok"
	statusDegraded = "degraded"
	statusDown     = "down"
	statusIdle     = "idle"
	statusUnknown  = "unknown"
	statusUntraced = "untraced"
)

// outboundOnly marks, in the discovery query, a service seen in the range only through the calls it makes.
const outboundOnly = 0.5

// Both discovery selectors use the same set of inbound span kinds.
const traceInboundValues = `"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER|SERVER|CONSUMER|Server|Consumer|server|consumer"`
const traceInboundKinds = "span_kind=~" + traceInboundValues

// traceStaleness returns the warning when span metrics stop arriving, or an empty cause when they
// are fresh. It looks at the newest sample's timestamp, not at whether rates are 0: Tempo's
// generator keeps re-writing a series with its last value for about 15 minutes after its spans
// stop, so a flat counter while samples keep arriving is a genuinely idle service. last is nil when the instant
// query saw no sample within Prometheus' 5-minute lookback.
func traceStaleness(last *time.Time, end time.Time) cause {
	if last == nil {
		return cause{Code: "trace_metrics_stale", Params: map[string]any{"minutes": int(rateWindow.Minutes()), "over": true}}
	}
	age := end.Sub(*last)
	if age <= traceStaleAfter {
		return cause{}
	}
	return cause{Code: "trace_metrics_stale", Params: map[string]any{"minutes": int(age / time.Minute)}}
}

// cause carries the code and values behind a service or component status or a page warning.
type cause struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

var (
	stale                = cause{Code: "metrics_stale"}
	errorRateUnavailable = cause{Code: "error_rate_unavailable"}
)

func errorRateCause(ratio float64) cause {
	return cause{Code: "error_rate", Params: map[string]any{"percent": fmt.Sprintf("%.1f", ratio*100)}}
}

// ownStatus is the verdict from a service's own metrics alone. errorRate and p99 are nil when undefined.
func ownStatus(rps float64, errorRate, p99, slowRPS *float64) (status string, reason cause) {
	switch {
	case rps <= 0:
		return statusIdle, cause{Code: "no_requests", Params: map[string]any{"minutes": int(rateWindow.Minutes())}}
	// Service health and RCA share the same error-rate failure threshold.
	case errorRate != nil && *errorRate >= rca.UnhealthyErrorRate:
		return statusDown, errorRateCause(*errorRate)
	case errorRate != nil && *errorRate >= errorRateDegraded:
		return statusDegraded, errorRateCause(*errorRate)
	case p99 != nil && *p99 >= p99DegradedSecs:
		params := map[string]any{"seconds": fmt.Sprintf("%.1f", *p99)}
		if slowRPS == nil || *slowRPS <= slowOperationMinRPS {
			return statusUnknown, cause{Code: "slow_p99_unconfirmed", Params: params}
		}
		return statusDegraded, cause{Code: "slow_p99", Params: params}
	}
	return statusOK, cause{}
}

// withDownstream uses a callee's own verdict as evidence of degradation, even if the caller's
// error rate is missing. A failure is not passed on hop after hop.
func withDownstream(status string, reason cause, deps []dependency) (string, cause) {
	if status != statusOK && reason.Code != "error_rate_missing" && reason.Code != errorRateUnavailable.Code && reason.Code != "slow_p99_unconfirmed" {
		return status, reason
	}
	var down []string
	for _, dep := range deps {
		if dep.Status == statusDown {
			down = append(down, dep.Name)
		}
	}
	if len(down) == 0 {
		return status, reason
	}
	return statusDegraded, cause{Code: "downstream_down", Params: map[string]any{"names": down}}
}

// edgeStatus judges a call edge to a callee that is not a service of its own (a database, say) by
// its failure ratio. An edge without requests says nothing about the callee, so it is unknown.
func edgeStatus(total, failed float64) string {
	if total <= 0 {
		return statusUnknown
	}
	switch rate := failed / total; {
	// Call edges use the same failure threshold as services and RCA.
	case rate >= rca.UnhealthyErrorRate:
		return statusDown
	case rate >= errorRateDegraded:
		return statusDegraded
	}
	return statusOK
}

type dependency struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Environment string `json:"environment"`
	Status      string `json:"status"`
}

type serviceItem struct {
	NodeID         int64             `json:"node_id,omitempty"`
	Name           string            `json:"name"`
	Namespace      string            `json:"namespace"`
	Environment    string            `json:"environment"`
	Source         string            `json:"source"`
	TraceMetrics   map[string]string `json:"trace_metrics,omitempty"`
	Status         string            `json:"status"`
	ReasonCode     string            `json:"reason_code,omitempty"`
	ReasonParams   map[string]any    `json:"reason_params,omitempty"`
	RPS            *float64          `json:"rps"`
	ErrorRate      *float64          `json:"error_rate"`
	P99Seconds     *float64          `json:"p99_seconds"`
	Instances      *int              `json:"instances"`
	Trend          []point           `json:"trend"`
	Dependencies   []dependency      `json:"dependencies"`
	LastSampleAt   *time.Time        `json:"last_inbound_sample,omitempty"`
	historicalOnly bool
}

// because records why the item has its status.
func (item *serviceItem) because(reason cause) {
	item.ReasonCode, item.ReasonParams = reason.Code, reason.Params
}

// clearStaleMetrics removes evidence that depends on stale trace metrics.
func clearStaleMetrics(item *serviceItem) {
	item.RPS, item.ErrorRate, item.P99Seconds, item.Instances = nil, nil, nil, nil
	for i := range item.Dependencies {
		item.Dependencies[i].Status = statusUnknown
	}
}

type serviceIdentity struct{ namespace, environment, name string }

type edge struct{ client, server serviceIdentity }

// Liveness records confirmed downtime from topology. An absent entry means there is no such evidence.
type Liveness struct{ DownSince time.Time }

// UseLiveness wires the topology's read-only liveness lookup before serving requests.
func (m *Module) UseLiveness(lookup func(context.Context, []ServiceID) map[ServiceID]Liveness) {
	m.liveness = lookup
}

// UseServiceNodes wires the optional topology links for the signed-in console.
func (m *Module) UseServiceNodes(lookup func(context.Context) (map[ServiceID]int64, error)) {
	m.serviceNodes = lookup
}

// fetched holds everything one /services request reads from the stores.
type fetched struct {
	timing               serviceLoadTiming
	end                  time.Time
	trace                traceMetricSet
	all                  model.Vector                // by service identity: 1 in range, 0 only in the extended lookback
	lastSample           map[serviceIdentity]float64 // newest sample per identity, within the lookback
	rps                  map[serviceIdentity]float64
	errorRate            map[serviceIdentity]float64
	p99                  map[serviceIdentity]float64
	slowOperationRPS     map[serviceIdentity]float64
	instances            map[serviceIdentity]float64
	errorTrend           map[serviceIdentity][]point
	edgeTotal            map[edge]float64
	edgeFailed           map[edge]float64
	up                   map[string][]instanceUp // scrape targets per job
	sockets              []HostSockets
	socketsErr           error // non-nil: the port and process checks are unknown
	logNames             []string
	lokiErr              error
	demoNames            map[string]bool
	demoErr              error
	logServiceLabel      string
	streams              []map[string]string // label sets of the log streams with a service label
	streamsErr           error
	liveness             map[ServiceID]Liveness
	historyErr           error // services seen only before the window could not be read
	traceProbeErr        error
	errorRateUnavailable bool
	slowRatesUnavailable bool
	trendUnavailable     bool
}

func (m *Module) services(w http.ResponseWriter, r *http.Request, user auth.User) {
	query := r.URL.Query()
	params, err := parseServicePage(query)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	tr, err := m.parseRange(r)
	var prom v1.API
	var base config.Component
	if err == nil {
		prom, base, err = m.promAPI()
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	start := time.Now()
	var read serviceRead
	token := query.Get("snapshot")
	var nodes chan map[ServiceID]int64
	if params.enabled && !params.includeNames && query.Get("include_nodes") == "1" && m.serviceNodes != nil && httpapi.HasUser(ctx) {
		nodes = make(chan map[ServiceID]int64, 1)
		go func() {
			ids, err := m.serviceNodes(ctx)
			if err == nil {
				nodes <- ids
			}
		}()
	}
	if token != "" {
		if !params.enabled || query.Get("end") == "" {
			m.fail(w, r, prometheusSource, badRequest("telemetry.invalid_page", "固定数据需要分页参数和截止时间"))
			return
		}
		scope := m.pinScope(base, tr, user.ID)
		if token == "create" {
			read, err = m.cachedServiceSnapshot(ctx, prom, base, tr, true)
			if err == nil && scope == m.pinScope(base, tr, user.ID) {
				token = m.serviceSnapshots.pin(scope, read.snapshot)
			} else {
				read.snapshot = nil
			}
		} else {
			read.snapshot = m.serviceSnapshots.pinnedSnapshot(scope, token)
		}
		if err == nil && read.snapshot == nil {
			httpapi.WriteErrorCode(w, http.StatusGone, "telemetry.snapshot_expired", "固定数据已失效，请刷新服务列表")
			return
		}
	} else {
		read, err = m.cachedServiceSnapshot(ctx, prom, base, tr, !params.enabled)
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	// Snapshot wait includes the load stages below. Store reads run concurrently.
	var timings []string
	record := func(name string, d time.Duration) {
		timings = append(timings, fmt.Sprintf("%s;dur=%.3f", name, float64(d)/float64(time.Millisecond)))
	}
	record("snapshot", time.Since(start))
	if load := read.timing; load != nil {
		record("fetch", load.fetch)
		record("prom_probe", load.probe)
		record("prom_discovery", load.discovery)
		if tr.seconds() < historySeconds {
			record("prom_history_edges", load.historyEdges)
		}
		if tr.seconds() < historyMiddleSeconds {
			record("history_middle", load.historyMiddle)
		}
		record("loki", load.logs)
		record("assemble", load.assemble)
	}
	snapshot := read.snapshot
	body := list(snapshot.items)
	warnings := snapshot.warnings
	if params.enabled {
		start = time.Now()
		page := params.apply(body, snapshot.items)
		record("page", time.Since(start))
		if token != "" {
			body["snapshot"] = token
		} else if len(page) > 0 {
			start = time.Now()
			elapsed, ok := m.pageTrends(ctx, prom, tr, snapshot, page)
			if elapsed != nil {
				record("prom_trends", *elapsed)
			}
			if !ok {
				warnings = append(slices.Clip(warnings), cause{Code: "error_trend_unavailable"})
			}
			record("page_trends", time.Since(start))
		}
		select {
		case ids := <-nodes:
			for i := range page {
				item := &page[i]
				item.NodeID = ids[ServiceID{Name: item.Name, Namespace: item.Namespace, Environment: item.Environment}]
			}
			body["nodes_resolved"] = true
		default:
		}
	}
	if params.includeNames {
		body["service_names"] = serviceLabels(snapshot.items, func(item serviceItem) string { return item.Name })
	}
	body["components"] = snapshot.components
	body["component_counts"] = countComponents(snapshot.components)
	body["window_seconds"] = int(rateWindow.Seconds())
	body["trend_window"] = map[string]any{
		"start_ms":     tr.start.UnixMilli(),
		"end_ms":       tr.end.UnixMilli(),
		"step_seconds": serviceTrendStep(tr),
	}
	body["trace_metrics"] = snapshot.trace.labelsAndMetrics()
	body["requests_query"] = snapshot.trace.requestsQuery(promDuration(int(rateWindow.Seconds())))
	body["warnings"] = warnings
	w.Header().Set("Server-Timing", strings.Join(timings, ", "))
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) serviceVector(ctx context.Context, prom v1.API, query string, end time.Time) (model.Vector, error) {
	vector, warnings, err := m.instantVector(ctx, prom, query, end)
	if err == nil && len(warnings) > 0 {
		return nil, &statusError{http.StatusBadGateway, "Prometheus returned a partial service metrics response"}
	}
	return vector, err
}

func (m *Module) selectSpanServices(ctx context.Context, prom v1.API, end time.Time, dialects *traceMetricSet, query func(traceMetrics) string) (model.Vector, error) {
	reads, readCtx := errgroup.WithContext(ctx)
	var primary, other model.Vector
	reads.Go(func() error {
		var err error
		primary, err = m.serviceVector(readCtx, prom, query(dialects.traceMetrics), end)
		return err
	})
	reads.Go(func() error {
		var err error
		other, err = m.serviceVector(readCtx, prom, query(*dialects.alt), end)
		return err
	})
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	dialects.selectServices(primary, other)
	return dialects.mergeServiceVectors(primary, other), nil
}

// fetchServices reads the stores and the evidence used to classify components.
func (m *Module) fetchServices(requestCtx context.Context, prom v1.API, base config.Component, tr timeRange, fullTrends bool) (*fetched, error) {
	data := &fetched{end: tr.end, socketsErr: errNoSockets}
	group, ctx := errgroup.WithContext(requestCtx)

	readVector := func(ctx context.Context, query string) (model.Vector, error) {
		return m.serviceVector(ctx, prom, query, tr.end)
	}
	instant := func(query string, handle func(model.Vector)) {
		group.Go(func() error {
			vector, err := readVector(ctx, query)
			if err == nil {
				handle(vector)
			}
			return err
		})
	}
	// Sockets and stream labels are optional evidence for component roles and liveness.
	group.Go(func() error {
		data.sockets, data.socketsErr = m.readSockets(ctx)
		return nil
	})
	group.Go(func() error {
		start := time.Now()
		data.logServiceLabel = m.lokiServiceLabel(ctx)
		var logs errgroup.Group
		logs.Go(func() error {
			data.streams, data.streamsErr = m.lokiStreams(ctx, tr, data.logServiceLabel)
			return nil
		})
		logs.Go(func() error {
			data.logNames, data.lokiErr = m.lokiLabelValues(ctx, data.logServiceLabel, tr, "")
			return nil
		})
		logs.Go(func() error {
			data.demoNames, data.demoErr = m.lokiDemoServices(ctx, tr, data.logServiceLabel)
			return nil
		})
		_ = logs.Wait()
		data.timing.logs = time.Since(start)
		return nil
	})
	// A target is down only when no replica reports a successful scrape.
	instant(`max by (job, instance, deployment_environment) (up)`, func(v model.Vector) {
		data.up = map[string][]instanceUp{}
		for _, s := range v {
			if job := string(s.Metric["job"]); job != "" && !math.IsNaN(float64(s.Value)) {
				data.up[job] = append(data.up[job], instanceUp{
					Instance: string(s.Metric["instance"]), Environment: string(s.Metric["deployment_environment"]), Up: float64(s.Value),
				})
			}
		}
	})

	probeStart := time.Now()
	dialects, probeErr := m.traceMetricProbeAt(ctx, prom, base, tr)
	data.timing.probe = time.Since(probeStart)
	trace := dialects.traceMetrics
	data.traceProbeErr = probeErr
	k := traceInboundKinds
	win := promDuration(int(rateWindow.Seconds()))
	seconds := tr.seconds()
	// Reuse the discovery rows in mixed stores. No additional probe or
	// serial dependency is needed when the store has only one dialect.
	var current model.Vector
	if dialects.alt != nil {
		start := time.Now()
		var err error
		current, err = m.selectSpanServices(ctx, prom, tr.end, &dialects, func(trace traceMetrics) string {
			return serviceDiscovery(trace, seconds)
		})
		if err != nil {
			group.Go(func() error { return err })
			return nil, group.Wait()
		}
		data.timing.discovery = time.Since(start)
	}
	data.trace = dialects

	// Both dialects must answer before a missing value can carry meaning.
	spanVector := func(ctx context.Context, query func(traceMetrics) string) (model.Vector, error) {
		vector, err := readVector(ctx, query(trace))
		if err != nil {
			return nil, err
		}
		if alt := dialects.alt; alt != nil {
			other, err := readVector(ctx, query(*alt))
			if err != nil {
				return nil, err
			}
			vector = dialects.mergeServiceVectors(vector, other)
		}
		return vector, nil
	}
	spanInstant := func(query func(traceMetrics) string, handle func(model.Vector)) {
		group.Go(func() error {
			vector, err := spanVector(ctx, query)
			if err == nil {
				handle(vector)
			}
			return err
		})
	}
	byService := func(into *map[serviceIdentity]float64) func(model.Vector) {
		return func(v model.Vector) {
			*into = make(map[serviceIdentity]float64, len(v))
			for _, s := range v {
				if id := trace.identity(s.Metric); id.name != "" && !math.IsNaN(float64(s.Value)) {
					(*into)[id] = float64(s.Value)
				}
			}
		}
	}
	byEdge := func(into *map[edge]float64) func(model.Vector) {
		return func(v model.Vector) {
			*into = make(map[edge]float64, len(v))
			for _, s := range v {
				if !math.IsNaN(float64(s.Value)) {
					client := serviceIdentity{string(s.Metric["client_service_namespace"]), string(s.Metric["client_deployment_environment"]), string(s.Metric["client"])}
					server := serviceIdentity{string(s.Metric["server_service_namespace"]), string(s.Metric["server_deployment_environment"]), string(s.Metric["server"])}
					(*into)[edge{client, server}] = float64(s.Value)
				}
			}
		}
	}
	discovered := func(v model.Vector) {
		data.all = v
		if m.liveness == nil || len(v) == 0 {
			return
		}
		keys := make([]ServiceID, 0, len(v))
		for _, sample := range v {
			id := trace.identity(sample.Metric)
			if id.name != "" {
				keys = append(keys, ServiceID{id.name, id.namespace, id.environment})
			}
		}
		if len(keys) > 0 {
			data.liveness = m.liveness(ctx, keys)
		}
	}
	group.Go(func() error {
		reads, readCtx := errgroup.WithContext(ctx)
		vector := current
		var edges, middle model.Vector
		var edgesErr, middleErr error
		if dialects.alt == nil {
			reads.Go(func() error {
				var err error
				start := time.Now()
				vector, err = readVector(readCtx, serviceDiscovery(trace, seconds))
				data.timing.discovery = time.Since(start)
				return err
			})
		}
		if seconds < historySeconds {
			reads.Go(func() error {
				start := time.Now()
				edges, edgesErr = spanVector(readCtx, func(trace traceMetrics) string { return serviceHistoryEdges(trace, seconds) })
				data.timing.historyEdges = time.Since(start)
				return nil
			})
		}
		if seconds < historyMiddleSeconds {
			reads.Go(func() error {
				start := time.Now()
				middle, middleErr = m.fixedServiceHistory(readCtx, prom, base, dialects, tr.end, probeErr == nil)
				data.timing.historyMiddle = time.Since(start)
				return nil
			})
		}
		if err := reads.Wait(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// A partial history could turn absent services into false negatives.
		if edgesErr != nil {
			data.historyErr = edgesErr
		} else if middleErr != nil {
			data.historyErr = middleErr
		} else if seconds < historySeconds {
			// Merge both current dialects first: old inbound spans must never hide a current caller.
			identity := func(s *model.Sample) serviceIdentity { return trace.identity(s.Metric) }
			if len(edges) > 0 {
				vector = mergeTraceRows(vector, edges, identity)
			}
			if len(middle) > 0 {
				vector = mergeTraceRows(vector, middle, identity)
			}
		}
		discovered(vector)
		return nil
	})
	spanInstant(func(trace traceMetrics) string {
		return fmt.Sprintf(`max by (%s) (timestamp(%s{%s}))`, trace.serviceDims(), trace.span.requests, k)
	}, byService(&data.lastSample))
	spanInstant(func(trace traceMetrics) string { return trace.serviceRate(k, win) }, byService(&data.rps))
	// Partial responses cannot establish that the only missing series are failure counters.
	group.Go(func() error {
		vector, err := spanVector(ctx, func(trace traceMetrics) string { return serviceErrorRate(trace, k, win) })
		data.errorRateUnavailable = err != nil
		if err == nil {
			byService(&data.errorRate)(vector)
		}
		return nil
	})
	group.Go(func() error {
		return data.readServiceLatency(dialects, win, func(query string) (model.Vector, error) {
			return readVector(ctx, query)
		})
	})
	spanInstant(func(trace traceMetrics) string {
		return fmt.Sprintf(`count by (%[1]s) (group by (%[1]s, service_instance_id) (last_over_time(%[2]s{%[3]s,service_instance_id!=""}[%[4]s])))`, trace.serviceDims(), trace.span.requests, k, win)
	}, byService(&data.instances))
	instant(fmt.Sprintf(`sum by (%s) (rate(%s[%s]))`, traceEdgeDims, trace.graph.requests, win), byEdge(&data.edgeTotal))
	instant(fmt.Sprintf(`sum by (%s) (rate(%s[%s]))`, traceEdgeDims, trace.graph.failed, win), byEdge(&data.edgeFailed))
	if fullTrends {
		group.Go(func() error {
			var err error
			data.errorTrend, err = m.serviceTrends(ctx, prom, tr, dialects, nil)
			data.trendUnavailable = err != nil
			return nil
		})
	}

	if err := group.Wait(); err != nil {
		return nil, err
	}
	return data, nil
}

// lokiDemoServices lists the services of the demo environment's log streams.
func (m *Module) lokiDemoServices(ctx context.Context, tr timeRange, serviceLabel string) (map[string]bool, error) {
	base, err := m.baseURL(lokiSource)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []string `json:"data"`
	}
	err = m.getJSON(ctx, base, "/loki/api/v1/label/"+url.PathEscape(serviceLabel)+"/values", url.Values{
		"start": {nanos(tr.start)},
		"end":   {nanos(tr.end)},
		"query": {demoSelector},
	}, &resp)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(resp.Data))
	for _, name := range resp.Data {
		names[name] = true
	}
	return names, nil
}

func trendPoints(trace traceMetrics, ratios model.Matrix) map[serviceIdentity][]point {
	out := make(map[serviceIdentity][]point, len(ratios))
	for _, series := range ratios {
		name := trace.identity(series.Metric)
		points := out[name]
		for _, s := range series.Values {
			if rate := finiteMetric(float64(s.Value)); rate != nil {
				if points == nil {
					points = make([]point, 0, len(series.Values))
				}
				points = append(points, point{int64(s.Timestamp), *rate})
			}
		}
		if len(points) > 0 {
			out[name] = points
		}
	}
	return out
}

func (data *fetched) serviceLastSample(id serviceIdentity) *time.Time {
	seconds, ok := data.lastSample[id]
	if !ok || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return nil
	}
	at := time.UnixMilli(int64(math.Round(seconds * 1000)))
	if at.After(data.end) {
		return nil
	}
	return &at
}

// assembleServices judges the traced services and lists component checks apart.
func (m *Module) assembleServices(data *fetched) ([]serviceItem, []componentItem, []cause) {
	warnings := []cause{}
	traced := make(map[serviceIdentity]bool, len(data.all)) // value: seen in the selected range or the rate window
	callerOnly := map[serviceIdentity]bool{}
	for _, s := range data.all {
		if id := data.trace.identity(s.Metric); id.name != "" {
			traced[id] = s.Value != 0
			if s.Value == outboundOnly {
				callerOnly[id] = true
			}
		}
	}
	for id := range data.rps {
		traced[id] = true
	}
	byName := map[string][]serviceIdentity{}

	type verdict struct {
		rps, errorRate, p99 *float64
		status              string
		reason              cause
	}
	own := make(map[serviceIdentity]verdict, len(traced))
	items := make([]serviceItem, 0, len(traced))
	var newest *time.Time
	var recentInbound bool
	var alternateMetrics map[string]string
	if data.trace.alt != nil {
		alternateMetrics = data.trace.alt.labelsAndMetrics()
	}
	for id, recent := range traced {
		recentInbound = recentInbound || (recent && !callerOnly[id])
		at := data.serviceLastSample(id)
		item := serviceItem{
			Name: id.name, Namespace: id.namespace, Environment: id.environment, Source: "traces",
			LastSampleAt: at, historicalOnly: !recent,
		}
		if data.trace.alternate[id] {
			item.TraceMetrics = alternateMetrics
		}
		items = append(items, item)
		if at != nil && (newest == nil || at.After(*newest)) {
			newest = at
		}
	}
	// The newest sample diagnoses pipeline-wide staleness; each service needs its own usable rate.
	pipelineStale := data.traceProbeErr == nil && traceStaleness(newest, data.end).Code != ""
	for i := range items {
		item := &items[i]
		id := serviceIdentity{item.Namespace, item.Environment, item.Name}
		recent := !item.historicalOnly
		if recent && len(data.edgeTotal) > 0 {
			byName[id.name] = append(byName[id.name], id)
		}
		rate, hasRate := data.rps[id]
		last := item.LastSampleAt
		freshSample := last != nil && traceStaleness(last, data.end).Code == ""
		usableRate := hasRate && rate >= 0 && !math.IsInf(rate, 0) && freshSample
		var rps, errorRate, p99 *float64
		if usableRate {
			rps = &rate
			if rate > 0 {
				errorRate, p99 = optional(data.errorRate, id), optional(data.p99, id)
			}
		}
		offline, confirmed := data.liveness[ServiceID{id.name, id.namespace, id.environment}]
		recentSample := last != nil && data.end.Sub(*last) <= rateWindow
		if (!usableRate || rate <= 0) && recentSample && confirmed && !offline.DownSince.After(data.end) {
			reason := cause{Code: "service_offline"}
			if !offline.DownSince.IsZero() {
				reason.Params = map[string]any{"since": offline.DownSince.UTC().Format(time.RFC3339)}
			}
			own[id] = verdict{rps: rps, status: statusDown, reason: reason}
			continue
		}
		// Inbound freshness says nothing about a service that only calls others.
		if !usableRate && callerOnly[id] {
			own[id] = verdict{status: statusIdle, reason: cause{Code: "no_inbound_requests"}}
			continue
		}
		if recent && pipelineStale {
			reason := stale
			if last != nil {
				reason.Params = map[string]any{"minutes": int(data.end.Sub(*last) / time.Minute)}
			}
			own[id] = verdict{status: statusUnknown, reason: reason}
			continue
		}
		if freshSample && !usableRate {
			own[id] = verdict{status: statusUnknown, reason: cause{Code: "request_rate_unavailable"}}
			continue
		}
		if !usableRate {
			reason := cause{Code: "no_recent_samples"}
			if !recent {
				reason.Params = map[string]any{"history_days": int(knownLookback / (24 * time.Hour))}
			} else if last != nil {
				reason.Params = map[string]any{"minutes": int(data.end.Sub(*last) / time.Minute)}
			}
			own[id] = verdict{status: statusIdle, reason: reason}
			continue
		}
		status, reason := ownStatus(*rps, errorRate, p99, optional(data.slowOperationRPS, id))
		if status == statusOK && errorRate == nil {
			status, reason = statusUnknown, cause{Code: "error_rate_missing"}
			if data.errorRateUnavailable {
				reason = errorRateUnavailable
			}
		}
		own[id] = verdict{rps, errorRate, p99, status, reason}
	}
	if data.traceProbeErr != nil {
		warnings = append(warnings, cause{Code: "trace_probe_unavailable"})
	} else if len(traced) == 0 {
		warnings = append(warnings, cause{Code: "no_trace_metrics"})
	} else if recentInbound && pipelineStale {
		warnings = append(warnings, traceStaleness(newest, data.end))
	}
	if data.errorRateUnavailable {
		warnings = append(warnings, errorRateUnavailable)
	}
	if data.trendUnavailable {
		warnings = append(warnings, cause{Code: "error_trend_unavailable"})
	}
	if data.historyErr != nil {
		_, code, message, params := m.classify(prometheusSource, data.historyErr)
		m.log.Warn("telemetry could not read service history", "error", data.historyErr)
		warnings = append(warnings, cause{Code: "history_unreadable", Params: map[string]any{
			"days": int(knownLookback / (24 * time.Hour)), "error_code": code, "error_params": params, "error": message,
		}})
	}

	// Labeled ends require an exact match; old generators can use names only when unique.
	resolve := func(id serviceIdentity) (serviceIdentity, bool) {
		if id.namespace != "" || id.environment != "" {
			return id, traced[id]
		}
		if matches := byName[id.name]; len(matches) == 1 {
			return matches[0], true
		}
		return id, false
	}
	dependencies := map[serviceIdentity][]dependency{}
	ambiguousCaller := false
	for e, total := range data.edgeTotal {
		client, ok := resolve(e.client)
		if !ok {
			if e.client.namespace == "" && e.client.environment == "" && len(byName[e.client.name]) > 1 {
				ambiguousCaller = true
			}
			continue
		}
		server, known := resolve(e.server)
		if known && client == server {
			continue
		}
		dep := dependency{Name: e.server.name, Status: edgeStatus(total, data.edgeFailed[e])}
		if known {
			dep.Namespace, dep.Environment = server.namespace, server.environment
			v := own[server]
			dep.Status = v.status
			if IsTrafficUnknown(v.reason.Code) {
				dep.Status = statusUnknown
			}
		}
		dependencies[client] = append(dependencies[client], dep)
	}
	if ambiguousCaller {
		warnings = append(warnings, cause{Code: "ambiguous_callers"})
	}

	for i := range items {
		item := &items[i]
		id := serviceIdentity{item.Namespace, item.Environment, item.Name}
		v := own[id]
		deps := dependencies[id]
		sort.Slice(deps, func(i, j int) bool {
			a, b := deps[i], deps[j]
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			if a.Namespace != b.Namespace {
				return a.Namespace < b.Namespace
			}
			return a.Environment < b.Environment
		})
		if deps == nil {
			deps = []dependency{}
		}
		status, reason := withDownstream(v.status, v.reason, deps)
		item.Status, item.Dependencies, item.Trend = status, deps, data.errorTrend[id]
		item.RPS, item.ErrorRate, item.P99Seconds = v.rps, v.errorRate, v.p99
		item.because(reason)
		if n, ok := data.instances[id]; ok {
			count := int(n)
			item.Instances = &count
		}
		if item.Trend == nil {
			item.Trend = []point{}
		}
		if v.reason.Code == stale.Code {
			clearStaleMetrics(item)
		}
	}

	sortServices(items)
	components, more := m.assembleComponents(data, items, newSocketView(data.sockets, data.socketsErr))
	return items, components, append(warnings, more...)
}

// sortServices puts the most abnormal first.
func sortServices(items []serviceItem) {
	sort.Slice(items, func(i, j int) bool {
		a, b := &items[i], &items[j]
		if ra, rb := statusRank(a.Status), statusRank(b.Status); ra != rb {
			return ra < rb
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Environment < b.Environment
	})
}

func livenessRank(liveness string) int {
	switch liveness {
	case "down":
		return 0
	case "partial":
		return 1
	}
	return 2
}

func optional(values map[serviceIdentity]float64, key serviceIdentity) *float64 {
	v, ok := values[key]
	if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func statusRank(status string) int {
	switch status {
	case statusDown:
		return 0
	case statusDegraded:
		return 1
	case statusUnknown:
		return 2
	case statusOK:
		return 3
	case statusIdle:
		return 4
	}
	return 5
}

func promDuration(seconds int) string { return strconv.Itoa(seconds) + "s" }
