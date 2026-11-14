package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A system that came up a minute ago has too few samples for the interval probe. The families
// must still be read at the default interval instead of being skipped, and the fallback said so.
func TestRCAAnomaliesColdStartFallsBackToTheDefaultInterval(t *testing.T) {
	var ranges atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/query_range" {
			ranges.Add(1)
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
			return
		}
		// Every instant query, the interval probes included, finds nothing: under three samples.
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer prom.Close()

	rec := call(newModule(prom.URL, closedServerURL(), closedServerURL()).rcaAnomalies, "/api/v1/telemetry/rca/anomalies?service=checkout-web&start=1790003300&end=1790003600")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	budget, _ := body["budget"].(map[string]any)
	if budget["scrape_interval_seconds"] != float64(rcaDefaultScrapeSeconds) {
		t.Errorf("scrape interval %v, want the default %d", budget["scrape_interval_seconds"], rcaDefaultScrapeSeconds)
	}
	if ranges.Load() == 0 {
		t.Error("no range query was sent: the families were skipped")
	}
	if !strings.Contains(rec.Body.String(), "回退到默认") {
		t.Errorf("the fallback is not reported: %s", rec.Body.String())
	}
}
