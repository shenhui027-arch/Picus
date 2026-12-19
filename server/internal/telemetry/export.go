package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"
)

// What the topology module reads from the metrics store. Each call has its own timeout, and a
// failure comes back as an error whose text is the Chinese reason the console shows.

// Thresholds of the service verdict, for callers that explain it.
const (
	ErrorRateDegraded  = errorRateDegraded
	P99DegradedSeconds = p99DegradedSecs
)

// ServiceState is one service's current verdict, as the /services overview judges it, with the
// figures behind it rather than a worded reason.
type ServiceState struct {
	Name           string
	Namespace      string
	Environment    string
	Source         string // "traces", "scrape" or "logs"
	ReasonCode     string
	ReasonParams   map[string]any
	Status         string   // "ok", "degraded", "down", "idle", "unknown", "untraced"
	Role           string   // a component's role (roleApplication, ...) when Status is "untraced", else ""
	HistoricalOnly bool     // traced only in the extended lookback, outside the overview's default range and rate window
	RPS            *float64 // nil when unknown
	ErrorRate      *float64
	P99Seconds     *float64
	Instances      *int // service.instance.id values seen; nil when unknown
	// DownDependencies names the callees that are down, which degrade an otherwise healthy service.
	DownDependencies []string
}

// GraphEdge is one edge of Tempo's service graph. Rates describe the last 5 minutes.
// A label the series does not carry is "".
type GraphEdge struct {
	Client            string
	ClientNamespace   string
	ClientEnvironment string
	Server            string
	ServerNamespace   string
	ServerEnvironment string
	ConnectionType    string
	VirtualNode       string
	DBSystem          string
	// ServerAddress and ServerPort are the server.address and server.port of the client span
	// (tempo.yaml lists them as service graph dimensions). Port 0: absent or not a number.
	ServerAddress string
	ServerPort    int
	Rate          float64 // calls per second
	FailedRate    float64
	Traffic       bool   // the call carried traffic within the window asked for
	Via           string // "trace_parent" for a direct cross-service parent-child pair from Tempo
}

// ServiceHost says a service had spans from the host with this host.name within the last 5 minutes.
type ServiceHost struct {
	Service     string
	Namespace   string
	Environment string
	Host        string
}

// ServiceWorkload says a service had spans within the last 5 minutes carrying the k8s.* resource
// attributes of a workload. An attribute the spans do not carry is "".
type ServiceWorkload struct {
	Service       string
	Namespace     string
	Environment   string
	Cluster       string // k8s.cluster.name
	KubeNamespace string // k8s.namespace.name
	Deployment    string
	StatefulSet   string
	DaemonSet     string
}

// storeError carries how a failed store call is told to the console; the cause stays reachable for logs.
type storeError struct {
	status  int
	code    string
	message string
	params  map[string]any
	err     error
}

func (e *storeError) Error() string { return e.message }
func (e *storeError) Unwrap() error { return e.err }

func (m *Module) upstream(s source, err error) error {
	status, code, message, params := m.classify(s, err)
	return &storeError{status: status, code: code, message: message, params: params, err: err}
}

// Failure is how a failed store call is told to the console: the HTTP status, the error code, the
// Chinese text and the values that text was built from.
type Failure struct {
	Status  int
	Code    string
	Message string
	Params  map[string]any
}

// FailureOf returns the Failure of an error from one of the exported store calls.
func FailureOf(err error) (Failure, bool) {
	var e *storeError
	if !errors.As(err, &e) {
		return Failure{}, false
	}
	return Failure{Status: e.status, Code: e.code, Message: e.message, Params: e.params}, true
}

// AlertRules returns the rule groups Prometheus has loaded, recording rules included.
func (m *Module) AlertRules(ctx context.Context) ([]v1.RuleGroup, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	result, err := prom.Rules(ctx)
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	return result.Groups, nil
}

// RuleGroupFields holds supplemental fields from the runtime rules API. Durations are in seconds.
// A nil field means the upstream did not report a value.
type RuleGroupFields struct {
	Name        string            `json:"name"`
	File        string            `json:"file"`
	Interval    *float64          `json:"interval"`
	Limit       *int              `json:"limit"`
	QueryOffset *float64          `json:"queryOffset"`
	Rules       []AlertRuleFields `json:"rules"`
}

