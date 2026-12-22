package telemetry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

func TestSelectedServiceTrendKeepsScopeAndGrid(t *testing.T) {
	var reads atomic.Int32
	source := promFixture(fresh)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/query_range") {
			reads.Add(1)
			_ = r.ParseForm()
			q := r.Form.Get("query")
			if strings.Contains(q, "UNTRUSTED") || !strings.Contains(q, `service="shop-web"`) || !strings.Contains(q, `service_namespace="电商"`) ||
				!strings.Contains(q, `deployment_environment="demo"`) || r.Form.Get("step") != "120" {
				t.Errorf("unexpected trend query or grid: %v", r.Form)
			}
		}
		source.ServeHTTP(w, r)
	}))
	defer prom.Close()
	api := httpapi.ReadOnly(newModule(prom.URL, "", ""))
	query := url.Values{"service": {"shop-web"}, "namespace": {"电商"}, "environment": {"demo"},
		"start": {"1790000000"}, "end": {"1790003600"}, "query": {"UNTRUSTED"}}
	get := func(role string) *httptest.ResponseRecorder {
		ctx := httpapi.WithUser(t.Context(), auth.User{ID: 7, Role: role})
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, apiPrefix+"/services/trend?"+query.Encode(), nil)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}
	if get("").Code != http.StatusForbidden || reads.Load() != 0 {
		t.Fatal("unauthorized query reached the store")
	}
	rec := get("viewer")
	var body struct {
		Points [][2]float64 `json:"points"`
		Step   int          `json:"step_seconds"`
		Window int          `json:"rate_window_seconds"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || len(body.Points) != 2 ||
		body.Step != 120 || body.Window != 120 || reads.Load() != 1 {
		t.Fatalf("unexpected selected trend: %d %s", rec.Code, rec.Body)
	}
	query.Del("environment")
	if get("viewer").Code != http.StatusBadRequest || reads.Load() != 1 {
		t.Fatal("incomplete scope should not issue a query")
	}
}
