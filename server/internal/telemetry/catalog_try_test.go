package telemetry

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// siteUI writes a console layer file, as the catalog editor stages a candidate before trying it.
func siteUI(t *testing.T, dir, key, yaml string) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, dir, "ui")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, key+".yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func useTryModule(t *testing.T, m *Module) {
	t.Helper()
	previous := tryModule.Load()
	tryModule.Store(m)
	t.Cleanup(func() { tryModule.Store(previous) })
}

// A candidate prefix is probed and queried under the prefixed names, without touching the probe the pages use.
func TestTryDialectUsesTheCandidatePrefix(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.URL.Path {
		case "/api/v1/query":
			query := r.Form.Get("query")
			mu.Lock()
			queries = append(queries, query)
			mu.Unlock()
			if strings.HasPrefix(query, "count by (__name__)") {
				_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[
					{"metric":{"__name__":"site_node_cpu_seconds_total"},"value":[1,"8"]}]}}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"host_name":"a"},"value":[1,"12.5"]},
				{"metric":{"host_name":"b"},"value":[1,"NaN"]},
				{"metric":{"host_name":"c"},"value":[1,"40"]}]}}`)
		case "/api/v1/labels":
			_, _ = io.WriteString(w, `{"status":"success","data":["__name__","cpu","host_name","instance","mode"]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	useTryModule(t, m)
	root := siteUI(t, dialectSiteDir, "node_exporter", "dialect: node_exporter\nmetric_prefix: site_\n")

	got, err := tryDialect(root, json.RawMessage(`{"dialect":"node_exporter","capability":"cpu"}`))
	if err != nil {
		t.Fatal(err)
	}
	result := got.(dialectTryResult)
	if result.Error != nil || !result.Detected || result.Labels["host"] != "host_name" {
		t.Fatalf("probe: error %+v, detected %v, labels %v", result.Error, result.Detected, result.Labels)
	}
	q := result.Query
	if q == nil || q.Error != nil {
		t.Fatalf("query: %+v", q)
	}
	if !strings.Contains(q.Executed, "site_node_cpu_seconds_total") || !strings.Contains(q.Executed, `__name__!=""`) || strings.Contains(q.Executed, "$") {
		t.Errorf("executed %q", q.Executed)
	}
	if !slices.Contains(q.Placeholders, tryPlaceholder{Token: "$host", Value: "host_name"}) {
		t.Errorf("placeholders %+v", q.Placeholders)
	}
	if q.Total != 3 || len(q.Series) != 3 || q.Series[0].Labels["host_name"] != "c" || q.Series[2].Value != nil {
		t.Errorf("series %+v (total %d), want largest first and NaN last", q.Series, q.Total)
	}
	if !slices.Contains(queries, q.Executed) {
		t.Errorf("ran %q, not the executed query", queries)
	}
	if m.capabilities.last.Load() != nil {
		t.Error("a try must not keep a probe result")
	}
}

// A source that does not answer is a result to show, not a failed request.
func TestTryDialectReportsAnUnreachableSource(t *testing.T) {
	useTryModule(t, newModule(closedServerURL(), "", ""))
	got, err := tryDialect(t.TempDir(), json.RawMessage(`{"dialect":"node_exporter","capability":"cpu"}`))
	if err != nil {
		t.Fatal(err)
	}
	result := got.(dialectTryResult)
	if result.Error == nil || result.Error.Code == "" || result.Query != nil || result.Detected {
		t.Fatalf("result %+v", result)
	}
}

// A label added to the candidate scope takes part, and two environments under one name are ambiguous.
func TestTryServiceScopeFindsTheScopesOfAName(t *testing.T) {
	var query string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.URL.Path {
		case "/api/v1/query":
			query = r.Form.Get("query")
			_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"service":"cart","service_namespace":"shop","env":"prod"},"value":[1,"1"]},
				{"metric":{"service":"cart","service_namespace":"shop","env":"staging"},"value":[1,"1"]},
				{"metric":{"service":"cart","service_namespace":"shop","env":"prod"},"value":[1,"1"]},
				{"metric":{"service":"cart"},"value":[1,"1"]}]}}`)
		case "/api/v1/labels":
			_, _ = io.WriteString(w, `{"status":"success","data":["span_name","env","service"]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer prom.Close()
	useTryModule(t, newModule(prom.URL, "", ""))
	root := siteUI(t, serviceScopeDir, serviceScopeKey, "environment:\n  labels: [env]\n")

	got, err := tryServiceScope(root, json.RawMessage(`{"service":" cart "}`))
	if err != nil {
		t.Fatal(err)
	}
	result := got.(scopeTryResult)
	if result.Error != nil || !result.Found || !result.Ambiguous {
		t.Fatalf("result %+v", result)
	}
	if !strings.Contains(query, ", env)") || !strings.Contains(query, `service="cart"`) {
		t.Errorf("query %q", query)
	}
	want := []scopeTryCombo{
		{},
		{Namespace: "shop", NamespaceLabel: "service_namespace", Environment: "prod", EnvironmentLabel: "env"},
		{Namespace: "shop", NamespaceLabel: "service_namespace", Environment: "staging", EnvironmentLabel: "env"},
	}
	if !slices.Equal(result.Scopes, want) {
		t.Errorf("scopes %+v", result.Scopes)
	}
	if !slices.Equal(result.LabelNames, []string{"env", "service", "span_name"}) {
		t.Errorf("label names %v", result.LabelNames)
	}
}
