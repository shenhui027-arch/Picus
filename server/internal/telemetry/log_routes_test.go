package telemetry

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"picus/internal/config"
)

// A legacy caller does not know which other stores were added since its
// request was saved. Its filter must reach Loki verbatim, or fail on Loki.
func TestLogLegacyRouteWithIndexedStores(t *testing.T) {
	const path = "/loki/api/v1/query_range"
	const expr = `{service_name="order-api"} |= "boot.LOG" != "not-ready"`
	loki := newFakeStore(map[string]canned{path: {200, lokiStreams}})
	defer loki.Close()
	index := newFakeESCluster("opensearch", "2.19.0", nil)
	defer index.Close()
	mixed := newESTestModule(config.Component{Name: "Loki", URL: loki.URL},
		config.Component{Name: "OpenSearch", URL: index.URL, LogSource: &config.LogSourceConfig{Engine: "opensearch", Indices: []string{"logs-*"}, Environment: "test"}})
	target := "/?query=" + url.QueryEscape(expr) + rangeQuery + "&limit=2&environment=test"
	baseline := call(newModule("", loki.URL, "").logQuery, target)
	if baseline.Code != http.StatusOK {
		t.Fatal(baseline.Body.String())
	}
	for _, suffix := range []string{"", "&source=loki"} {
		got := call(mixed.logQuery, target+suffix)
		if got.Code != baseline.Code || got.Body.String() != baseline.Body.String() {
			t.Errorf("Loki contract changed%s: %d %s", suffix, got.Code, got.Body.String())
		}
	}
	if rec := call(mixed.logQuery, "/?query="+url.QueryEscape(`{service_name="api"}`)+rangeQuery+"&source=typo"); rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != "telemetry.invalid_log_source" {
		t.Errorf("unknown source used a configured store: %d %s", rec.Code, rec.Body.String())
	}
	if seen := loki.queries(path); len(seen) != 3 || seen[0] != expr || seen[1] != expr || seen[2] != expr {
		t.Fatal(seen)
	}
}

func TestLogIndexedLabelsRoundTrip(t *testing.T) {
	fields := config.LogFieldConfig{Service: "svc.raw", Level: "severity.keyword"}
	var docs []fakeESDoc
	for i := 0; i < maxStatsServices+6; i++ {
		id := strconv.Itoa(i)
		d := makeDoc("logs-lab", id, int64(i+1), fixedNow.Add(-time.Minute), false, "", "", "", "", "", "entry-"+id)
		d.Indexed = map[string][]any{fields.Service: {fmt.Sprintf("api-%02d", i)}, fields.Level: {"error"}}
		docs = append(docs, d)
	}
	cluster := newFakeESCluster("elasticsearch", "8.19.0", docs)
	defer cluster.Close()
	m := newESTestModule(config.Component{Name: "Elasticsearch", URL: cluster.URL, LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Indices: []string{"logs-lab"}, Fields: fields}})
	target := "/?source=elasticsearch" + rangeQuery
	listed := decode(t, call(m.logLabels, target))
	label := listed["items"].([]any)[0].(map[string]any)["name"]
	if label != "service_name" {
		t.Errorf("physical column escaped: %v", label)
	}
	stats := decode(t, call(m.logStats, target))
	other, _ := stats["other_services"].(map[string]any)
	if stats["service_label"] != "service_name" || len(stats["services"].([]any)) != maxStatsServices || other["count"] != float64(6) || other["services"] != float64(6) {
		t.Errorf("stats label=%v other=%v", stats["service_label"], other)
	}
	facets := decode(t, call(m.logFacets, target))["items"].([]any)
	if len(facets) != 2 {
		t.Fatalf("facets %v", facets)
	}
	service := facets[0].(map[string]any)["label"]
	level := facets[1].(map[string]any)["label"]
	if service != "service_name" || level != "detected_level" {
		t.Errorf("facet labels %v %v", service, level)
	}
	expr := fmt.Sprintf(`{%s="api-01"} | %s="error"`, service, level)
	result := decode(t, call(m.logQuery, target+"&query="+url.QueryEscape(expr)))
	if result["total"] != float64(1) || result["items"].([]any)[0].(map[string]any)["line"] != "entry-1" {
		t.Fatalf("cannot reuse facet filters: %v", result)
	}
}
