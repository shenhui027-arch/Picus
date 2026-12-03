package telemetry

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"picus/internal/config"
)

type fixedSources map[string]config.Component

func (f fixedSources) Source(name string) config.Component { return f[name] }

func TestUseSourcesRedirectsTheNextRequestAndAuthenticates(t *testing.T) {
	var gotAuth string
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":["api"]}`))
	}))
	defer loki.Close()

	m := newModule("", closedServerURL(), "")
	m.UseSources(fixedSources{"Loki": {Name: "Loki", URL: loki.URL, AuthHeader: "Bearer s3cret"}})
	values, err := m.lokiLabelValues(t.Context(), "service_name", timeRange{start: fixedNow.Add(-1e9), end: fixedNow}, "")
	if err != nil || len(values) != 1 || values[0] != "api" {
		t.Fatalf("values %v, err %v", values, err)
	}
	if gotAuth != "Bearer s3cret" {
		t.Fatalf("Authorization %q", gotAuth)
	}
}
