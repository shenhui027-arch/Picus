package logeval

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"
)

func TestLokiIndexedQueries(t *testing.T) {
	const sec = int64(time.Second)
	loki := NewLoki([]Line{
		{NS: 3 * sec, Service: "cart", Level: "warn", Text: "keep end"},
		{NS: 0, Service: "cart", Level: "warn", Text: "keep start"},
		{NS: sec, Service: "cart", Level: "warn", Text: "keep first"},
		{NS: sec, Service: "cart", Level: "warn", Text: "keep second"},
		{NS: sec, Service: "cart", Level: "warn", Text: "drop"},
		{NS: sec, Service: "cart", Level: "info", Text: "keep info"},
		{NS: sec, Service: "cart", Level: "warn", Text: "keep staging", Labels: map[string]string{"env": "staging"}},
		{NS: 2 * sec, Service: "cart", Text: "keep third", Labels: map[string]string{"severity_text": "WARN"}},
		{NS: 2 * sec, Service: "other", Level: "warn", Text: "keep other"},
	}, map[string]string{"env": "prod", "detected_level": "error"})
	const filter = `{env="prod",service_name="cart"} |= "keep" | detected_level="warn" or (detected_level="unknown" and severity_text="WARN")`
	q, err := parseQuery(filter)
	if err != nil {
		t.Fatal(err)
	}
	// Logs are [start,end). The global limit takes the latest line from another stream,
	// then the two tied lines in ingestion order.
	streams := loki.logs(q, 0, 3*sec, 3, false)
	if len(streams) != 2 || !slices.Equal(streams[0].Values, [][2]string{{"2000000000", "keep third"}}) ||
		!slices.Equal(streams[1].Values, [][2]string{{"1000000000", "keep first"}, {"1000000000", "keep second"}}) {
		t.Fatalf("backward logs: %+v", streams)
	}
	// Counts are (start,end]. Both matched levels must fold into one service.
	q, err = parseQuery("sum by (service_name) (count_over_time(" + filter + "[2s]))")
	if err != nil {
		t.Fatal(err)
	}
	matrix := loki.metric(q, 2*sec, 3*sec, sec, false)
	if len(matrix) != 1 || matrix[0].Metric["service_name"] != "cart" ||
		!slices.Equal(matrix[0].Values, [][2]any{{float64(2), "3"}, {float64(3), "2"}}) {
		t.Fatalf("range counts: %+v", matrix)
	}
	vector := loki.metric(q, 3*sec, 3*sec, 1, true)
	if len(vector) != 1 || vector[0].Value == nil || *vector[0].Value != matrix[0].Values[1] {
		t.Fatalf("instant count disagrees with last range sample: %+v", vector)
	}
}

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
