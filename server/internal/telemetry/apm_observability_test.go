package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
)

func TestAPMEdgesForService(t *testing.T) {
	q := url.Values{"service": {"ledger"}, "namespace": {"shop"}, "environment": {"prod"}}
	s, err := apmSelect(q, "edges")
	if err != nil {
		t.Fatal(err)
	}
	for _, buckets := range []bool{true, false} {
		expr := s.aggregate("metric", "", "increase", 60, 0, buckets)
		for _, side := range []string{"client", "server"} {
			match := side + `="ledger",` + side + `_service_namespace="shop",` + side + `_deployment_environment="prod"`
			if !strings.Contains(expr, match) || strings.Count(expr, " or ") != 1 || strings.Contains(expr, ",le)") != buckets {
				t.Fatal(expr)
			}
		}
	}
	for _, key := range []string{"client", "server", "endpoint", "instance"} {
		q.Set(key, "other")
		if _, err := apmSelect(q, "edges"); err == nil {
			t.Fatalf("accepted conflicting %s", key)
		}
		q.Del(key)
	}
}

func TestApmLatencyHistoricalSummaryIncludesScopedBaseline(t *testing.T) {
	const start, end = "1769999940", "1770000000"
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = r.ParseForm()
		q := r.Form.Get("query")
		if strings.HasPrefix(q, traceProbePrefix) {
			fmt.Fprint(w, promVector())
			return
		}
		for _, fragment := range []string{`service="checkout"`, `service_namespace="shop"`, `deployment_environment="prod"`, "[60s]"} {
			if !strings.Contains(q, fragment) {
				t.Errorf("missing %q in %s", fragment, q)
			}
		}
		if r.URL.Path == "/api/v1/query_range" {
			if r.Form.Get("start") != end || r.Form.Get("end") != end || r.Form.Get("step") != "60" {
				t.Errorf("summary evaluation = %v", r.Form)
			}
			result := "[]"
			switch {
			case strings.Contains(q, "histogram_quantile(0.99"):
				result = `[{"metric":{},"values":[[1770000000,"250"]]}]`
			case strings.HasPrefix(q, "sum by () (increase("):
				result = `[{"metric":{},"values":[[1770000000,"600"]]}]`
			}
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":%s}}`, result)
			return
		}
		if !strings.HasPrefix(r.Form.Get("time"), end) || !strings.Contains(q, "offset 1d") {
			t.Errorf("baseline evaluation = %v", r.Form)
		}
		if strings.Contains(q, "histogram_quantile") {
			fmt.Fprint(w, promVector())
		} else {
			fmt.Fprint(w, promVector(promSample(10, "day", "0"), promSample(5, "day", "1")))
		}
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/apm/latency?service=checkout&namespace=shop&environment=prod&summary=1&baseline=1&start="+start+"&end="+end, nil)
	m.apmLatency(w, r, auth.User{})
	var got struct {
		Window   [2]int64
		Step     int
		Series   map[string][][2]float64
		Baseline []apmBaselineRow
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("summary response %d: %s", w.Code, w.Body)
	}
	if got.Window != [2]int64{1769999940000, 1770000000000} || got.Step != 60 || len(got.Series["p95_ms"]) != 0 ||
		len(got.Series["requests"]) != 1 || got.Series["requests"][0][1] != 600 ||
		len(got.Series["p99_ms"]) != 1 || got.Series["p99_ms"][0][1] != 250 ||
		len(got.Baseline) != 3 || got.Baseline[0].Change == nil || *got.Baseline[0].Change != 1 || got.Baseline[2].Current != nil {
		t.Fatalf("summary = %+v", got)
	}
}

