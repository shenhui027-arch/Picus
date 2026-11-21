package rcaeval

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/logeval"
)

func TestTwinScenarios(t *testing.T) {
	if len(Names()) != 30 || slices.Contains(Names(), "s01") || slices.Contains(Names(), "s02") {
		t.Fatalf("unexpected single-environment classes: %v", Names())
	}
	for _, name := range TwinNames() {
		for _, seed := range Seeds {
			t.Run(fmt.Sprintf("%s/%d", name, seed), func(t *testing.T) {
				t.Parallel()
				sc := Build(name, seed, testEnd)
				checkScenario(t, &sc)
				checkTwin(t, &sc)
			})
		}
	}
}

func checkTwin(t *testing.T, sc *Scenario) {
	t.Helper()
	twin := sc.Twin
	if twin == nil || len(twin.FaultyOnly) == 0 || twin.FaultText == "" {
		t.Fatalf("missing twin truth: %+v", twin)
	}
	faulty, healthy := environment, staging
	if sc.Seed%2 == 0 {
		faulty, healthy = staging, environment
	}
	if sc.AlertEnvironment != faulty || twin.Environment != healthy {
		t.Errorf("faulty/healthy environments = %s/%s, want %s/%s", sc.AlertEnvironment, twin.Environment, faulty, healthy)
	}
	if (sc.AlertNamespace == twin.Namespace) != (sc.Name == "s01") {
		t.Errorf("unexpected namespaces %q / %q", sc.AlertNamespace, twin.Namespace)
	}
	if len(sc.Faults) != 1 || sc.Faults[0].Target != sc.RootObject || sc.Faults[0].Environment != faulty ||
		sc.Faults[0].Kind != fDeploy || sc.Faults[0].Effect != "error" {
		t.Errorf("unexpected faults: %+v", sc.Faults)
	}
	scope := serviceScope()
	nsLabel, envLabel := scope.Namespace.Labels[0], scope.Environment.Labels[0]
	namespaces := map[string]string{faulty: sc.AlertNamespace, healthy: twin.Namespace}

	for env, ns := range namespaces {
		for _, name := range []string{sc.AlertService, sc.RootObject} {
			if !slices.ContainsFunc(sc.metrics.byName["traces_spanmetrics_calls_total"], func(sr *series) bool {
				return sr.labels.get(envLabel) == env && sr.labels.get(nsLabel) == ns && sr.labels.get("service") == name
			}) {
				t.Errorf("%s/%s has no span metrics", env, name)
			}
			if !slices.ContainsFunc(sc.Lines, func(line logeval.Line) bool {
				return line.Labels[envLabel] == env && line.Service == name
			}) {
				t.Errorf("%s/%s has no logs", env, name)
			}
		}
	}
	graphs := map[string]bool{}
	extra := map[string]bool{}
	for _, sr := range sc.metrics.byName["traces_service_graph_request_total"] {
		lbl := sr.labels
		client, server := lbl.get("client"), lbl.get("server")
		env, serverEnv := lbl.get("client_"+envLabel), lbl.get("server_"+envLabel)
		if client == sc.AlertService && serverEnv == env && lbl.get("client_"+nsLabel) == namespaces[env] &&
			lbl.get("server_"+nsLabel) == namespaces[env] {
			graphs[env] = true
		}
		if !slices.Contains(twin.FaultyOnly, server) {
			continue
		}
		if client != sc.RootObject || env != faulty || serverEnv != "" || lbl.get("server_"+nsLabel) != "" {
			t.Errorf("unexpected scope or caller for faulty-only dependency: %v", lbl)
		}
		extra[server] = true
	}
	if !graphs[faulty] || !graphs[healthy] || len(extra) != len(twin.FaultyOnly) {
		t.Errorf("service graph is missing an environment or dependency: %v, %v", graphs, extra)
	}

	checkTwinRootRate(t, sc, envLabel)
	quotedFault := strconv.Quote(twin.FaultText)
	logFault := map[string]bool{}
	for _, line := range sc.Lines {
		if strings.Contains(line.Text, twin.FaultText) || strings.Contains(line.Text, quotedFault[1:len(quotedFault)-1]) {
			logFault[line.Labels[envLabel]] = true
		}
	}
	spanFault := map[string]bool{}
	for _, tr := range sc.traces.traces {
		for _, sp := range tr.spans {
			n := sc.traces.nodes[sp.node]
			if strings.Contains(sc.traces.msg(sp.msg), twin.FaultText) {
				spanFault[n.env] = true
			}
		}
	}
	if logFault[healthy] || spanFault[healthy] || !logFault[faulty] || !spanFault[faulty] {
		t.Errorf("unexpected fault text in logs %v or spans %v", logFault, spanFault)
	}

	start, end := sc.AlertAt.Add(-2*time.Minute), sc.Now
	want := []string{environment, staging}
	tempo, loki := sc.Tempo(), sc.Loki()
	attribute := scope.Environment.Attributes[0]
	window := url.Values{"start": {strconv.FormatInt(start.Unix(), 10)}, "end": {strconv.FormatInt(end.Unix(), 10)}}
	var tagValues struct {
		TagValues []string
	}
	getTwinJSON(t, tempo, "/api/search/tag/"+attribute+"/values", window, &tagValues)
	if !slices.Equal(tagValues.TagValues, want) {
		t.Errorf("Tempo environments = %v, want %v", tagValues.TagValues, want)
	}
	var labelValues struct {
		Data []string
	}
	getTwinJSON(t, loki, "/loki/api/v1/label/"+envLabel+"/values", url.Values{
		"query": {fmt.Sprintf(`{service_name=%q}`, sc.AlertService)},
		"start": {strconv.FormatInt(start.UnixNano(), 10)}, "end": {strconv.FormatInt(end.UnixNano(), 10)},
	}, &labelValues)
	if !slices.Equal(labelValues.Data, want) {
		t.Errorf("Loki environments = %v, want %v", labelValues.Data, want)
	}
	for env := range namespaces {
		window.Set("q", fmt.Sprintf(`{resource.service.name = %q && resource.%s = %q}`, sc.AlertService, attribute, env))
		var hits struct {
			Traces []struct{ TraceID string }
		}
		getTwinJSON(t, tempo, "/api/search", window, &hits)
		if len(hits.Traces) == 0 {
			t.Errorf("no traces for %s/%s", env, sc.AlertService)
		}
		for _, hit := range hits.Traces {
			i, ok := sc.traces.byID[strings.Repeat("0", 32-len(hit.TraceID))+hit.TraceID]
			if !ok {
				t.Fatalf("unknown trace ID %q", hit.TraceID)
			}
			for _, sp := range sc.traces.traces[i].spans {
				if n := sc.traces.nodes[sp.node]; n.env != env {
					t.Errorf("trace %s for %s contains %s/%s", hit.TraceID, env, n.env, n.name)
					break
				}
			}
		}
	}
}

