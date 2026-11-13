package telemetry

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"picus/internal/config"
)

func TestRedirectsAreNotFollowedAndCredentialsStayWithTheConfiguredHost(t *testing.T) {
	var hits atomic.Int32
	var leaked atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		leaked.Store(r.Header.Get("Authorization"))
	}))
	defer other.Close()
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/collect", http.StatusFound)
	}))
	defer redirecting.Close()

	const header = "Bearer source-token-123"
	m := newModule("", "", "")
	m.UseSources(fixedSources{
		"Prometheus": {Name: "Prometheus", URL: redirecting.URL, AuthHeader: header},
		"Loki":       {Name: "Loki", URL: redirecting.URL, AuthHeader: header},
	})
	wantError(t, call(m.metricQuery, "/metrics/query?query=up"), http.StatusBadGateway, "302")
	wantError(t, call(m.logLabels, "/logs/labels"), http.StatusBadGateway, "302")
	if hits.Load() != 0 {
		t.Fatalf("the redirect was followed %d times, with Authorization %q", hits.Load(), leaked.Load())
	}

	// Even a request that does reach another host through this client carries no credentials.
	resp, err := m.httpClient(config.Component{URL: redirecting.URL, AuthHeader: header}, http.DefaultTransport).Get(other.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := leaked.Load(); got != "" {
		t.Fatalf("another host received Authorization %q", got)
	}
}

func TestCredentialsEchoedByASourceNeverLeaveTheModule(t *testing.T) {
	const token = "echoed-source-token-456"
	// The echo sits past the 300 characters the user message keeps, so only scrubbing before the cut removes it from the log.
	echo := strings.Repeat("x", 400) + " Invalid token: " + token
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("Invalid token: Bearer " + token + " " + echo))
	}))
	defer loki.Close()
	prom := newFakePrometheus(http.StatusUnauthorized, `{"status":"error","errorType":"unauthorized","error":"Invalid token: `+token+`"}`)
	defer prom.Close()

	var logged bytes.Buffer
	m := newModule("", "", "")
	m.log = slog.New(slog.NewTextHandler(&logged, nil))
	m.UseSources(fixedSources{
		"Prometheus": {Name: "Prometheus", URL: prom.URL, AuthHeader: "Bearer " + token},
		"Loki":       {Name: "Loki", URL: loki.URL, AuthHeader: "Bearer " + token},
	})
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"loki":       call(m.logLabels, "/logs/labels"),
		"prometheus": call(m.metricQuery, "/metrics/query?query=up"),
	} {
		if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), token) || !strings.Contains(rec.Body.String(), "***") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if strings.Contains(logged.String(), token) {
		t.Errorf("the log holds the token: %s", logged.String())
	}
}

// A short password is still a password: a source that echoes it back must not get it into the
// answer or the log.
func TestAShortPasswordEchoedByASourceIsRemoved(t *testing.T) {
	const password = "abcde"
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid password: " + password))
	}))
	defer loki.Close()
	var logged bytes.Buffer
	m := newModule("", "", "")
	m.log = slog.New(slog.NewTextHandler(&logged, nil))
	m.UseSources(fixedSources{"Loki": {Name: "Loki", URL: loki.URL,
		AuthHeader: "Basic " + base64.StdEncoding.EncodeToString([]byte("picus:"+password))}})
	rec := call(m.logLabels, "/logs/labels")
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), password) || strings.Contains(logged.String(), password) {
		t.Fatalf("%d %s; log: %s", rec.Code, rec.Body.String(), logged.String())
	}
}
