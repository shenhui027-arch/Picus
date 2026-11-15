package telemetry

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/rca"
)

// Thresholds of the service health verdict.
const (
	errorRateDegraded = 0.01 // at or above: degraded
	p99DegradedSecs   = 2.0  // at or above: degraded
	rateWindow        = 5 * time.Minute
	// traceStaleAfter: the generator writes every few seconds, so a newest sample older than this
	// means it stopped writing rather than lagging behind.
	traceStaleAfter = 120 * time.Second

	noTraceMetricsText = "还没有调用链指标：Tempo 的 metrics-generator 没有向 Prometheus 写入 traces_spanmetrics_* 序列，或还没有服务上报调用链"
	staleReason        = "调用链指标缺失或已停止更新"
	staleCause         = "（Tempo 的 metrics-generator 可能已停止、它到 Prometheus 的写入中断，或所有服务都已长时间没有上报调用链）；请求量、错误率和延迟暂时未知"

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

// serverKinds restricts span metrics to inbound spans, which is what a service "handles".
const serverKinds = `span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"`

// traceStaleness tells whether span metrics stopped arriving and returns the warning, or "" when
// they are fresh. It looks at the newest sample's timestamp, not at whether rates are 0: Tempo's
// generator keeps re-writing a series with its last value for about 15 minutes after its spans
// stop, so a flat counter while samples keep arriving is a genuinely idle service; only when no
// series for that service gets new samples are the metrics broken. last is nil when the instant
// query saw no sample within Prometheus' 5-minute lookback.
func traceStaleness(last *time.Time, end time.Time) string {
	if last == nil {
		return "调用链指标已经超过 5 分钟没有更新" + staleCause
	}
	age := end.Sub(*last)
	if age <= traceStaleAfter {
		return ""
	}
	return fmt.Sprintf("调用链指标已经 %d 分钟没有更新", int(age/time.Minute)) + staleCause
}

// serviceMetrics derives the displayed numbers. Without requests the error ratio and the latency
// quantile are undefined, so they are null instead of 0 or a leftover value.
func serviceMetrics(rps, errors float64, p99 *float64) (rpsOut, errorRate, p99Out *float64) {
	if rps <= 0 {
		zero := 0.0
		return &zero, nil, nil
	}
	ratio := errors / rps
	return &rps, &ratio, p99
}

// cause is why a service has its status, or why the page carries a warning: the Chinese sentence
// (which the agent's tools read), and the same thing as a code with its values, which the console
// words in the user's language.
type cause struct {
	text   string
	code   string
	params map[string]any
}

var stale = cause{text: staleReason, code: "metrics_stale"}

func errorRateCause(ratio float64) cause {
	text := fmt.Sprintf("%.1f", ratio*100)
	return cause{"错误率 " + text + "%", "error_rate", map[string]any{"percent": text}}
}

// ownStatus is the verdict from a service's own metrics alone. errorRate and p99 are nil when undefined.
func ownStatus(rps float64, errorRate, p99 *float64) (status string, reason cause) {
	switch {
	case rps <= 0:
		return statusIdle, cause{"最近 5 分钟没有请求", "no_requests", map[string]any{"minutes": int(rateWindow.Minutes())}}
	// Service health and RCA share the same error-rate failure threshold.
	case errorRate != nil && *errorRate >= rca.UnhealthyErrorRate:
		return statusDown, errorRateCause(*errorRate)
	case errorRate != nil && *errorRate >= errorRateDegraded:
		return statusDegraded, errorRateCause(*errorRate)
	case p99 != nil && *p99 >= p99DegradedSecs:
		text := fmt.Sprintf("%.1f", *p99)
		return statusDegraded, cause{"P99 延迟 " + text + " 秒", "slow_p99", map[string]any{"seconds": text}}
	}
	return statusOK, cause{}
}

// withDownstream degrades an otherwise healthy service whose callees are down. It only looks at
// the callees' own verdicts, so one failure is not passed on hop after hop.
func withDownstream(status string, reason cause, deps []dependency) (string, cause) {
	if status != statusOK {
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
	return statusDegraded, cause{"下游 " + strings.Join(down, "、") + " 故障", "downstream_down", map[string]any{"names": down}}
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
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Environment string `json:"environment"`
	Source      string `json:"source"`
	Status      string `json:"status"`
	Reason      string `json:"reason"`
	// ReasonCode and ReasonParams say the same as Reason, for the console to word.
	ReasonCode   string         `json:"reason_code,omitempty"`
	ReasonParams map[string]any `json:"reason_params,omitempty"`
	RPS          *float64       `json:"rps"`
	ErrorRate    *float64       `json:"error_rate"`
	P99Seconds   *float64       `json:"p99_seconds"`
	Instances    *int           `json:"instances"`
	Trend        []point        `json:"trend"`
	Dependencies []dependency   `json:"dependencies"`
	// Liveness is set only for services without traces: "up", "partial", "down" or "unknown".
	Liveness string `json:"liveness"`
	// Checks is the evidence behind Liveness; empty for traced services.
	Checks []livenessCheck `json:"checks"`
}

// because records why the item has its status.
func (item *serviceItem) because(reason cause) {
	item.Reason, item.ReasonCode, item.ReasonParams = reason.text, reason.code, reason.params
}

// markUnknown replaces a traced service's verdict and numbers when its metrics stopped updating.
func markUnknown(item *serviceItem) {
	item.Status = statusUnknown
	item.because(stale)
	item.RPS, item.ErrorRate, item.P99Seconds, item.Instances = nil, nil, nil, nil
	for i := range item.Dependencies {
		item.Dependencies[i].Status = statusUnknown
	}
}

type serviceIdentity struct{ namespace, environment, name string }

func identity(metric model.Metric) serviceIdentity {
	return serviceIdentity{string(metric["service_namespace"]), string(metric["deployment_environment"]), string(metric["service"])}
}

type edge struct{ client, server serviceIdentity }

// fetched holds everything one /services request reads from the stores.
type fetched struct {
	end        time.Time
	all        model.Vector                // group by (service, service_namespace, deployment_environment)
	lastSample map[serviceIdentity]float64 // newest sample per identity, within the lookback
	rps        map[serviceIdentity]float64
	errors     map[serviceIdentity]float64
	p99        map[serviceIdentity]float64
	instances  map[serviceIdentity]float64
	trendErr   model.Matrix
	trendTotal model.Matrix
	edgeTotal  map[edge]float64
	edgeFailed map[edge]float64
	up         map[string][]instanceUp // scrape targets per job
	sockets    []HostSockets
	socketsErr error // non-nil: the port and process checks are unknown
	logNames   []string
	lokiErr    error
	demoNames  map[string]bool
	demoErr    error
}

func (m *Module) services(w http.ResponseWriter, r *http.Request, _ auth.User) {
	tr, err := m.parseRange(r)
	var prom v1.API
	if err == nil {
		prom, err = m.promAPI()
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	data, err := m.fetchServices(ctx, prom, tr, true)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items, warnings := m.assembleServices(data)
	body := list(items)
	body["window_seconds"] = int(rateWindow.Seconds())
	// The sentences stay for callers that read them (the agent's tools); the details are the same
	// warnings as codes with their values.
	texts := make([]string, len(warnings))
	for i, warning := range warnings {
		texts[i] = warning.text
	}
	body["warnings"] = texts
	body["warning_details"] = warningDetails(warnings)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) fetchServices(ctx context.Context, prom v1.API, tr timeRange, withSockets bool) (*fetched, error) {
	k := serverKinds
	win := promDuration(int(rateWindow.Seconds()))
	trendStep := max(60, (tr.seconds()+29)/30)
	trendWindow := promDuration(max(trendStep, 120))
	errSel := k + `,status_code="STATUS_CODE_ERROR"`

	data := &fetched{end: tr.end, socketsErr: errNoSockets}
	group, ctx := errgroup.WithContext(ctx)

	instant := func(query string, handle func(model.Vector)) {
		group.Go(func() error {
			vector, _, err := m.instantVector(ctx, prom, query, tr.end)
			if err == nil {
				handle(vector)
			}
			return err
		})
	}
	byService := func(into *map[serviceIdentity]float64) func(model.Vector) {
		return func(v model.Vector) {
			*into = map[serviceIdentity]float64{}
			for _, s := range v {
				if id := identity(s.Metric); id.name != "" && !math.IsNaN(float64(s.Value)) {
					(*into)[id] = float64(s.Value)
				}
			}
		}
	}
	byEdge := func(into *map[edge]float64) func(model.Vector) {
		return func(v model.Vector) {
			*into = map[edge]float64{}
			for _, s := range v {
				if !math.IsNaN(float64(s.Value)) {
					client := serviceIdentity{string(s.Metric["client_service_namespace"]), string(s.Metric["client_deployment_environment"]), string(s.Metric["client"])}
					server := serviceIdentity{string(s.Metric["server_service_namespace"]), string(s.Metric["server_deployment_environment"]), string(s.Metric["server"])}
					(*into)[edge{client, server}] = float64(s.Value)
				}
			}
		}
	}
	trend := func(query string, into *model.Matrix) {
		group.Go(func() error {
			matrix, _, err := m.rangeMatrix(ctx, prom, query, tr, trendStep)
			*into = matrix
			return err
		})
	}

	instant(fmt.Sprintf(`group by (service, service_namespace, deployment_environment) (last_over_time(traces_spanmetrics_calls_total{%s}[%ds]))`, k, tr.seconds()),
		func(v model.Vector) { data.all = v })
	instant(fmt.Sprintf(`max by (service, service_namespace, deployment_environment) (timestamp(traces_spanmetrics_calls_total{%s}))`, k), byService(&data.lastSample))
	instant(fmt.Sprintf(`sum by (service, service_namespace, deployment_environment) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, k, win), byService(&data.rps))
	instant(fmt.Sprintf(`sum by (service, service_namespace, deployment_environment) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, errSel, win), byService(&data.errors))
	instant(fmt.Sprintf(`histogram_quantile(0.99, sum by (service, service_namespace, deployment_environment, le) (rate(traces_spanmetrics_latency_bucket{%s}[%s])))`, k, win), byService(&data.p99))
	instant(fmt.Sprintf(`count by (service, service_namespace, deployment_environment) (group by (service, service_namespace, deployment_environment, service_instance_id) (last_over_time(traces_spanmetrics_calls_total{%s,service_instance_id!=""}[%s])))`, k, win), byService(&data.instances))
	instant(fmt.Sprintf(`sum by (client, client_service_namespace, client_deployment_environment, server, server_service_namespace, server_deployment_environment) (rate(traces_service_graph_request_total[%s]))`, win), byEdge(&data.edgeTotal))
	instant(fmt.Sprintf(`sum by (client, client_service_namespace, client_deployment_environment, server, server_service_namespace, server_deployment_environment) (rate(traces_service_graph_request_failed_total[%s]))`, win), byEdge(&data.edgeFailed))
	instant(`max by (job, instance) (up)`, func(v model.Vector) {
		data.up = map[string][]instanceUp{}
		for _, s := range v {
			if job := string(s.Metric["job"]); job != "" && !math.IsNaN(float64(s.Value)) {
				data.up[job] = append(data.up[job], instanceUp{string(s.Metric["instance"]), float64(s.Value)})
			}
		}
	})
	// A service without errors has no numerator series, so dividing in PromQL would drop it
	// from the trend; both sides are fetched and divided here.
	trend(fmt.Sprintf(`sum by (service, service_namespace, deployment_environment) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, errSel, trendWindow), &data.trendErr)
	trend(fmt.Sprintf(`sum by (service, service_namespace, deployment_environment) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, k, trendWindow), &data.trendTotal)

	// The Edges' sockets only refine liveness, so their failure must not fail the request either.
	if withSockets {
		group.Go(func() error {
			data.sockets, data.socketsErr = m.readSockets(ctx)
			return nil
		})
	}
	// Loki only adds log-only services, so its failures must not fail the request.
	group.Go(func() error {
		names, err := m.lokiLabelValues(ctx, "service_name", tr)
		data.logNames, data.lokiErr = names, err
		return nil
	})
	group.Go(func() error {
		data.demoNames, data.demoErr = m.lokiDemoServices(ctx, tr)
		return nil
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return data, nil
}

// lokiDemoServices lists the service_name values of the demo environment's log streams.
func (m *Module) lokiDemoServices(ctx context.Context, tr timeRange) (map[string]bool, error) {
	base, err := m.baseURL(lokiSource)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []string `json:"data"`
	}
	err = m.getJSON(ctx, base, "/loki/api/v1/label/service_name/values", url.Values{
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

// trendPoints divides the error series by the request series per timestamp. A missing numerator
// means no errors; points without traffic are skipped.
func trendPoints(errors, total model.Matrix) map[serviceIdentity][]point {
	numerators := map[serviceIdentity]map[model.Time]float64{}
	for _, series := range errors {
		values := map[model.Time]float64{}
		for _, s := range series.Values {
			values[s.Timestamp] = float64(s.Value)
		}
		numerators[identity(series.Metric)] = values
	}
	out := map[serviceIdentity][]point{}
	for _, series := range total {
		name := identity(series.Metric)
		for _, s := range series.Values {
			denominator := float64(s.Value)
			numerator := numerators[name][s.Timestamp]
			if math.IsNaN(denominator) || math.IsNaN(numerator) || denominator <= 0 {
				continue
			}
			out[name] = append(out[name], point{int64(s.Timestamp), numerator / denominator})
		}
	}
	return out
}

// warningDetail is one page warning as the console reads it.
type warningDetail struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

func warningDetails(warnings []cause) []warningDetail {
	details := make([]warningDetail, len(warnings))
	for i, warning := range warnings {
		details[i] = warningDetail{warning.code, warning.params}
	}
	return details
}

func (m *Module) assembleServices(data *fetched) ([]serviceItem, []cause) {
	warnings := []cause{}
	traced := map[serviceIdentity]bool{}
	for _, s := range data.all {
		if id := identity(s.Metric); id.name != "" {
			traced[id] = true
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
	var newest *time.Time
	for id := range traced {
		byName[id.name] = append(byName[id.name], id)
		var last *time.Time
		if seconds, ok := data.lastSample[id]; ok {
			at := time.UnixMilli(int64(math.Round(seconds * 1000)))
			last = &at
			if newest == nil || at.After(*newest) {
				newest = last
			}
		}
		rate, hasRate := data.rps[id]
		if traceStaleness(last, data.end) != "" || !hasRate {
			own[id] = verdict{status: statusUnknown, reason: stale}
			continue
		}
		rps, errorRate, p99 := serviceMetrics(rate, data.errors[id], optional(data.p99, id))
		status, reason := ownStatus(*rps, errorRate, p99)
		own[id] = verdict{rps, errorRate, p99, status, reason}
	}
	if len(traced) == 0 {
		warnings = append(warnings, cause{text: noTraceMetricsText, code: "no_trace_metrics"})
	} else if text := traceStaleness(newest, data.end); text != "" {
		minutes := int(rateWindow.Minutes())
		if newest != nil {
			minutes = int(data.end.Sub(*newest) / time.Minute)
		}
		warnings = append(warnings, cause{text, "trace_metrics_stale", map[string]any{"minutes": minutes}})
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
			dep.Status = own[server].status
		}
		dependencies[client] = append(dependencies[client], dep)
	}
	if ambiguousCaller {
		warnings = append(warnings, cause{text: "存在同名服务，而调用关系指标缺少命名空间 / 环境标签，无法区分调用方，这些调用没有列入依赖；请在 Tempo 的 service_graphs 里配置 dimensions 并开启 enable_client_server_prefix", code: "ambiguous_callers"})
	}

	trends := trendPoints(data.trendErr, data.trendTotal)
	items := make([]serviceItem, 0, len(traced))
	for id := range traced {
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
		item := serviceItem{
			Name: id.name, Namespace: id.namespace, Environment: id.environment, Source: "traces", Status: status,
			RPS: v.rps, ErrorRate: v.errorRate, P99Seconds: v.p99, Trend: trends[id], Dependencies: deps, Checks: []livenessCheck{},
		}
		item.because(reason)
		if n, ok := data.instances[id]; ok {
			count := int(n)
			item.Instances = &count
		}
		if item.Trend == nil {
			item.Trend = []point{}
		}
		if v.status == statusUnknown {
			markUnknown(&item)
		}
		items = append(items, item)
	}

	sockets := newSocketView(data.sockets, data.socketsErr)
	jobs := make([]string, 0, len(data.up))
	for job := range data.up {
		jobs = append(jobs, job)
	}
	sort.Strings(jobs)
	scraped := map[string]bool{}
	for _, job := range jobs {
		if len(byName[job]) > 0 {
			continue
		}
		scraped[job] = true
		instances := data.up[job]
		sort.Slice(instances, func(i, j int) bool { return instances[i].Instance < instances[j].Instance })
		liveness, checks := sockets.judgeScrape(instances)
		reasons := map[string]cause{
			"up":      {text: "只有存活检查：存活", code: "liveness_up"},
			"partial": {text: "只有存活检查：部分异常", code: "liveness_partial"},
			"down":    {text: "只有存活检查：抓取失败", code: "liveness_down"},
		}
		item := untraced(job, "scrape", reasons[liveness], liveness, "")
		item.Checks = checks
		items = append(items, item)
	}

	// Both calls go to the same Loki, so one outage is reported once. Log-only services are left
	// out rather than listed with an environment that may be wrong.
	lokiErr := data.lokiErr
	if lokiErr == nil {
		lokiErr = data.demoErr
	}
	if lokiErr != nil {
		_, code, message, params := m.classify(lokiSource, lokiErr)
		m.log.Warn("telemetry upstream failed", "source", lokiSource.name, "error", lokiErr)
		warnings = append(warnings, cause{"Loki 查询失败，只有日志的服务没有列出：" + message, "loki_failed", map[string]any{"error_code": code, "error_params": params, "error": message}})
	} else {
		for _, name := range data.logNames {
			if name == "unknown_service" || len(byName[name]) > 0 || scraped[name] {
				continue
			}
			environment := ""
			if data.demoNames[name] {
				environment = demoEnvironment
			}
			liveness, checks, seen := sockets.judgeProcess(name)
			reason := cause{text: "只有日志，未接入调用链", code: "logs_only"}
			if seen {
				reason = cause{text: "只有日志；在装了 Edge 的主机上看到同名进程在监听，但无法确认就是这个服务", code: "liveness_process_seen"}
			}
			item := untraced(name, "logs", reason, liveness, environment)
			item.Checks = checks
			items = append(items, item)
		}
	}

	sortServices(items)
	return items, warnings
}

// sortServices puts the most abnormal first; among untraced services, failed liveness first.
func sortServices(items []serviceItem) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if ra, rb := statusRank(a.Status), statusRank(b.Status); ra != rb {
			return ra < rb
		}
		if ra, rb := livenessRank(a.Liveness), livenessRank(b.Liveness); ra != rb {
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

func untraced(name, source string, reason cause, liveness, environment string) serviceItem {
	item := serviceItem{
		Name: name, Environment: environment, Source: source, Status: statusUntraced, Liveness: liveness,
		Trend: []point{}, Dependencies: []dependency{}, Checks: []livenessCheck{},
	}
	item.because(reason)
	return item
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
	if !ok || math.IsInf(v, 0) {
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
