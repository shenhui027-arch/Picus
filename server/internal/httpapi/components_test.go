package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/config"
)

func TestReadinessSeparatesCoreAndOptionalFailures(t *testing.T) {
	var queries atomic.Int32
	var offline atomic.Bool
	logs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		if r.URL.Path == "/lose-db" {
			offline.Store(true)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer logs.Close()
	database := func(ctx context.Context) error {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > componentTimeout {
			t.Error("readiness check lacks a short deadline")
		}
		if offline.Load() {
			return errors.New("private connection details")
		}
		return nil
	}
	cfg := config.Config{Components: []config.Component{
		{Name: "unset"},
		{Name: "disabled", URL: logs.URL, Disabled: true},
		{Name: "undiscovered", URL: logs.URL, AutoDiscover: true},
	}}
	check := func(h http.Handler, path string, code int, status string) {
		t.Helper()
		got := get(t, h, path)
		if got.Code != code || strings.TrimSpace(got.Body.String()) != `{"status":"`+status+`"}` {
			t.Fatalf("%s: %d %s", path, got.Code, got.Body.String())
		}
		if path == "/readyz" && got.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("readiness may be cached by a proxy")
		}
	}
	check(New(nil, cfg, "test", nil, slog.Default(), database), "/readyz", 200, "ready")
	cfg.Components = append(cfg.Components, config.Component{Name: "Loki", URL: logs.URL})
	h := New(nil, cfg, "test", nil, slog.Default(), database)
	check(h, "/readyz", 200, "degraded")
	offline.Store(true)
	check(h, "/healthz", 200, "ok")
	check(h, "/readyz", 503, "not_ready")
	offline.Store(false)
	check(h, "/readyz", 200, "degraded")
	if n := queries.Load(); n != 1 {
		t.Fatalf("expected just one probe of the configured source, got %d", n)
	}
	cfg.Components = []config.Component{{Name: "Loki", URL: logs.URL, ProbePath: "/lose-db"}}
	check(New(nil, cfg, "test", nil, slog.Default(), database), "/readyz", 503, "not_ready")
}

func TestReadinessBoundsOptionalProbes(t *testing.T) {
	var calls atomic.Int32
	var redirected atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/target", http.StatusFound)
		case "/target":
			redirected.Store(true)
			_, _ = w.Write([]byte("{}"))
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(2 * componentTimeout):
				t.Error("slow optional probe was not cancelled")
			}
		}
	}))
	defer api.Close()
	cfg := config.Config{Components: []config.Component{
		{Name: "Loki", URL: api.URL, ProbePath: "/slow"},
		{Name: "Tempo", URL: api.URL, ProbePath: "/redirect"},
	}}
	h := New(nil, cfg, "test", nil, slog.Default(), func(ctx context.Context) error { return ctx.Err() })
	got := get(t, h, "/readyz")
	if calls.Load() != 2 || redirected.Load() || got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != `{"status":"degraded"}` {
		t.Fatalf("calls = %d, redirect followed = %t, readiness = %d %s", calls.Load(), redirected.Load(), got.Code, got.Body.String())
	}
}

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
