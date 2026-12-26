package telemetry

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"picus/internal/config"
	"picus/internal/httpapi"
)

func TestLegacyLogSamplesStayOnLokiAfterDefaultChanges(t *testing.T) {
	cluster := newFakeESCluster("elasticsearch", "8.19.0", nil)
	defer cluster.Close()
	m := newESTestModule(config.Component{
		Name: "Elasticsearch", URL: cluster.URL,
		LogSource: &config.LogSourceConfig{Engine: "elasticsearch", Indices: []string{"logs-*"}},
	})
	api := httpapi.ReadOnly(m)
	ctx := httpapi.WithUser(t.Context(), userForTest)
	// A selector without a pipeline would also be valid on the new default store.
	q := url.Values{"query": {`{service_name="api"}`}, "template": {"timeout"}, "order": {"first"}, "limit": {"5"}}
	for _, source := range []string{"", "loki"} {
		if source != "" {
			q.Set("source", source)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, apiPrefix+"/logs/samples?"+q.Encode()+rangeQuery, nil)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable || decode(t, rec)["code"] != "telemetry.loki_not_configured" {
			t.Fatalf("source %q: expected missing Loki, got %d %s", source, rec.Code, rec.Body.String())
		}
	}
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	if len(cluster.requests) != 0 {
		t.Fatalf("Loki samples reached the new store: %v", cluster.requests)
	}
}
