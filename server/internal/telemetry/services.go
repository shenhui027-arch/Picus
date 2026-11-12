package telemetry

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Thresholds of the service health verdict.
const (
	errorRateDown     = 0.05 // at or above: down
	errorRateDegraded = 0.01 // at or above: degraded
	p99DegradedSecs   = 2.0  // at or above: degraded
	rateWindow        = 5 * time.Minute

	noTraceMetricsWarning = "还没有调用链指标：Tempo 的 metrics-generator 没有向 Prometheus 写入 traces_spanmetrics_* 序列，或还没有服务上报调用链"
)

const (
	statusOK       = "ok"
	statusDegraded = "degraded"
	statusDown     = "down"
	statusIdle     = "idle"
	statusUntraced = "untraced"
)

// serverKinds restricts span metrics to inbound spans, which is what a service "handles".
const serverKinds = `span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"`

// ownStatus is the verdict from a service's own metrics alone. p99 is nil when unknown.
func ownStatus(rps, errorRate float64, p99 *float64) (status, reason string) {
	switch {
	case rps <= 0:
		return statusIdle, "最近 5 分钟没有请求"
	case errorRate >= errorRateDown:
		return statusDown, fmt.Sprintf("错误率 %.1f%%", errorRate*100)
	case errorRate >= errorRateDegraded:
		return statusDegraded, fmt.Sprintf("错误率 %.1f%%", errorRate*100)
	case p99 != nil && *p99 >= p99DegradedSecs:
		return statusDegraded, fmt.Sprintf("P99 延迟 %.1f 秒", *p99)
	}
	return statusOK, ""
}

// withDownstream degrades an otherwise healthy service whose callees are down. It only looks at
// the callees' own verdicts, so one failure is not passed on hop after hop.
func withDownstream(status, reason string, deps []dependency) (string, string) {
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
	return statusDegraded, "下游 " + strings.Join(down, "、") + " 故障"
}

// edgeStatus judges a call edge by its failure ratio; used for callees that are not services of their own.
func edgeStatus(failureRate float64) string {
	switch {
	case failureRate >= errorRateDown:
		return statusDown
	case failureRate >= errorRateDegraded:
		return statusDegraded
	}
	return statusOK
}

type dependency struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type serviceItem struct {
	Name         string       `json:"name"`
	Namespace    string       `json:"namespace"`
	Source       string       `json:"source"`
	Status       string       `json:"status"`
	Reason       string       `json:"reason"`
	RPS          *float64     `json:"rps"`
	ErrorRate    *float64     `json:"error_rate"`
	P99Seconds   *float64     `json:"p99_seconds"`
	Instances    *int         `json:"instances"`
	Trend        []point      `json:"trend"`
	Dependencies []dependency `json:"dependencies"`
	Liveness     string       `json:"liveness"`
}

type edge struct{ client, server string }

