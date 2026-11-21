package amconfig

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"picus/internal/alertmanager"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

func TestConfigHash(t *testing.T) {
	// MD5 of an empty file starts with d4 1d 8c d9 8f 00.
	if got := configHash(""); got != 0x008fd98c1dd4 {
		t.Fatalf("config hash = %.0f", got)
	}
}

func TestParseConfigHash(t *testing.T) {
	for _, tc := range []struct {
		name, metrics string
		want          float64
		missing       bool
	}{
		{"unlabeled", "# HELP alertmanager_config_hash Configuration hash\n# TYPE alertmanager_config_hash gauge\nalertmanager_config_hash 123\n", 123, false},
		{"labeled", `alertmanager_config_hash{job="a b"} 456`, 456, false},
		{"exponent", "alertmanager_config_hash 2.81474976710655e+14\n", 281474976710655, false},
		{"missing", "# TYPE alertmanager_config_hash gauge\nalertmanager_config_hash_other 123\n", 0, true},
		{"invalid", "alertmanager_config_hash invalid\n", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseConfigHash(tc.metrics)
			if (err != nil) != tc.missing || got != tc.want {
				t.Fatalf("hash = %v, err = %v", got, err)
			}
		})
	}
}

func staleRuntimeConfig() string {
	// Stock may be semantically equal to the default policy. Change a route timer as well.
	return strings.Replace(stockConfig, "group_wait: 15s", "group_wait: 57s", 1)
}

