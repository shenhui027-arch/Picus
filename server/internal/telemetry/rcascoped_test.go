package telemetry

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"picus/internal/config"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/model"

	"picus/internal/rca"
	"picus/internal/rcaeval"
)

func TestRCAAnomaliesApplyScope(t *testing.T) {
	prod := RCAScope{Namespace: "shop", Environment: "prod"}
	staging := RCAScope{Namespace: "shop", Environment: "staging"}
	both := []RCAScope{prod, staging}
	namespaces := []RCAScope{prod, {Namespace: "other", Environment: "prod"}}
	ledgerOnly := []string{"ledger"}
	withDatabase := []string{"ledger", "mysql"}
	for _, tc := range []struct {
		name          string
		observed      []RCAScope
		requested     RCAScope
		scoped        *RCAScope
		ambiguous     bool
		anomalous     bool
		p99Incomplete bool
		rejectScopes  bool
		allServices   bool
		callees       []string
	}{
		{name: "prod", observed: both, requested: RCAScope{Environment: " prod "}, scoped: &RCAScope{Environment: "prod"}, anomalous: true, callees: withDatabase},
		{name: "prod and shop", observed: both, requested: prod, scoped: &prod, anomalous: true, callees: withDatabase},
		{name: "staging", observed: both, requested: RCAScope{Environment: "staging"}, scoped: &RCAScope{Environment: "staging"}, callees: ledgerOnly},
		{name: "mixed environments", observed: both, ambiguous: true, anomalous: true, p99Incomplete: true, callees: withDatabase},
		{name: "mixed namespaces", observed: namespaces, requested: RCAScope{Environment: "prod"}, scoped: &RCAScope{Environment: "prod"}, ambiguous: true, anomalous: true, p99Incomplete: true, callees: withDatabase},
		{name: "selected namespace", observed: namespaces, requested: prod, scoped: &prod, anomalous: true, callees: withDatabase},
		{name: "single environment", observed: []RCAScope{prod}, anomalous: true, callees: withDatabase},
		{name: "no scope labels", observed: []RCAScope{{}}, anomalous: true, callees: withDatabase},
		{name: "requested environment without scope labels", observed: []RCAScope{{}}, requested: RCAScope{Environment: "prod"}, anomalous: true, callees: withDatabase},
		{name: "scope query failed", observed: both, requested: staging, rejectScopes: true, callees: ledgerOnly},
		{name: "environment for all services", observed: both, requested: RCAScope{Environment: "prod"}, scoped: &RCAScope{Environment: "prod"}, allServices: true, anomalous: true, callees: withDatabase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end := fixedNow
			start := end.Add(-10 * time.Minute)
			evaluator := rcaeval.PrometheusOf(scopedMetricSamples(start, end, tc.observed)...)
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.rejectScopes && r.URL.Path == "/api/v1/query_range" && strings.HasPrefix(r.FormValue("query"), "group by (service, service_namespace,") {
					http.Error(w, "scope query rejected", http.StatusServiceUnavailable)
					return
				}
				evaluator.ServeHTTP(w, r)
			}))
			defer prom.Close()
			params := url.Values{"start": {strconv.FormatInt(start.Unix(), 10)}, "end": {strconv.FormatInt(end.Unix(), 10)}}
			if tc.requested.Namespace != "" {
				params.Set("namespace", tc.requested.Namespace)
			}
			if tc.requested.Environment != "" {
				params.Set("environment", tc.requested.Environment)
			}
			if !tc.allServices {
				params.Set("service", "payments")
			}
			rec := call(newModule(prom.URL, closedServerURL(), closedServerURL()).rcaAnomalies,
				"/api/v1/telemetry/rca/anomalies?"+params.Encode())
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var got RCAAnomaliesResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			wire := decode(t, rec)
			_, hasAmbiguous := wire["ambiguous"]
			paymentsAmbiguous := slices.ContainsFunc(got.Ambiguous, func(c RCAScopeConflict) bool { return c.Service == "payments" })
			if hasAmbiguous != tc.ambiguous || paymentsAmbiguous != tc.ambiguous {
				t.Errorf("ambiguous = %+v (present %v), want payments ambiguous = %v", got.Ambiguous, hasAmbiguous, tc.ambiguous)
			}
			if _, present := wire["scoped"]; present != (tc.scoped != nil) || !reflect.DeepEqual(got.Scoped, tc.scoped) {
				t.Errorf("scoped = %v, want %+v", wire["scoped"], tc.scoped)
			}
			var names, callees []string
			var errorStatus string
			for _, service := range got.Services {
				names = append(names, service.Name)
				if service.Name == "payments" {
					for _, metric := range service.Metrics {
						if metric.Metric == "error_rate" {
							errorStatus = metric.Onset.Status
						}
					}
				}
			}
			if errorStatus != rca.StatusNormal && errorStatus != rca.StatusAnomalous || (errorStatus == rca.StatusAnomalous) != tc.anomalous {
				t.Errorf("payments error_rate status = %q, want anomalous = %v", errorStatus, tc.anomalous)
			}
			wantNames := append(slices.Clone(tc.callees), "payments")
			if !slices.Equal(names, wantNames) {
				t.Errorf("services = %v, want %v", names, wantNames)
			}
			for _, edge := range got.Edges {
				if edge.Client != "payments" || edge.Server == "mysql" && edge.ConnectionType != "database" {
					t.Errorf("unexpected edge: %+v", edge)
				}
				callees = append(callees, edge.Server)
			}
			if !slices.Equal(callees, tc.callees) {
				t.Errorf("callees = %v, want %v", callees, tc.callees)
			}
			const p99Note = "p99：同名服务有多个兼容作用域，P99 只取其中一条"
			if slices.Contains(got.Budget.Incomplete, p99Note) != tc.p99Incomplete {
				t.Errorf("budget incomplete = %v, want P99 note = %v", got.Budget.Incomplete, tc.p99Incomplete)
			}
		})
	}
}