func TestApmLatencyKeepsSummaryWhenBaselineFails(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = r.ParseForm()
		switch {
		case strings.HasPrefix(r.Form.Get("query"), traceProbePrefix):
			fmt.Fprint(w, promVector())
		case r.URL.Path == "/api/v1/query_range":
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"status":"error","errorType":"unavailable","error":"upstream unavailable"}`)
		}
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	w := call(m.apmLatency, "/apm/latency?service=checkout&summary=1&baseline=1")
	got := decode(t, w)
	warnings, ok := got["warnings"].([]any)
	if w.Code != http.StatusOK || got["baseline"] != nil || got["series"] == nil || !ok ||
		len(warnings) != 1 || warnings[0] != apmBaselineUnavailable {
		t.Fatalf("summary response %d: %s", w.Code, w.Body)
	}
}

func TestTraceSearchPreservesHeatmapDurationBounds(t *testing.T) {
	q := url.Values{"service": {"checkout"}, "duration_scope": {"span"}, "max_duration_ms": {"0.25"}}
	minimum, err := parseTraceDuration("0.1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := traceSearchQuery(q, "", minimum)
	if want := `{ resource.service.name = "checkout" && duration > 100000ns && duration <= 250000ns }`; err != nil || got != want {
		t.Fatalf("trace query = %q, %v; want %q", got, err, want)
	}
}

func TestApmProfilesFallsBackWhenLabelDiscoveryFails(t *testing.T) {
	const cpu = "process_cpu:cpu:nanoseconds:cpu:nanoseconds"
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"bad request", http.StatusBadRequest},
		{"unavailable", http.StatusServiceUnavailable},
		{"timeout", 0},
		{"canceled", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case pyroscopeQuerier + "LabelNames":
					_, _ = io.Copy(io.Discard, r.Body)
					if tc.name == "canceled" {
						cancel()
						return
					}
					if tc.status != 0 {
						w.WriteHeader(tc.status)
						return
					}
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
					}
				case pyroscopeQuerier + "SelectMergeStacktraces":
					var req struct{ LabelSelector string }
					_ = json.NewDecoder(r.Body).Decode(&req)
					if tc.name == "canceled" || req.LabelSelector != `{service_name="checkout"}` {
						t.Errorf("unexpected profile request: %+v", req)
					}
					fmt.Fprint(w, `{"flamegraph":{"names":["total","work"],"levels":[{"values":["0","7","0","0"]},{"values":["0","7","7","1"]}],"total":"7"}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			m := newModule("", "", "")
			m.timeout = 900 * time.Millisecond
			m.apm.Profiles = config.Profiles{Provider: "pyroscope", URL: upstream.URL, ServiceLabel: "service_name", ProfileType: cpu}
			req := httptest.NewRequest(http.MethodGet, "/apm/profiles?service=checkout&namespace=shop&environment=prod&summary=1", nil)
			w := httptest.NewRecorder()
			m.apmProfiles(w, req.WithContext(ctx), auth.User{})
			if tc.name == "canceled" {
				if w.Body.Len() != 0 {
					t.Fatalf("canceled request wrote a response: %s", w.Body)
				}
				return
			}
			got := decode(t, w)
			warnings, ok := got["warnings"].([]any)
			if w.Code != http.StatusOK || got["aggregation_scope"] != "service" || got["has_data"] != true ||
				!ok || len(warnings) != 1 || warnings[0] != apmProfileLabelsUnavailable {
				t.Fatalf("profile response %d: %s", w.Code, w.Body)
			}
		})
	}
}

