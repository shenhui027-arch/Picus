package telemetry

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
)

// fixedNow is the "current time" of every test module.
var fixedNow = time.Unix(1790003600, 0).UTC()

func newModule(prom, loki, tempo string) *Module {
	cfg := config.Config{Components: []config.Component{
		{Name: "Prometheus", URL: prom},
		{Name: "Loki", URL: loki},
		{Name: "Tempo", URL: tempo},
	}}
	m := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.now = func() time.Time { return fixedNow }
	return m
}

type handlerFunc func(http.ResponseWriter, *http.Request, auth.User)

// call invokes a handler directly, without a login.
func call(h handlerFunc, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, target, nil), auth.User{Role: "viewer"})
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v\n%s", err, rec.Body.String())
	}
	return body
}

func wantError(t *testing.T, rec *httptest.ResponseRecorder, status int, contains string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	got, _ := decode(t, rec)["error"].(string)
	if !strings.Contains(got, contains) {
		t.Fatalf("error %q does not contain %q", got, contains)
	}
}

// closedServerURL returns an address nothing listens on.
func closedServerURL() string {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	return server.URL
}

const rangeQuery = "&start=1790000000&end=1790003600"

var userForTest = auth.User{Role: "viewer"}