func scopedMetricSamples(start, end time.Time, scopes []RCAScope) []rcaeval.Samples {
	var times []time.Time
	var traffic, steady, surge []float64
	for at := start.Add(-time.Hour); !at.After(end); at = at.Add(15 * time.Second) {
		i := len(times)
		times = append(times, at)
		traffic = append(traffic, float64(i*300))
		steady = append(steady, float64(i))
		faultTicks := max(0, int(at.Sub(start)/(15*time.Second)))
		surge = append(surge, float64(i+faultTicks*150))
	}
	var data []rcaeval.Samples
	add := func(labels []string, values []float64) {
		data = append(data, rcaeval.Samples{Labels: labels, Times: times, Values: values})
	}
	labelsOf := func(prefix string, scope RCAScope) []string {
		var labels []string
		if scope.Namespace != "" {
			labels = append(labels, prefix+"service_namespace", scope.Namespace)
		}
		if scope.Environment != "" {
			labels = append(labels, prefix+"deployment_environment", scope.Environment)
		}
		return labels
	}
	addSpans := func(service string, scope RCAScope, failures []float64) {
		labels := append([]string{"service", service, "span_kind", "SPAN_KIND_SERVER"}, labelsOf("", scope)...)
		add(append([]string{"__name__", "traces_spanmetrics_calls_total", "status_code", "STATUS_CODE_UNSET"}, labels...), traffic)
		add(append([]string{"__name__", "traces_spanmetrics_calls_total", "status_code", "STATUS_CODE_ERROR"}, labels...), failures)
		for _, le := range []string{"0.1", "+Inf"} {
			add(append([]string{"__name__", "traces_spanmetrics_latency_bucket", "le", le}, labels...), traffic)
		}
	}
	seenEnv := map[string]bool{}
	for _, scope := range scopes {
		ledger := RCAScope{Environment: scope.Environment}
		if scope.Namespace != "" {
			ledger.Namespace = "accounting"
		}
		fails := steady
		if scope == (RCAScope{}) || scope == (RCAScope{Namespace: "shop", Environment: "prod"}) {
			fails = surge
			database := []string{"__name__", "traces_service_graph_request_total", "client", "payments", "server", "mysql", "connection_type", "database", "virtual_node", "server"}
			add(append(database, labelsOf("client_", scope)...), traffic)
		}
		addSpans("payments", scope, fails)
		if !seenEnv[scope.Environment] {
			addSpans("ledger", ledger, steady)
			seenEnv[scope.Environment] = true
		}
		edge := []string{"__name__", "traces_service_graph_request_total", "client", "payments", "server", "ledger"}
		edge = append(edge, labelsOf("client_", scope)...)
		add(append(edge, labelsOf("server_", ledger)...), traffic)
	}
	return data
}