// fetched holds everything one /services request reads from the stores.
type fetched struct {
	all        model.Vector // group by (service, service_namespace)
	rps        map[string]float64
	errors     map[string]float64
	p99        map[string]float64
	instances  map[string]float64
	trendErr   model.Matrix
	trendTotal model.Matrix
	edgeTotal  map[edge]float64
	edgeFailed map[edge]float64
	up         map[string]float64
	logNames   []string
	lokiErr    error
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
	data, err := m.fetchServices(ctx, prom, tr)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items, warnings := m.assembleServices(data)
	body := list(items)
	body["window_seconds"] = int(rateWindow.Seconds())
	body["warnings"] = warnings
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) fetchServices(ctx context.Context, prom v1.API, tr timeRange) (*fetched, error) {
	k := serverKinds
	win := promDuration(int(rateWindow.Seconds()))
	trendStep := max(60, (tr.seconds()+29)/30)
	trendWindow := promDuration(max(trendStep, 120))
	errSel := k + `,status_code="STATUS_CODE_ERROR"`

	data := &fetched{}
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
	byLabel := func(into *map[string]float64, label string) func(model.Vector) {
		return func(v model.Vector) {
			*into = sampleMap(v, func(s *model.Sample) string { return string(s.Metric[model.LabelName(label)]) })
		}
	}
	byEdge := func(into *map[edge]float64) func(model.Vector) {
		return func(v model.Vector) {
			*into = map[edge]float64{}
			for _, s := range v {
				if !math.IsNaN(float64(s.Value)) {
					(*into)[edge{string(s.Metric["client"]), string(s.Metric["server"])}] = float64(s.Value)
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

	instant(fmt.Sprintf(`group by (service, service_namespace) (last_over_time(traces_spanmetrics_calls_total{%s}[%ds]))`, k, tr.seconds()),
		func(v model.Vector) { data.all = v })
	instant(fmt.Sprintf(`sum by (service) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, k, win), byLabel(&data.rps, "service"))
	instant(fmt.Sprintf(`sum by (service) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, errSel, win), byLabel(&data.errors, "service"))
	instant(fmt.Sprintf(`histogram_quantile(0.99, sum by (service, le) (rate(traces_spanmetrics_latency_bucket{%s}[%s])))`, k, win), byLabel(&data.p99, "service"))
	instant(fmt.Sprintf(`count by (service) (group by (service, service_instance_id) (last_over_time(traces_spanmetrics_calls_total{%s,service_instance_id!=""}[%s])))`, k, win), byLabel(&data.instances, "service"))
	instant(fmt.Sprintf(`sum by (client, server) (rate(traces_service_graph_request_total[%s]))`, win), byEdge(&data.edgeTotal))
	instant(fmt.Sprintf(`sum by (client, server) (rate(traces_service_graph_request_failed_total[%s]))`, win), byEdge(&data.edgeFailed))
	instant(`max by (job) (up)`, byLabel(&data.up, "job"))
	// A service without errors has no numerator series, so dividing in PromQL would drop it
	// from the trend; both sides are fetched and divided here.
	trend(fmt.Sprintf(`sum by (service) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, errSel, trendWindow), &data.trendErr)
	trend(fmt.Sprintf(`sum by (service) (rate(traces_spanmetrics_calls_total{%s}[%s]))`, k, trendWindow), &data.trendTotal)

	// Loki only adds log-only services, so its failure must not fail the request.
	group.Go(func() error {
		names, err := m.lokiLabelValues(ctx, "service_name", tr)
		data.logNames, data.lokiErr = names, err
		return nil
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return data, nil
}

func sampleMap(v model.Vector, key func(*model.Sample) string) map[string]float64 {
	out := make(map[string]float64, len(v))
	for _, s := range v {
		if name := key(s); name != "" && !math.IsNaN(float64(s.Value)) {
			out[name] = float64(s.Value)
		}
	}
	return out
}

// trendPoints divides the error series by the request series per timestamp. A missing numerator
// means no errors; points without traffic are skipped.
func trendPoints(errors, total model.Matrix) map[string][]point {
	numerators := map[string]map[model.Time]float64{}
	for _, series := range errors {
		values := map[model.Time]float64{}
		for _, s := range series.Values {
			values[s.Timestamp] = float64(s.Value)
		}
		numerators[string(series.Metric["service"])] = values
	}
	out := map[string][]point{}
	for _, series := range total {
		name := string(series.Metric["service"])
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

func (m *Module) assembleServices(data *fetched) ([]serviceItem, []string) {
	warnings := []string{}
	namespaces := map[string]string{}
	for _, s := range data.all {
		name := string(s.Metric["service"])
		if name == "" {
			continue
		}
		if namespaces[name] == "" {
			namespaces[name] = string(s.Metric["service_namespace"])
		}
	}
	for name := range data.rps {
		if _, ok := namespaces[name]; !ok {
			namespaces[name] = ""
		}
	}
	if len(namespaces) == 0 {
		warnings = append(warnings, noTraceMetricsWarning)
	}

	type verdict struct{ status, reason string }
	own := make(map[string]verdict, len(namespaces))
	for name := range namespaces {
		rps := data.rps[name]
		errorRate := 0.0
		if rps > 0 {
			errorRate = data.errors[name] / rps
		}
		status, reason := ownStatus(rps, errorRate, optional(data.p99, name))
		own[name] = verdict{status, reason}
	}

	dependencies := map[string][]dependency{}
	for e, total := range data.edgeTotal {
		if _, traced := namespaces[e.client]; !traced || e.client == e.server {
			continue
		}
		status := edgeStatus(0)
		if callee, ok := own[e.server]; ok {
			status = callee.status
		} else if total > 0 {
			status = edgeStatus(data.edgeFailed[e] / total)
		}
		dependencies[e.client] = append(dependencies[e.client], dependency{e.server, status})
	}

	trends := trendPoints(data.trendErr, data.trendTotal)
	items := make([]serviceItem, 0, len(namespaces))
	for name, namespace := range namespaces {
		rps := data.rps[name]
		errorRate := 0.0
		if rps > 0 {
			errorRate = data.errors[name] / rps
		}
		deps := dependencies[name]
		sort.Slice(deps, func(i, j int) bool { return deps[i].Name < deps[j].Name })
		if deps == nil {
			deps = []dependency{}
		}
		status, reason := withDownstream(own[name].status, own[name].reason, deps)
		item := serviceItem{
			Name: name, Namespace: namespace, Source: "traces", Status: status, Reason: reason,
			RPS: &rps, ErrorRate: &errorRate, P99Seconds: optional(data.p99, name),
			Trend: trends[name], Dependencies: deps,
		}
		if n, ok := data.instances[name]; ok {
			count := int(n)
			item.Instances = &count
		}
		if item.Trend == nil {
			item.Trend = []point{}
		}
		items = append(items, item)
	}

	jobs := make([]string, 0, len(data.up))
	for job := range data.up {
		jobs = append(jobs, job)
	}
	sort.Strings(jobs)
	scraped := map[string]bool{}
	for _, job := range jobs {
		if _, traced := namespaces[job]; traced {
			continue
		}
		scraped[job] = true
		liveness, reason := "down", "只有存活检查：抓取失败"
		if data.up[job] >= 1 {
			liveness, reason = "up", "只有存活检查：存活"
		}
		items = append(items, untraced(job, "scrape", reason, liveness))
	}

	if data.lokiErr != nil {
		_, message := m.classify(lokiSource, data.lokiErr)
		m.log.Warn("telemetry upstream failed", "source", lokiSource.name, "error", data.lokiErr)
		warnings = append(warnings, "Loki 查询失败，只有日志的服务没有列出："+message)
	}
	for _, name := range data.logNames {
		_, traced := namespaces[name]
		if name == "unknown_service" || traced || scraped[name] {
			continue
		}
		items = append(items, untraced(name, "logs", "只有日志，未接入调用链", ""))
	}

	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if ra, rb := statusRank(a.Status), statusRank(b.Status); ra != rb {
			return ra < rb
		}
		if (a.Liveness == "down") != (b.Liveness == "down") {
			return a.Liveness == "down"
		}
		return a.Name < b.Name
	})
	return items, warnings
}

func untraced(name, source, reason, liveness string) serviceItem {
	return serviceItem{
		Name: name, Source: source, Status: statusUntraced, Reason: reason, Liveness: liveness,
		Trend: []point{}, Dependencies: []dependency{},
	}
}

func optional(values map[string]float64, key string) *float64 {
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
	case statusOK:
		return 2
	case statusIdle:
		return 3
	}
	return 4
}

func promDuration(seconds int) string { return strconv.Itoa(seconds) + "s" }
