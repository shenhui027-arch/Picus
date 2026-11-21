package logeval

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
)

func TestLokiLabelValues(t *testing.T) {
	const env = "deployment_environment"
	loki := NewLoki([]Line{
		{NS: 10, Service: "payments"},
		{NS: 20, Service: "payments", Labels: map[string]string{env: "staging"}},
		{NS: 30, Service: "checkout", Labels: map[string]string{env: "staging"}},
		{NS: 40, Service: "payments", Labels: map[string]string{env: "preview"}},
	}, map[string]string{env: "production"})
	for _, tc := range []struct {
		name, label string
		query       url.Values
		want        []string
	}{
		{"all", env, nil, []string{"preview", "production", "staging"}},
		{"selector and window", env, url.Values{"query": {`{service_name="payments"}`}, "start": {"10"}, "end": {"20"}}, []string{"production", "staging"}},
		{"window only", env, url.Values{"start": {"20"}, "end": {"30"}}, []string{"staging"}},
		{"selector only", "service_name", url.Values{"query": {`{deployment_environment="staging"}`}}, []string{"checkout", "payments"}},
		{"no match", env, url.Values{"query": {`{service_name="missing"}`}}, []string{}},
		{"unknown label", "unknown", nil, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/loki/api/v1/label/"+tc.label+"/values?"+tc.query.Encode(), nil)
			rec := httptest.NewRecorder()
			loki.ServeHTTP(rec, req)
			var out struct {
				Status string
				Data   []string
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("HTTP %d: %s (%v)", rec.Code, rec.Body, err)
			}
			if out.Status != "success" || out.Data == nil || !slices.Equal(out.Data, tc.want) {
				t.Errorf("response = %+v, want success and %v", out, tc.want)
			}
		})
	}
}