func TestBundledRuntimeInspection(t *testing.T) {
	s, _, am, _ := testImportService(t, true)
	generated := am.runningConfig()
	for _, tc := range []struct {
		name, running, wantDrift, reason string
		noMetrics, wrongHash             bool
		wantState                        RuntimeState
		metricsReads                     int
	}{
		{"current", generated, "in_sync", "", false, false, RuntimeInSync, 1},
		{"stale", staleRuntimeConfig(), "drifted", "", false, false, RuntimeDrifted, 0},
		{"wrong hash", generated, "in_sync", "secrets_differ", false, true, RuntimeDrifted, 1},
		{"missing metrics", generated, "in_sync", "hash_unreadable", true, false, RuntimeUnconfirmed, 1},
		{"invalid running YAML", "route: [", "unreadable", "unreadable", false, false, RuntimeUnconfirmed, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			am.mu.Lock()
			am.running, am.noMetrics, am.wrongHash = tc.running, tc.noMetrics, tc.wrongHash
			am.statusReads, am.metricsReads = 0, 0
			am.mu.Unlock()

			rec := httptest.NewRecorder()
			s.status(rec, httptest.NewRequest(http.MethodGet, api, nil).WithContext(t.Context()), auth.User{})
			var reply struct {
				Drift   driftResult   `json:"drift"`
				Runtime RuntimeCheck  `json:"runtime"`
				Startup *startupCheck `json:"startup"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s, err = %v", rec.Code, rec.Body, err)
			}
			if reply.Drift.State != tc.wantDrift || reply.Drift.Differences == nil || reply.Runtime.Mode != "bundled" ||
				reply.Runtime.State != tc.wantState || reply.Runtime.Reason != tc.reason ||
				reply.Startup == nil || reply.Startup.State != RuntimeInSync || !reply.Startup.Done {
				t.Fatalf("status = %+v", reply)
			}
			if at, err := time.Parse(time.RFC3339, reply.Runtime.At); err != nil || at.Location() != time.UTC {
				t.Fatalf("runtime timestamp = %q, err = %v", reply.Runtime.At, err)
			}
			am.mu.Lock()
			defer am.mu.Unlock()
			if am.statusReads != 1 || am.metricsReads != tc.metricsReads {
				t.Fatalf("status reads = %d, metrics reads = %d", am.statusReads, am.metricsReads)
			}
		})
	}

	if err := os.WriteFile(s.configPath(), []byte(staleRuntimeConfig()), 0o644); err != nil {
		t.Fatal(err)
	}
	am.setRunning(generated)
	before := am.reloadCount()
	s.Hold()()
	got := s.startup.Load()
	if got == nil || got.State != RuntimeDrifted || got.Reason != "unmanaged" || !got.Done || am.reloadCount() != before {
		t.Fatalf("unmanaged startup = %+v, reloads = %d", got, am.reloadCount()-before)
	}
}

func TestRuntimeWithoutBundledConfig(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t.Run("none", func(t *testing.T) {
		s := NewService(nil, nil, alertmanager.New(sourceOf(""), nil), nil, nil, config.Config{}, log)
		rec := httptest.NewRecorder()
		s.status(rec, httptest.NewRequest(http.MethodGet, api, nil), auth.User{})
		var reply struct {
			Drift   map[string]any `json:"drift"`
			Runtime RuntimeCheck   `json:"runtime"`
			Startup *startupCheck  `json:"startup"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || len(reply.Drift) != 1 || reply.Drift["state"] != "not_configured" ||
			reply.Runtime.Mode != "none" || reply.Runtime.State != RuntimeUnconfirmed || reply.Runtime.Reason != "not_configured" || reply.Startup != nil {
			t.Fatalf("status = %s, err = %v", rec.Body, err)
		}
	})
	t.Run("external", func(t *testing.T) {
		am := newFakeAM(t, t.TempDir())
		am.setRunning(stockConfig)
		s := NewService(nil, nil, alertmanager.New(sourceOf(am.URL), nil), nil, nil, config.Config{}, log)
		drift, got := s.inspect(t.Context(), s.mode())
		if got.Mode != "external" || got.State != RuntimeUnconfirmed || got.Reason != "external" ||
			drift.State != "generate_failed" || drift.Message != "未设置 Picus 公开访问地址" {
			t.Fatalf("drift = %+v, runtime = %+v", drift, got)
		}
		am.mu.Lock()
		defer am.mu.Unlock()
		if am.statusReads != 1 || am.metricsReads != 0 {
			t.Fatalf("status reads = %d, metrics reads = %d", am.statusReads, am.metricsReads)
		}
	})
}

func TestStartupReconcilesMatchingFile(t *testing.T) {
	s, _, am, _ := testImportService(t, true)
	s.reconcileFor = 0
	for _, tc := range []struct {
		name  string
		fail  int
		state RuntimeState
	}{{"reloaded", 0, RuntimeInSync}, {"reload refused", 1, RuntimeDrifted}} {
		t.Run(tc.name, func(t *testing.T) {
			am.setRunning(staleRuntimeConfig())
			am.failReloads(tc.fail)
			before := am.reloadCount()
			previous := s.startup.Load()
			first, last := s.Hold(), s.Hold()
			first()
			if am.reloadCount() != before || s.startup.Load() != previous {
				t.Fatal("reconciled before the last hold resumed")
			}
			last()
			last()
			got := s.startup.Load()
			if got == nil || got.State != tc.state || got.Reason != "" || got.Attempts != 1 || !got.Done || am.reloadCount() != before+1 {
				t.Fatalf("startup = %+v, reloads = %d", got, am.reloadCount()-before)
			}
		})
	}
}

func TestStartupRetriesWhenAlertmanagerStartsLate(t *testing.T) {
	s, _, am, _ := testImportService(t, true)
	generated := am.runningConfig()
	s.reconcileEvery, s.reconcileFor = 10*time.Millisecond, time.Second
	if err := os.WriteFile(s.configPath(), []byte(stockConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	am.mu.Lock()
	am.running, am.fail, am.statusError = stockConfig, 100, "Alertmanager starting"
	am.mu.Unlock()
	s.Hold()()
	s.publishMu.Lock()
	first := s.startup.Load()
	raw, err := os.ReadFile(s.configPath())
	am.mu.Lock()
	am.fail, am.statusError = 0, ""
	am.mu.Unlock()
	s.publishMu.Unlock()
	if first == nil || first.State != RuntimeUnconfirmed || first.Reason != "unreachable" || first.Done {
		t.Fatalf("first startup check = %+v", first)
	}
	if err != nil || string(raw) != stockConfig {
		t.Fatalf("startup did not restore the stock file: %v", err)
	}

	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if got := s.startup.Load(); got.Done {
			if got.State != RuntimeInSync || got.Attempts <= 1 || am.runningConfig() != generated {
				t.Fatalf("final startup check = %+v", got)
			}
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("startup did not finish: %+v", s.startup.Load())
		}
	}
}

func TestRuntimeEndpointAuthenticationAndRedaction(t *testing.T) {
	dir := t.TempDir()
	am := newFakeAM(t, dir)
	const private = "private-upstream-error"
	am.mu.Lock()
	am.statusError = private
	am.mu.Unlock()
	cfg := config.Config{AlertmanagerConfigDir: dir, AlertmanagerReloadURL: am.URL + "/-/reload"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct {
		name, token, bearer, code string
		status                    int
	}{
		{"disabled", "", "", codePrefix + "runtime_token_missing", http.StatusServiceUnavailable},
		{"wrong token", "test-token", "Bearer wrong", codePrefix + "runtime_token_invalid", http.StatusUnauthorized},
		{"correct token", "test-token", "Bearer test-token", "", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.Security.AlertWebhookToken = tc.token
			s := NewService(nil, nil, alertmanager.New(sourceOf(am.URL), nil), nil, nil, cfg, log)
			handler := httpapi.New(nil, cfg, "test", nil, log, nil, s)
			req := httptest.NewRequest(http.MethodGet, api+"/runtime", nil).WithContext(t.Context())
			req.Header.Set("Authorization", tc.bearer)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			var reply struct {
				Code    string        `json:"code"`
				Runtime RuntimeCheck  `json:"runtime"`
				Startup *startupCheck `json:"startup"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != tc.status || reply.Code != tc.code ||
				strings.Contains(rec.Body.String(), private) || strings.Contains(rec.Body.String(), "test-token") {
				t.Fatalf("runtime status = %d, body = %s, err = %v", rec.Code, rec.Body, err)
			}
			if tc.status == http.StatusOK && (reply.Runtime.Mode != "bundled" || reply.Runtime.State != RuntimeUnconfirmed ||
				reply.Runtime.Reason != "unreachable" || reply.Startup != nil) {
				t.Fatalf("runtime response = %+v", reply)
			}
		})
	}
	am.mu.Lock()
	defer am.mu.Unlock()
	if am.statusReads != 1 || am.metricsReads != 0 || am.reloads != 0 {
		t.Fatalf("status reads = %d, metrics reads = %d, reloads = %d", am.statusReads, am.metricsReads, am.reloads)
	}
}
