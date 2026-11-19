package telemetry

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"sync"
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
	Name        string
	Namespace   string
	Environment string
	Source      string   // "traces", "scrape" or "logs"
	Status      string   // "ok", "degraded", "down", "idle", "unknown", "untraced"
	RPS         *float64 // nil when unknown
	ErrorRate   *float64
	P99Seconds  *float64
	Instances   *int // service.instance.id values seen; nil when unknown
	// DownDependencies names the callees that are down, which degrade an otherwise healthy service.
	DownDependencies []string
}

// GraphEdge is one edge of Tempo's service graph that carried calls within the last 5 minutes.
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

// Services judges every known service now, over the default one-hour range of the overview.
func (m *Module) Services(ctx context.Context) ([]ServiceState, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	end := m.now()
	data, err := m.fetchServices(ctx, prom, timeRange{start: end.Add(-time.Hour), end: end}, false)
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	items, components, _ := m.assembleServices(data)
	out := make([]ServiceState, 0, len(items)+len(components))
	for _, item := range items {
		var down []string
		for _, dep := range item.Dependencies {
			if dep.Status == statusDown {
				down = append(down, dep.Name)
			}
		}
		out = append(out, ServiceState{
			Name: item.Name, Namespace: item.Namespace, Environment: item.Environment, Source: item.Source,
			Status: item.Status, RPS: item.RPS, ErrorRate: item.ErrorRate, P99Seconds: item.P99Seconds, Instances: item.Instances, DownDependencies: down,
		})
	}
	for _, c := range components {
		out = append(out, ServiceState{Name: c.Name, Environment: c.Environment, Source: c.source(), Status: statusUntraced})
	}
	return out, nil
}

// ServiceGraph returns the service graph edges with calls in the last 5 minutes.
func (m *Module) ServiceGraph(ctx context.Context) ([]GraphEdge, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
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
	const by = `sum by (client, client_service_namespace, client_deployment_environment, server, server_service_namespace, server_deployment_environment, connection_type, virtual_node, client_db_system, client_server_address, client_server_port) (rate(%s[5m]))`
	at := m.now()
	var total, failed model.Vector
	group, gctx := errgroup.WithContext(ctx)
	for query, into := range map[string]*model.Vector{
		fmt.Sprintf(by, "traces_service_graph_request_total"):        &total,
		fmt.Sprintf(by, "traces_service_graph_request_failed_total"): &failed,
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
	failedRate := map[key]float64{}
	for _, s := range failed {
		if v := float64(s.Value); !math.IsNaN(v) {
			failedRate[keyOf(s)] = v
		}
	}
	out := []GraphEdge{}
	for _, s := range total {
		rate := float64(s.Value)
		if math.IsNaN(rate) || rate <= 0 {
			continue
		}
		k := keyOf(s)
		port, _ := strconv.Atoi(k.serverPort)
		out = append(out, GraphEdge{Client: k.client, ClientNamespace: k.clientNamespace, ClientEnvironment: k.clientEnvironment,
			Server: k.server, ServerNamespace: k.serverNamespace, ServerEnvironment: k.serverEnvironment,
			ConnectionType: k.connectionType, VirtualNode: k.virtualNode, DBSystem: k.dbSystem,
			ServerAddress: k.serverAddress, ServerPort: port, Rate: rate, FailedRate: failedRate[k]})
	}
	return out, nil
}

const (
	maxHandoffServices = 50
	handoffConcurrency = 4
	handoffTraces      = 20
)

// ServerHandoffs returns the calls a traced service hands on without a client span of its own: a
// server span of another service directly under one of its server spans within the last 5 minutes
// (a reverse proxy such as nginx or an ingress, whose calls Tempo's service graph leaves out).
// services are the traced service names to look at; at most maxHandoffServices of them, in order.
func (m *Module) ServerHandoffs(ctx context.Context, services []string) ([]GraphEdge, error) {
	base, err := m.baseURL(tempoSource)
	if err != nil {
		return nil, m.upstream(tempoSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	now := m.now()
	start, end := unixSeconds(timeRange{start: now.Add(-5 * time.Minute), end: now})
	group, gctx := errgroup.WithContext(ctx)
	group.SetLimit(handoffConcurrency)
	seen := map[string]bool{}
	var out []GraphEdge
	var mu sync.Mutex
	for _, service := range services {
		if service == "" || seen[service] {
			continue
		}
		seen[service] = true
		group.Go(func() error {
			name := traceQLEscaper.Replace(service)
			query := `{ resource.service.name = "` + name + `" && kind = server } > { kind = server && resource.service.name != "` + name + `" } | select(resource.service.name)`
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
			if err := m.getJSON(gctx, base, "/api/search", params, &resp); err != nil {
				return err
			}
			children := map[string]bool{}
			for _, trace := range resp.Traces {
				for _, set := range append(trace.SpanSets, trace.SpanSet) {
					for _, span := range set.Spans {
						for _, attr := range span.Attributes {
							if attr.Key == "service.name" {
								child := attr.Value.text()
								if child != "" && child != service {
									children[child] = true
								}
							}
						}
					}
				}
			}
			mu.Lock()
			for child := range children {
				out = append(out, GraphEdge{Client: service, Server: child})
			}
			mu.Unlock()
			return nil
		})
		if len(seen) == maxHandoffServices {
			break
		}
	}
	if err := group.Wait(); err != nil {
		return nil, m.upstream(tempoSource, err)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Client == out[j].Client {
			return out[i].Server < out[j].Server
		}
		return out[i].Client < out[j].Client
	})
	return out, nil
}

// ServiceHosts returns which hosts each service had spans from in the last 5 minutes.
func (m *Module) ServiceHosts(ctx context.Context) ([]ServiceHost, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	vector, _, err := m.instantVector(ctx, prom, `group by (service, service_namespace, deployment_environment, host_name) (last_over_time(traces_spanmetrics_calls_total{host_name!=""}[5m]))`, m.now())
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	out := []ServiceHost{}
	for _, s := range vector {
		id, host := identity(s.Metric), string(s.Metric["host_name"])
		if id.name != "" && host != "" {
			out = append(out, ServiceHost{Service: id.name, Namespace: id.namespace, Environment: id.environment, Host: host})
		}
	}
	return out, nil
}

// ServiceWorkloads returns which Kubernetes workload each service had spans from in the last 5
// minutes. A Tempo that does not record the k8s dimensions has no such series: the answer is empty.
func (m *Module) ServiceWorkloads(ctx context.Context) ([]ServiceWorkload, error) {
	prom, _, err := m.promAPI()
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	vector, _, err := m.instantVector(ctx, prom, `group by (service, service_namespace, deployment_environment, k8s_cluster_name, k8s_namespace_name, k8s_deployment_name, k8s_statefulset_name, k8s_daemonset_name) (last_over_time(traces_spanmetrics_calls_total{k8s_namespace_name!=""}[5m]))`, m.now())
	if err != nil {
		return nil, m.upstream(prometheusSource, err)
	}
	out := []ServiceWorkload{}
	for _, s := range vector {
		id := identity(s.Metric)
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