func TestRCASelectAndMergeMetricScopes(t *testing.T) {
	stream := func(metric model.Metric, values ...model.SampleValue) *model.SampleStream {
		out := &model.SampleStream{Metric: metric}
		for i, value := range values {
			out.Values = append(out.Values, model.SamplePair{Timestamp: model.Time(i), Value: value})
		}
		return out
	}
	prod := RCAScope{Environment: "prod"}
	shop := RCAScope{Namespace: "shop", Environment: "prod"}
	known := map[string]RCAScope{"payments": shop, "ledger": {Namespace: "accounting", Environment: "prod"}}
	payment := model.Metric{"service": "payments"}
	prodRows := stream(model.Metric{"service": "payments", "service_namespace": "shop", "deployment_environment": "prod"}, 2, model.SampleValue(math.NaN()), 4)
	stagingRows := stream(model.Metric{"service": "payments", "service_namespace": "shop", "deployment_environment": "staging"}, 3, 6)
	noEnvRows := stream(payment, 20, 30)
	database := model.Metric{"client": "payments", "server": "mysql", "connection_type": "database"}
	databaseRow := stream(model.Metric{"client": "payments", "server": "mysql", "connection_type": "database", "client_deployment_environment": "prod"}, 2)
	ledger := model.Metric{"client": "payments", "server": "ledger"}
	graphRows := model.Matrix{
		stream(model.Metric{"client": "payments", "server": "ledger", "client_service_namespace": "shop", "server_service_namespace": "accounting", "client_deployment_environment": "prod", "server_deployment_environment": "prod"}, 3),
		stream(model.Metric{"client": "payments", "server": "ledger", "client_service_namespace": "other", "server_service_namespace": "accounting", "client_deployment_environment": "prod", "server_deployment_environment": "prod"}, 5),
		stream(model.Metric{"client": "payments", "server": "ledger", "client_service_namespace": "shop", "server_service_namespace": "accounting", "client_deployment_environment": "prod", "server_deployment_environment": "staging"}, 11),
		stream(model.Metric{"client": "payments", "server": "ledger", "client_service_namespace": "shop", "server_service_namespace": "accounting", "client_deployment_environment": "prod"}, 13),
	}
	trace := newModule("", "", "").traceMetricProbe(t.Context(), nil, config.Component{})
	for _, tc := range []struct {
		name, id   string
		requested  RCAScope
		matrix     model.Matrix
		want       model.Matrix
		partialP99 bool
	}{
		{"unscoped sums by original labels", "requests", RCAScope{}, model.Matrix{prodRows, stagingRows}, model.Matrix{stream(payment, 5, 6, 4)}, false},
		{"mismatched and missing environments drop", "requests", prod, model.Matrix{stream(prodRows.Metric, 2, 4), stagingRows, noEnvRows}, model.Matrix{stream(payment, 2, 4)}, false},
		{"unlabeled virtual node survives", "edge_requests", prod, model.Matrix{databaseRow}, model.Matrix{stream(database, 2)}, false},
		{"both environments and only alert namespace match", "edge_requests", shop, graphRows, model.Matrix{stream(ledger, 3)}, false},
		{"incoming requires compatible caller environment", "incoming_requests", shop, model.Matrix{
			stream(model.Metric{"server": "ledger", "server_deployment_environment": "prod", "server_service_namespace": "accounting"}, 2),
			stream(model.Metric{"server": "ledger", "server_deployment_environment": "staging", "server_service_namespace": "accounting"}, 3),
			stream(model.Metric{"server": "ledger", "server_deployment_environment": "prod", "client_deployment_environment": "staging"}, 7),
		}, model.Matrix{stream(model.Metric{"server": "ledger"}, 2)}, false},
		{"application uses ordered scope labels", "process_memory", prod, model.Matrix{
			stream(model.Metric{"service_name": "payments", "deployment_environment_name": "prod"}, 20),
			stream(model.Metric{"service_name": "payments", "deployment_environment": "staging", "deployment_environment_name": "prod"}, 30),
		}, model.Matrix{stream(model.Metric{"service_name": "payments"}, 20)}, false},
		{"presence groups stay one", "hosts", prod, model.Matrix{
			stream(model.Metric{"service": "payments", "host_name": "host-a", "deployment_environment": "prod", "service_namespace": "shop"}, 1, 1),
			stream(model.Metric{"service": "payments", "host_name": "host-a", "deployment_environment": "prod", "service_namespace": "other"}, 1, 1, 1),
		}, model.Matrix{stream(model.Metric{"service": "payments", "host_name": "host-a"}, 1, 1, 1)}, false},
		{"quantile keeps the most samples", "p99", RCAScope{}, model.Matrix{prodRows, stagingRows, stream(payment, 7, 8, 9)}, model.Matrix{stream(payment, 7, 8, 9)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queries := activeDialects.Load().rcaQueries(nil, nil, trace, nil, tc.requested)
			index := slices.IndexFunc(queries, func(q rcaMetricQuery) bool { return q.id == tc.id })
			if index < 0 {
				t.Fatalf("missing query %s", tc.id)
			}
			q := queries[index]
			if q.id == "incoming_requests" && !slices.Contains(q.scopeLabels, "client_deployment_environment") {
				t.Fatalf("caller environment lost before filtering: %s", q.query)
			}
			q.matrix = tc.matrix
			filter := rcaScopeFilter{alert: "payments", want: tc.requested, known: known}
			q.matrix = filter.selectSeries(q)
			got, partial := rcaMergeMetricScopes(q)
			if !reflect.DeepEqual(got, tc.want) || partial != tc.partialP99 {
				t.Errorf("merged = %v, P99 incomplete = %v, want %v, %v", got, partial, tc.want, tc.partialP99)
			}
		})
	}
}