// AlertRuleFields holds the runtime fields needed to match and supplement a loaded alerting rule.
type AlertRuleFields struct {
	Name          string   `json:"name"`
	KeepFiringFor *float64 `json:"keepFiringFor"`
}

// AlertRuleFields reads supplemental fields from the same source as AlertRules.
func (m *Module) AlertRuleFields(ctx context.Context) ([]RuleGroupFields, error) {
	client, base, err := m.promClient()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	endpoint := client.URL("/api/v1/rules", nil)
	query := endpoint.Query()
	query.Set("type", "alert")
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	resp, body, err := client.Do(ctx, req)
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	code := resp.StatusCode
	if code/100 != 2 && code != http.StatusBadRequest && code != http.StatusUnprocessableEntity {
		kind := v1.ErrClient
		if code/100 == 5 {
			kind = v1.ErrServer
		}
		err := &v1.Error{Type: kind, Msg: fmt.Sprintf("HTTP status: %d", code), Detail: string(body)}
		return nil, m.upstream(prometheusSource, err)
	}
	var response struct {
		Status string `json:"status"`
		Data   *struct {
			Groups []RuleGroupFields `json:"groups"`
		} `json:"data"`
		ErrorType v1.ErrorType `json:"errorType"`
		Error     string       `json:"error"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, m.upstream(prometheusSource, &badResponseError{err})
	}
	if response.Status == "error" {
		err := &v1.Error{Type: response.ErrorType, Msg: redactAuth(response.Error, base.AuthHeader)}
		return nil, m.upstream(prometheusSource, err)
	}
	if response.Status != "success" || code/100 != 2 || response.Data == nil {
		err := &badResponseError{errors.New("unexpected Prometheus response status")}
		return nil, m.upstream(prometheusSource, err)
	}
	return response.Data.Groups, nil
}

// Services judges every known service now, over the default one-hour range of the overview.
func (m *Module) Services(ctx context.Context) ([]ServiceState, error) {
	prom, base, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	end := m.now().Truncate(10 * time.Second)
	read, err := m.cachedServiceSnapshot(ctx, prom, base, timeRange{start: end.Add(-defaultRangeSpan), end: end}, false)
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	items, components := read.snapshot.items, read.snapshot.components
	out := make([]ServiceState, 0, len(items)+len(components))
	traced := make(map[ServiceID]struct{}, len(items))
	for _, item := range items {
		traced[ServiceID{Name: item.Name, Namespace: item.Namespace, Environment: item.Environment}] = struct{}{}
		var down []string
		for _, dep := range item.Dependencies {
			if dep.Status == statusDown {
				down = append(down, dep.Name)
			}
		}
		out = append(out, ServiceState{
			Name: item.Name, Namespace: item.Namespace, Environment: item.Environment, Source: item.Source,
			ReasonCode: item.ReasonCode, ReasonParams: item.ReasonParams,
			Status: item.Status, HistoricalOnly: item.historicalOnly, RPS: item.RPS, ErrorRate: item.ErrorRate, P99Seconds: item.P99Seconds,
			Instances: item.Instances, DownDependencies: down,
		})
	}
	for _, c := range components {
		if _, exists := traced[ServiceID{Name: c.Name, Environment: c.Environment}]; exists {
			continue
		}
		out = append(out, ServiceState{Name: c.Name, Environment: c.Environment, Source: c.source(), Status: statusUntraced, Role: c.Role})
	}
	return out, nil
}

// ServiceGraph returns only the edges whose request counters increased within window.
func (m *Module) ServiceGraph(ctx context.Context, window time.Duration) ([]GraphEdge, error) {
	prom, base, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	at := m.now()
	dialects, _ := m.traceMetricProbeAt(ctx, prom, base, timeRange{at.Add(-window), at})
	graph := dialects.graph
	type key struct {
		client, clientNamespace, clientEnvironment, server, serverNamespace, serverEnvironment, connectionType, virtualNode, dbSystem,
		serverAddress, serverPort string
	}
	keyOf := func(s *model.Sample) key {
		l := func(name model.LabelName) string { return string(s.Metric[name]) }
		return key{l("client"), l("client_service_namespace"), l("client_deployment_environment"),
			l("server"), l("server_service_namespace"), l("server_deployment_environment"),
			l("connection_type"), l("virtual_node"), l("client_db_system"),
			l("client_server_address"), l("client_server_port")}
	}
	const by = `sum by (client, client_service_namespace, client_deployment_environment, server, server_service_namespace, server_deployment_environment, connection_type, virtual_node, client_db_system, client_server_address, client_server_port) (%s)`
	seconds := window / time.Second
	if window%time.Second > 0 {
		seconds++
	}
	increase := fmt.Sprintf("increase(%s[%ds])", graph.requests, max(1, seconds))
	var traffic, total, failed model.Vector
	group, gctx := errgroup.WithContext(ctx)
	for query, into := range map[string]*model.Vector{
		fmt.Sprintf(by, increase) + " > 0":              &traffic,
		fmt.Sprintf(by, "rate("+graph.requests+"[5m])"): &total,
		fmt.Sprintf(by, "rate("+graph.failed+"[5m])"):   &failed,
	} {
		group.Go(func() error {
			v, _, err := m.instantVector(gctx, prom, query, at)
			*into = v
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	rate := map[key]float64{}
	for _, s := range total {
		if v := float64(s.Value); !math.IsNaN(v) {
			rate[keyOf(s)] = v
		}
	}
	failedRate := map[key]float64{}
	for _, s := range failed {
		if v := float64(s.Value); !math.IsNaN(v) {
			failedRate[keyOf(s)] = v
		}
	}
	out := make([]GraphEdge, 0, len(traffic))
	for _, s := range traffic {
		k := keyOf(s)
		port, _ := strconv.Atoi(k.serverPort)
		out = append(out, GraphEdge{Client: k.client, ClientNamespace: k.clientNamespace, ClientEnvironment: k.clientEnvironment,
			Server: k.server, ServerNamespace: k.serverNamespace, ServerEnvironment: k.serverEnvironment,
			ConnectionType: k.connectionType, VirtualNode: k.virtualNode, DBSystem: k.dbSystem,
			ServerAddress: k.serverAddress, ServerPort: port, Rate: rate[k], FailedRate: failedRate[k], Traffic: true})
	}
	return out, nil
}

// ServiceID names a service by its span resource labels.
type ServiceID struct{ Name, Namespace, Environment string }

// ActiveServices returns the services whose span counters increased within window.
func (m *Module) ActiveServices(ctx context.Context, window time.Duration) ([]ServiceID, error) {
	prom, base, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	at := m.now()
	dialects, _ := m.traceMetricProbeAt(ctx, prom, base, timeRange{at.Add(-window), at})
	trace := dialects.traceMetrics
	seconds := window / time.Second
	if window%time.Second > 0 {
		seconds++
	}
	query := func(trace traceMetrics) string {
		return fmt.Sprintf(`group by (%s) (increase(%s[%ds]) > 0)`, trace.serviceDims(), trace.span.requests, max(1, seconds))
	}
	vector, _, err := m.instantVector(ctx, prom, query(trace), at)
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	if alt := dialects.alt; alt != nil {
		other, _, err := m.instantVector(ctx, prom, query(*alt), at)
		if err != nil {
			return nil, m.upstream(prometheusSource, err)
		}
		vector = trace.mergeVectors(vector, *alt, other)
	}
	out := make([]ServiceID, 0, len(vector))
	for _, s := range vector {
		id := trace.identity(s.Metric)
		if id.name != "" {
			out = append(out, ServiceID{Name: id.name, Namespace: id.namespace, Environment: id.environment})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Environment < b.Environment
	})
	return out, nil
}

const (
	handoffTraces  = 20
	handoffTimeout = 10 * time.Second
)

// TraceChildren returns the services whose spans are direct children of a span from service
// within the last 5 minutes.
func (m *Module) TraceChildren(ctx context.Context, service string) ([]string, error) {
	base, err := m.baseURL(tempoSource)
	if err != nil {
		return nil, m.upstream(tempoSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, handoffTimeout)
	defer cancel()
	now := m.now()
	start, end := unixSeconds(timeRange{start: now.Add(-5 * time.Minute), end: now})
	name := traceQLEscaper.Replace(service)
	query := `{ resource.service.name = "` + name + `" } > { resource.service.name != "` + name + `" } | select(resource.service.name)`
	params := url.Values{"q": {query}, "start": {start}, "end": {end}, "limit": {strconv.Itoa(handoffTraces)}, "spss": {"10"}}
	var resp struct {
		Traces []struct {
			SpanSet struct {
				Spans []struct {
					Attributes []otlpAttr `json:"attributes"`
				} `json:"spans"`
			} `json:"spanSet"`
			SpanSets []struct {
				Spans []struct {
					Attributes []otlpAttr `json:"attributes"`
				} `json:"spans"`
			} `json:"spanSets"`
		} `json:"traces"`
	}
	if err := m.getJSON(ctx, base, "/api/search", params, &resp); err != nil {
		return nil, m.upstream(tempoSource, err)
	}
	seen := map[string]bool{}
	var children []string
	for _, trace := range resp.Traces {
		for _, set := range append(trace.SpanSets, trace.SpanSet) {
			for _, span := range set.Spans {
				for _, attr := range span.Attributes {
					if attr.Key == "service.name" {
						child := attr.Value.text()
						if child != "" && child != service && !seen[child] {
							seen[child] = true
							children = append(children, child)
						}
					}
				}
			}
		}
	}
	sort.Strings(children)
	return children, nil
}

// Overloaded says whether err is a timeout or a 5xx from the trace store: a reason to back off.
func Overloaded(err error) bool {
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return true
	}
	var status *statusError
	return errors.As(err, &status) && status.status/100 == 5
}

// ServiceHosts returns which hosts each service had spans from in the last 5 minutes.
func (m *Module) ServiceHosts(ctx context.Context) ([]ServiceHost, error) {
	prom, base, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	trace := m.traceMetricProbe(ctx, prom, base)
	query := fmt.Sprintf(`group by (%s, host_name) (last_over_time(%s{host_name!=""}[5m]))`, trace.serviceDims(), trace.span.requests)
	vector, _, err := m.instantVector(ctx, prom, query, m.now())
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	out := []ServiceHost{}
	for _, s := range vector {
		id, host := trace.identity(s.Metric), string(s.Metric["host_name"])
		if id.name != "" && host != "" {
			out = append(out, ServiceHost{Service: id.name, Namespace: id.namespace, Environment: id.environment, Host: host})
		}
	}
	return out, nil
}

// ServiceWorkloads returns which Kubernetes workload each service had spans from in the last 5
// minutes. A Tempo that does not record the k8s dimensions has no such series: the answer is empty.
func (m *Module) ServiceWorkloads(ctx context.Context) ([]ServiceWorkload, error) {
	prom, base, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	trace := m.traceMetricProbe(ctx, prom, base)
	query := fmt.Sprintf(`group by (%s, k8s_cluster_name, k8s_namespace_name, k8s_deployment_name, k8s_statefulset_name, k8s_daemonset_name) (last_over_time(%s{k8s_namespace_name!=""}[5m]))`, trace.serviceDims(), trace.span.requests)
	vector, _, err := m.instantVector(ctx, prom, query, m.now())
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	out := []ServiceWorkload{}
	for _, s := range vector {
		id := trace.identity(s.Metric)
		l := func(name model.LabelName) string { return string(s.Metric[name]) }
		if id.name == "" {
			continue
		}
		out = append(out, ServiceWorkload{Service: id.name, Namespace: id.namespace, Environment: id.environment,
			Cluster: l("k8s_cluster_name"), KubeNamespace: l("k8s_namespace_name"),
			Deployment: l("k8s_deployment_name"), StatefulSet: l("k8s_statefulset_name"), DaemonSet: l("k8s_daemonset_name")})
	}
	return out, nil
}