func checkTwinRootRate(t *testing.T, sc *Scenario, envLabel string) {
	t.Helper()
	rate := func(env string, start, end time.Time) float64 {
		var calls, errors float64
		value := func(sr *series, at time.Time) float64 {
			i := sort.Search(len(sr.ts), func(i int) bool { return sr.ts[i] > at.UnixMilli() })
			if i > 0 {
				return sr.vals[i-1]
			}
			return 0
		}
		for _, sr := range sc.metrics.byName["traces_spanmetrics_calls_total"] {
			if sr.labels.get("service") != sc.RootObject || sr.labels.get(envLabel) != env ||
				sr.labels.get("span_kind") != "SPAN_KIND_SERVER" {
				continue
			}
			count := value(sr, end) - value(sr, start)
			calls += count
			if sr.labels.get("status_code") == "STATUS_CODE_ERROR" {
				errors += count
			}
		}
		if calls <= 0 {
			t.Fatalf("no root traffic in %s between %s and %s", env, start, end)
		}
		return errors / calls
	}
	healthy := sc.Twin.Environment
	base := rate(healthy, sc.FaultAt.Add(-31*time.Minute), sc.FaultAt.Add(-time.Minute))
	now := rate(healthy, sc.AlertAt, sc.Now)
	fault := rate(sc.AlertEnvironment, sc.AlertAt, sc.Now)
	// Allow for sampling variation in the healthy rate, well below the minimum fault magnitude.
	if math.Abs(now-base) > 0.02 || fault <= now+0.02 {
		t.Errorf("root error rates: healthy baseline %.3f, healthy recent %.3f, faulty recent %.3f", base, now, fault)
	}
}

func getTwinJSON(t *testing.T, handler http.Handler, path string, params url.Values, dest any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path+"?"+params.Encode(), nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: HTTP %d: %s", path, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), dest); err != nil {
		t.Fatalf("%s: decode response: %v", path, err)
	}
}