func TestApmProfilesUsesDefaultTypeAndDiscoveredIdentity(t *testing.T) {
	const cpu = "process_cpu:cpu:nanoseconds:cpu:nanoseconds"
	const heap = "memory:alloc_space:bytes:space:bytes"
	for _, tc := range []struct {
		name, provider, serviceLabel, labels, env, scope, selector string
		summary                                                    bool
	}{
		{"prod", "pyroscope", "service_name", `{"names":["service_namespace","deployment_environment_name"]}`, "prod", "identity", `{service_name="checkout",service_namespace="shop",deployment_environment_name="prod"}`, false},
		{"test", "pyroscope", "service_name", `{"names":["service_namespace","deployment_environment_name"]}`, "test", "identity", `{service_name="checkout",service_namespace="shop",deployment_environment_name="test"}`, true},
		{"name only", "pyroscope", "service_name", `{"names":["service_name"]}`, "prod", "service", `{service_name="checkout"}`, false},
		{"parca", "parca", "job", `{"labelNames":["namespace","env"]}`, "prod", "identity", `{job="checkout",namespace="shop",env="prod"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profileType := cpu
			if tc.name == "test" {
				profileType = heap
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case pyroscopeQuerier + "LabelNames", "/api/profiles/labels":
					if tc.provider == "pyroscope" {
						var req struct{ Matchers []string }
						_ = json.NewDecoder(r.Body).Decode(&req)
						if len(req.Matchers) != 1 || !strings.Contains(req.Matchers[0], "__profile_type__="+fmt.Sprintf("%q", profileType)) {
							t.Errorf("Pyroscope label query = %v", req.Matchers)
						}
					}
					fmt.Fprint(w, tc.labels)
				case pyroscopeQuerier + "ProfileTypes":
					fmt.Fprintf(w, `{"profileTypes":[{"ID":%q},{"ID":%q}]}`, cpu, heap)
				case "/api/profiles/types":
					fmt.Fprint(w, `{"types":[{"name":"memory","sampleType":"alloc_space","sampleUnit":"bytes","periodType":"space","periodUnit":"bytes"}]}`)
				case pyroscopeQuerier + "SelectMergeStacktraces":
					var req struct {
						LabelSelector string
						ProfileTypeID string
						MaxNodes      int
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					if req.LabelSelector != tc.selector || req.ProfileTypeID != profileType || (req.MaxNodes == 200) != tc.summary {
						t.Errorf("Pyroscope profile request = %+v", req)
					}
					fmt.Fprint(w, `{"flamegraph":{"names":["total","work"],"levels":[{"values":["0","7","0","0"]},{"values":["0","7","7","1"]}],"total":"7"}}`)
				case "/api/profiles/query":
					q := r.URL.Query()
					if q.Get("merge.query") != cpu+tc.selector || q.Get("report_type") != "REPORT_TYPE_FLAMEGRAPH_TABLE" {
						t.Errorf("Parca profile request = %v", q)
					}
					fmt.Fprint(w, `{"total":"7","flamegraph":{"root":{"cumulative":"7","children":[{"meta":{"function":{"name":"work"}},"cumulative":"7"}]}}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			m := newModule("", "", "")
			m.apm.Profiles = config.Profiles{Provider: tc.provider, URL: upstream.URL, ServiceLabel: tc.serviceLabel, ProfileType: cpu}
			q := url.Values{"service": {"checkout"}, "namespace": {"shop"}, "environment": {tc.env}}
			if profileType != cpu {
				q.Set("profile_type", profileType)
			}
			if tc.summary {
				q.Set("summary", "1")
			}
			w := httptest.NewRecorder()
			m.apmProfiles(w, httptest.NewRequest(http.MethodGet, "/apm/profiles?"+q.Encode(), nil), auth.User{})
			var got struct {
				Scope    string          `json:"aggregation_scope"`
				Type     string          `json:"profile_type"`
				Types    []string        `json:"profile_types"`
				Graph    json.RawMessage `json:"flamegraph"`
				Hotspots []profileFrame
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
				t.Fatalf("profile response %d: %s", w.Code, w.Body)
			}
			if got.Scope != tc.scope || got.Type != profileType ||
				(tc.summary && (string(got.Graph) != "null" || len(got.Hotspots) != 1)) ||
				(!tc.summary && (!strings.Contains(string(got.Graph), "work") || strings.Join(got.Types, ",") != cpu+","+heap)) {
				t.Fatalf("profile response = %s", w.Body)
			}
		})
	}
}

func TestApmLatencyIncidentWindows(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = r.ParseForm()
		q := r.Form.Get("query")
		if strings.HasPrefix(q, traceProbePrefix) {
			fmt.Fprint(w, promVector())
			return
		}
		if r.Form.Get("start") != "1770000000" || r.Form.Get("end") != "1770000300" || r.Form.Get("step") != "300" || !strings.Contains(q, "[300s]") {
			t.Errorf("incident windows: %v", r.Form)
		}
		result := "[]"
		switch {
		case strings.Contains(q, "histogram_quantile(0.95"):
			result = `[{"metric":{},"values":[[1770000300,"420"]]}]`
		case strings.Contains(q, " unless "):
			result = `[{"metric":{},"values":[[1770000000,"0"],[1770000300,"0.15"]]}]`
		case strings.HasPrefix(q, "sum by () (increase("):
			result = `[{"metric":{},"values":[[1770000000,"600"],[1770000300,"300"]]}]`
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":%s}}`, result)
	}))
	defer prom.Close()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/apm/latency?service=checkout&summary=0&step=300&start=1769999700&end=1770000300", nil)
	newModule(prom.URL, "", "").apmLatency(w, r, auth.User{})
	var got struct {
		Step   int
		Series map[string][][2]float64
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("latency %d: %s", w.Code, w.Body)
	}
	requests, errors, p95 := got.Series["requests"], got.Series["error_rate"], got.Series["p95_ms"]
	if got.Step != 300 || len(requests) != 2 || requests[0] != [2]float64{1770000000000, 600} || requests[1] != [2]float64{1770000300000, 300} || len(errors) != 2 || errors[0][1] != 0 || errors[1][1] != 0.15 || len(p95) != 1 || p95[0] != [2]float64{1770000300000, 420} {
		t.Fatalf("incident RED: %+v", got)
	}
}
