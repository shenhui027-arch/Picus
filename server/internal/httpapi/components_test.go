package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"picus/internal/config"
)

func TestLiveSourceLifecycle(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			_, _ = w.Write([]byte("{}"))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer api.Close()
	s := Server{probeClient: api.Client(), pingDatabase: func(context.Context) error { return nil }}
	s.cfg.Components = []config.Component{
		{Name: "unset"},
		{Name: "disabled", Disabled: true},
		{Name: "fallback", URL: api.URL, AutoDiscover: true},
		{Name: "healthy", URL: api.URL, ProbePath: "/ready", AutoDiscover: true},
		{Name: "known", URL: api.URL, AutoDiscover: true, Discovered: true},
		{Name: "explicit", URL: api.URL},
	}
	got := s.componentStatuses(t.Context())
	for i, want := range []string{"", "not_configured", "disabled", "pending", "connected", "error", "error"} {
		if got[i].Lifecycle != want {
			t.Errorf("%s lifecycle = %q, want %q", got[i].Name, got[i].Lifecycle, want)
		}
	}
}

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

func TestComponentsCacheHitsWithinTTL(t *testing.T) {
	var pings atomic.Int32
	s := Server{
		probeClient: http.DefaultClient,
		pingDatabase: func(context.Context) error {
			pings.Add(1)
			return nil
		},
	}
	first, err := s.cachedComponentStatuses(t.Context())
	if err != nil || len(first) != 1 {
		t.Fatalf("first call = %+v, err=%v", first, err)
	}
	second, err := s.cachedComponentStatuses(t.Context())
	if err != nil || len(second) != 1 {
		t.Fatalf("second call = %+v, err=%v", second, err)
	}
	if n := pings.Load(); n != 1 {
		t.Fatalf("expected 1 database ping within TTL, got %d", n)
	}
}
