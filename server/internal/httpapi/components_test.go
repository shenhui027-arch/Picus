package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"picus/internal/config"
)

func TestProbeReportsWhatTheComponentActuallyAnswers(t *testing.T) {
	ready := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ready" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":[]}`))
	}))
	defer ready.Close()
	// A reverse proxy's default page at a wrong address answers 200 too.
	wrongPage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><body>Welcome to nginx!</body></html>"))
	}))
	defer wrongPage.Close()
	starting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer starting.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close() // nothing listens on this address any more

	cases := []struct {
		name string
		url  string
		want string
	}{
		{"answers ready", ready.URL, "ok"},
		{"still starting", starting.URL, "down"},
		{"some other page", wrongPage.URL, "down"},
		{"not reachable", gone.URL, "down"},
		{"no address configured", "", "not_configured"},
	}
	for _, tc := range cases {
		got := Probe(context.Background(), http.DefaultClient, config.Component{Name: "Loki", Role: "日志", URL: tc.url, ProbePath: "/ready"})
		if got.Status != tc.want {
			t.Errorf("%s: status %q, want %q (detail %q)", tc.name, got.Status, tc.want, got.Detail)
		}
		if got.Detail == "" {
			t.Errorf("%s: detail is empty", tc.name)
		}
	}
}
