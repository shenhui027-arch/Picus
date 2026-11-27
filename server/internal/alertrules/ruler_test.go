package alertrules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/telemetry"
)

const (
	testBuildInfoPath  = "/prometheus/api/v1/status/buildinfo"
	testLoadedRules    = "/prometheus/api/v1/rules"
	testRulerPath      = "/prometheus/config/v1/rules/picus"
	testGroupPath      = testRulerPath + "/picus-custom"
	testMimirBuildInfo = `{"status":"success","data":{"application":"Grafana Mimir","version":"2.14.0"}}`
	testNoLoadedRules  = `{"status":"success","data":{"groups":[]}}`
)

const testAnomalyGroupPath = testRulerPath + "/" + anomaly.GroupName

// fakeMimir answers buildinfo as Mimir and stores the two Picus groups independently.
type fakeMimir struct {
	mu        sync.Mutex
	group     string
	anomalies string
	tenant    string
	refuse    bool
}

func (f *fakeMimir) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == testBuildInfoPath:
		_, _ = io.WriteString(w, testMimirBuildInfo)
	case r.URL.Path == testLoadedRules:
		_, _ = io.WriteString(w, testNoLoadedRules)
	case r.URL.Path == testRulerPath && r.Method == http.MethodPost:
		if f.refuse {
			f.refuse = false
			http.Error(w, "invalid rule group", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var group rulefmt.RuleGroup
		if err := yaml.Unmarshal(body, &group); err != nil || !isPicusGroup(group.Name) {
			http.Error(w, "invalid rule group", http.StatusBadRequest)
			return
		}
		if group.Name == anomaly.GroupName {
			f.anomalies = string(body)
		} else {
			f.group = string(body)
		}
		f.tenant = r.Header.Get("X-Scope-OrgID")
		w.WriteHeader(http.StatusAccepted)
	case r.URL.Path == testGroupPath && r.Method == http.MethodGet:
		if f.group == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, f.group)
	case r.URL.Path == testGroupPath && r.Method == http.MethodDelete:
		f.group = ""
		w.WriteHeader(http.StatusAccepted)
	case r.URL.Path == testAnomalyGroupPath && r.Method == http.MethodGet:
		if f.anomalies == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, f.anomalies)
	case r.URL.Path == testAnomalyGroupPath && r.Method == http.MethodDelete:
		f.anomalies = ""
		w.WriteHeader(http.StatusAccepted)
	default:
		http.NotFound(w, r)
	}
}

// Behind Mimir the rules go to its ruler: detected from buildinfo, pushed as one group with the
// tenant header, checked by reading it back; a refused push leaves the previous group in place.
func TestRulerDelivery(t *testing.T) {
	mimir := &fakeMimir{}
	server := httptest.NewServer(mimir)
	defer server.Close()
	cfg := config.Config{Alerting: config.Alerting{Rules: config.AlertRuleDelivery{Tenant: "team-a"}}}
	s := New(nil, nil, nil, nil, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.UseSources(fixedSource(server.URL + "/prometheus"))
	ctx := context.Background()
	d := s.delivery(ctx)
	if d.Mode != "ruler" || d.RulerURL != server.URL+"/prometheus/config/v1/rules" || d.Namespace != "picus" {
		t.Fatalf("delivery = %+v", d)
	}

	value := &ruleCatalog{enabled: 1}
	var err error
	value.content, value.group, err = renderRules([]ruleSpec{{Name: "HighLoad", Expr: "node_load1  >  4", Severity: "warning", Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	pack, _, _, err := s.anomalyGroup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.publishRuler(ctx, d, value.group, pack); err != nil {
		t.Fatal(err)
	}
	mimir.mu.Lock()
	group, tenant := mimir.group, mimir.tenant
	mimir.mu.Unlock()
	if !strings.Contains(group, "HighLoad") || strings.Contains(group, "groups:") || tenant != "team-a" {
		t.Fatalf("pushed %q with tenant %q", group, tenant)
	}
	before := activeRules.Load()
	activeRules.Store(value)
	defer activeRules.Store(before)
	if got := s.drift(ctx, d); got.State != "in_sync" {
		t.Fatalf("drift after push: %+v", got)
	}

	mimir.mu.Lock()
	mimir.refuse = true
	mimir.mu.Unlock()
	changed := &ruleCatalog{enabled: 1}
	changed.content, changed.group, _ = renderRules([]ruleSpec{{Name: "Other", Expr: "up == 0", Severity: "critical", Enabled: true}})
	var refused *catalog.PublishError
	if err := s.publishRuler(ctx, d, changed.group); !errors.As(err, &refused) || refused.Code != "alertrules.ruler_rejected" {
		t.Fatalf("refused push: %v", err)
	}
	if mimir.currentGroup() != group {
		t.Fatal("the previous group was not kept")
	}
}

func (f *fakeMimir) currentGroup() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.group
}

func TestRulerDriftChecksGroupAndKeepFiringFor(t *testing.T) {
	setTestAnomaliesDisabled(t)
	mimir := &fakeMimir{}
	server := httptest.NewServer(mimir)
	defer server.Close()
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	setTestRuleCatalog(t, rulerTestCatalog(t, true))
	d := s.delivery(t.Context())
	const group = `name: picus-custom
rules:
  - alert: HighLoad
    expr: up == 0
    labels:
      severity: warning
`
	for _, tc := range []struct {
		name       string
		groupField string
		ruleField  string
		difference string
	}{
		{name: "keep firing", ruleField: "    keep_firing_for: 5m\n", difference: "规则 HighLoad 的恢复保持时间（keep_firing_for）不同"},
		{name: "zero keep firing", ruleField: "    keep_firing_for: 0s\n"},
		{name: "interval", groupField: "interval: 30s\n", difference: "规则组的评估间隔不同"},
		{name: "default interval explicitly set", groupField: "interval: 1m\n", difference: "规则组的评估间隔不同"},
		{name: "zero interval means the default", groupField: "interval: 0s\n"},
		{name: "zero query offset explicitly set", groupField: "query_offset: 0s\n", difference: "规则组的查询偏移不同"},
		{name: "limit", groupField: "limit: 10\n", difference: "规则组的告警数量上限不同"},
		{name: "group labels", groupField: "labels: {team: ops}\n", difference: "规则组的标签不同"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mimir.mu.Lock()
			mimir.group = tc.groupField + group + tc.ruleField
			mimir.mu.Unlock()
			wantState, wantDifferences := "in_sync", []string{}
			if tc.difference != "" {
				wantState = "drifted"
				wantDifferences = []string{tc.difference}
			}
			got := s.drift(t.Context(), d)
			if got.State != wantState || !slices.Equal(got.Differences, wantDifferences) || got.Unverified == nil || len(got.Unverified) != 0 {
				t.Fatalf("drift = %+v, want %s with differences %q and no unverified fields", got, wantState, wantDifferences)
			}
		})
	}
}

func newExternalRuleTestService(t *testing.T, source config.Component, log *slog.Logger) *Service {
	t.Helper()
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	source.Name = "Prometheus"
	cfg := config.Config{Components: []config.Component{source}}
	before := activeService.Load()
	t.Cleanup(func() { activeService.Store(before) })
	return New(nil, telemetry.New(cfg, log), nil, nil, cfg, log)
}

func rulerTestCatalog(t *testing.T, enabled bool) *ruleCatalog {
	t.Helper()
	rule := ruleSpec{Name: "HighLoad", Expr: "up == 0", Severity: "warning", Enabled: enabled}
	value := &ruleCatalog{rules: []customRule{{ruleSpec: rule, layers: []string{"ui"}}}}
	var rules []ruleSpec
	if enabled {
		rules = []ruleSpec{rule}
		value.enabled = 1
	}
	var err error
	value.content, value.group, err = renderRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func setTestRuleCatalog(t *testing.T, value *ruleCatalog) {
	t.Helper()
	previous := activeRules.Swap(value)
	t.Cleanup(func() { activeRules.Store(previous) })
}

func requireRulePublishCode(t *testing.T, err error, code string) *catalog.PublishError {
	t.Helper()
	var failure *catalog.PublishError
	if !errors.As(err, &failure) || failure.Code != code {
		t.Fatalf("publish error = %v, want %s", err, code)
	}
	return failure
}

func TestMimirProbeFailureIsNotCached(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure http.HandlerFunc
	}{
		{"server error", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
		}},
		{"connection refused", nil},
		{"invalid buildinfo", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"status":"success","data":`)
		}},
		{"incomplete response", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1024")
			_, _ = io.WriteString(w, testMimirBuildInfo)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fail atomic.Bool
			fail.Store(true)
			mimir := &fakeMimir{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == testBuildInfoPath && fail.Load() && tc.failure != nil {
					tc.failure(w, r)
					return
				}
				mimir.ServeHTTP(w, r)
			}))
			defer server.Close()
			s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
			if tc.failure == nil {
				var dialer net.Dialer
				transport := &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					if fail.Load() {
						return nil, syscall.ECONNREFUSED
					}
					return dialer.DialContext(ctx, network, address)
				}}
				defer transport.CloseIdleConnections()
				s.client.Transport = transport
			}
			setTestRuleCatalog(t, rulerTestCatalog(t, true))
			requireRulePublishCode(t, s.publish(t.Context()), "alertrules.ruler_probe_failed")
			if group := mimir.currentGroup(); group != "" {
				t.Fatalf("wrote a rule group despite probe failure: %q", group)
			}

			fail.Store(false)
			if err := s.publish(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := s.delivery(t.Context()); got.Mode != "ruler" {
				t.Fatalf("delivery after recovery = %+v", got)
			}
			if group := mimir.currentGroup(); !strings.Contains(group, "HighLoad") {
				t.Fatalf("rule was not pushed after recovery: %q", group)
			}
		})
	}
}

func TestMimirProbeCachesNonMimir(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"missing buildinfo", http.StatusNotFound, ""},
		{"Prometheus buildinfo", http.StatusOK, `{"status":"success","data":{"version":"3.5.0"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != testBuildInfoPath {
					http.NotFound(w, r)
					return
				}
				if probes.Add(1) == 1 {
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				_, _ = io.WriteString(w, testMimirBuildInfo)
			}))
			defer server.Close()
			s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
			for range 2 {
				if got := s.delivery(t.Context()); got.Mode != "file" {
					t.Fatalf("delivery = %+v, want file", got)
				}
			}
			if got := probes.Load(); got != 1 {
				t.Fatalf("buildinfo requests = %d, want 1", got)
			}
		})
	}
}

func TestMimirProbeWaiterCanCancel(t *testing.T) {
	var probes atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probes.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			_, _ = io.WriteString(w, testMimirBuildInfo)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	owner := make(chan delivery, 1)
	go func() { owner <- s.delivery(t.Context()) }()
	select {
	case <-started:
	case got := <-owner:
		t.Fatalf("delivery returned before probing: %+v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	waiter := s.delivery(ctx)
	close(release)
	got := <-owner
	if waiter.Mode != "unknown" || got.Mode != "ruler" || probes.Load() != 1 {
		t.Fatalf("waiting delivery = %+v, original delivery = %+v, probe count = %d", waiter, got, probes.Load())
	}
}

func TestMimirProbeBacksOffAfterTimeout(t *testing.T) {
	var probes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if probes.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, testMimirBuildInfo)
	}))
	defer server.Close()
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	for range 2 {
		if got := s.delivery(t.Context()); got.Mode != "unknown" {
			t.Fatalf("timed-out delivery = %+v, want unknown", got)
		}
	}
	if got := probes.Load(); got != 1 {
		t.Fatalf("buildinfo requests during backoff = %d, want 1", got)
	}
	s.probeMu.Lock()
	s.probe.retryAfter = time.Time{}
	s.probeMu.Unlock()
	if got := s.delivery(t.Context()); got.Mode != "ruler" {
		t.Fatalf("delivery after backoff = %+v, want ruler", got)
	}
}

const testPreviousGroup = `name: picus-custom
rules:
- alert: Previous
  expr: up == 0
`

func TestRulerPublishRestoresGroupWhenReadbackAddsInterval(t *testing.T) {
	mimir := &fakeMimir{group: testPreviousGroup}
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testGroupPath && r.Method == http.MethodGet && reads.Add(1) == 2 {
			_, _ = io.WriteString(w, "interval: 30s\n"+mimir.currentGroup())
			return
		}
		mimir.ServeHTTP(w, r)
	}))
	defer server.Close()
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	d := s.delivery(t.Context())
	failure := requireRulePublishCode(t, s.publishRuler(t.Context(), d, rulerTestCatalog(t, true).group), "alertrules.ruler_not_applied")
	if got, ok := failure.Params["differences"].([]string); !ok || !slices.Equal(got, []string{"规则组的评估间隔不同"}) {
		t.Fatalf("differences = %v", failure.Params["differences"])
	}
	if got := mimir.currentGroup(); got != testPreviousGroup {
		t.Fatalf("restored group = %q, want %q", got, testPreviousGroup)
	}
}

func TestRulerRestoreFailed(t *testing.T) {
	mimir := &fakeMimir{group: testPreviousGroup}
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != testRulerPath {
			mimir.ServeHTTP(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if posts.Add(1) == 1 {
			if !strings.Contains(string(body), "HighLoad") {
				t.Errorf("new group was not sent: %q", body)
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if string(body) != testPreviousGroup {
			t.Errorf("restore content = %q, want the previous group", body)
		}
		http.Error(w, "restore failed", http.StatusInternalServerError)
	}))
	defer server.Close()
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)

	d := s.delivery(t.Context())
	failure := requireRulePublishCode(t, s.publishRuler(t.Context(), d, rulerTestCatalog(t, true).group), "alertrules.ruler_restore_failed")
	if cause := failure.Params["cause_code"]; cause != "alertrules.ruler_not_applied" {
		t.Fatalf("cause_code = %v, want alertrules.ruler_not_applied", cause)
	}
	if got := posts.Load(); got != 2 {
		t.Fatalf("POST requests = %d, want 2", got)
	}
}

func TestRulerDeletesOrRestoresGroup(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "read back 404"
		if fail {
			name = "restore after failed DELETE"
		}
		t.Run(name, func(t *testing.T) {
			mimir := &fakeMimir{group: testPreviousGroup}
			var deletes, reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == testGroupPath {
					switch r.Method {
					case http.MethodGet:
						reads.Add(1)
					case http.MethodDelete:
						deletes.Add(1)
						if fail {
							// The write took effect before the ruler reported an error.
							mimir.mu.Lock()
							mimir.group = ""
							mimir.mu.Unlock()
							http.Error(w, "delete failed", http.StatusInternalServerError)
							return
						}
					}
				}
				mimir.ServeHTTP(w, r)
			}))
			defer server.Close()
			s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
			setTestRuleCatalog(t, rulerTestCatalog(t, false))
			err := s.publish(t.Context())
			wantGroup, wantReads := "", int32(2)
			if fail {
				requireRulePublishCode(t, err, "alertrules.ruler_rejected")
				wantGroup, wantReads = testPreviousGroup, 1
			} else if err != nil {
				t.Fatal(err)
			}
			if got := mimir.currentGroup(); got != wantGroup || deletes.Load() != 1 || reads.Load() != wantReads {
				t.Fatalf("group = %q, deletes = %d, reads = %d", got, deletes.Load(), reads.Load())
			}
		})
	}
}

func TestRulerOmitsEmptyTenantHeader(t *testing.T) {
	var calls atomic.Int32
	mimir := &fakeMimir{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testGroupPath || r.URL.Path == testRulerPath {
			calls.Add(1)
			if values := r.Header.Values("X-Scope-OrgID"); values != nil {
				t.Errorf("empty tenant sent an X-Scope-OrgID header: %q", values)
			}
		}
		mimir.ServeHTTP(w, r)
	}))
	defer server.Close()
	s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
	d := s.delivery(t.Context())
	if err := s.publishRuler(t.Context(), d, rulerTestCatalog(t, true).group); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("Ruler requests = %d, want GET, POST, GET", got)
	}
}

func TestFilePublishChecksNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		group string
		code  string
	}{
		{"external conflict", "another-tool", "alertrules.name_conflict"},
		{"already loaded custom group", groupName, ""},
		{"unreadable rules", "", "telemetry.upstream_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != testLoadedRules {
					http.NotFound(w, r)
					return
				}
				if tc.group == "" {
					http.Error(w, "rules unavailable", http.StatusInternalServerError)
					return
				}
				_, _ = io.WriteString(w, `{"status":"success","data":{"groups":[{"name":"`+tc.group+`","rules":[{"type":"alerting","name":"HighLoad","query":"up == 0"}]}]}}`)
			}))
			defer server.Close()
			s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, nil)
			s.dir = t.TempDir()
			setTestRuleCatalog(t, rulerTestCatalog(t, true))

			err := s.publish(t.Context())
			if tc.code != "" {
				requireRulePublishCode(t, err, tc.code)
			} else if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(s.dir, fileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("file-mode publication must leave the file untouched: %v", err)
			}
		})
	}
}

func TestFileDriftChecksAvailableRuntimeFields(t *testing.T) {
	setTestAnomaliesDisabled(t)
	const ruleFieldsUnavailable = "private upstream detail"
	baseUnverified := []string{"group_interval", "group_query_offset"}
	allUnverified := []string{"group_interval", "group_limit", "group_query_offset", "keep_firing_for"}
	for _, tc := range []struct {
		name          string
		groupFields   string
		ruleFields    string
		query         string
		requestFails  bool
		readerMissing bool
		difference    string
		unverified    []string
	}{
		{
			name: "keep firing", groupFields: `,"limit":0`, ruleFields: `,"keepFiringFor":300`,
			difference: "规则 HighLoad 的恢复保持时间（keep_firing_for）不同", unverified: baseUnverified,
		},
		{
			name: "zero keep firing with effective interval and offset", groupFields: `,"limit":0,"queryOffset":8`,
			ruleFields: `,"keepFiringFor":0`, unverified: baseUnverified,
		},
		{
			name: "keep firing missing", groupFields: `,"limit":0`,
			unverified: []string{"group_interval", "group_query_offset", "keep_firing_for"},
		},
		{
			name: "limit changed", groupFields: `,"limit":10`, ruleFields: `,"keepFiringFor":0`,
			difference: "规则组的告警数量上限不同", unverified: baseUnverified,
		},
		{
			name: "limit missing", ruleFields: `,"keepFiringFor":0`,
			unverified: []string{"group_interval", "group_limit", "group_query_offset"},
		},
		{
			name: "supplemental request failed", requestFails: true, query: "up == 1",
			difference: "规则 HighLoad 的表达式不同", unverified: allUnverified,
		},
		{name: "optional reader missing", readerMissing: true, unverified: allUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := tc.query
			if query == "" {
				query = "up == 0"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != testLoadedRules {
					http.NotFound(w, r)
					return
				}
				if tc.requestFails && r.URL.Query().Get("type") == "alert" {
					http.Error(w, ruleFieldsUnavailable, http.StatusInternalServerError)
					return
				}
				_, _ = io.WriteString(w, `{"status":"success","data":{"groups":[{
					"name":"picus-custom","file":"/rules/picus-custom.yml","interval":17`+tc.groupFields+`,
					"rules":[{"type":"alerting","name":"HighLoad","query":"`+query+`",
						"labels":{"severity":"warning"}`+tc.ruleFields+`}]
				}]}}`)
			}))
			defer server.Close()
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus"}, log)
			if tc.readerMissing {
				s.rules = struct{ Rules }{s.rules}
			}
			groups, err := s.rules.AlertRules(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			got := s.fileDrift(t.Context(), rulerTestCatalog(t, true), groups)
			wantState, wantDifferences := "in_sync", []string{}
			if tc.difference != "" {
				wantState = "drifted"
				wantDifferences = []string{tc.difference}
			}
			if got.State != wantState || !slices.Equal(got.Differences, wantDifferences) || !slices.Equal(got.Unverified, tc.unverified) {
				t.Fatalf("drift = %+v, want %s with differences %q and unverified %q", got, wantState, wantDifferences, tc.unverified)
			}
			if tc.requestFails && (!strings.Contains(logs.String(), "telemetry.upstream_error") || strings.Contains(logs.String(), ruleFieldsUnavailable)) {
				t.Fatalf("expected only the supplemental failure code in the log, got %q", logs.String())
			}
		})
	}
}

type noRuleIncidents struct{}

func (noRuleIncidents) OpenByAlertName(context.Context) (map[string][]incidents.IncidentRef, error) {
	return nil, nil
}

func TestViewerAlertRulesListHidesUpstreamDetails(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	const (
		rulerDetail = "private ruler detail"
		rulesDetail = "private Prometheus detail"
		token       = "rule-test-token"
	)
	for _, tc := range []struct {
		mode      string
		buildInfo int
	}{
		{"ruler", http.StatusOK},
		{"file", http.StatusNotFound},
		{"unknown", http.StatusInternalServerError},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			mimir := &fakeMimir{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == testBuildInfoPath && tc.buildInfo != http.StatusOK:
					w.WriteHeader(tc.buildInfo)
				case r.URL.Path == testGroupPath:
					http.Error(w, rulerDetail+" "+r.Header.Get("Authorization"), http.StatusInternalServerError)
				case r.URL.Path == testLoadedRules:
					http.Error(w, rulesDetail+" "+r.Header.Get("Authorization"), http.StatusInternalServerError)
				default:
					mimir.ServeHTTP(w, r)
				}
			}))
			defer server.Close()
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			s := newExternalRuleTestService(t, config.Component{URL: server.URL + "/prometheus", AuthHeader: "Bearer " + token}, log)
			s.pool, s.incidents = testPool, noRuleIncidents{}

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, apiPrefix, nil)
			s.list(rec, req, auth.User{Role: "viewer"})
			body := rec.Body.String()
			if rec.Code != http.StatusOK || strings.Contains(body, rulerDetail) || strings.Contains(body, rulesDetail) || strings.Contains(body, token) {
				t.Fatalf("viewer response = %d %s", rec.Code, body)
			}
			var got struct {
				Editable  bool       `json:"editable"`
				LoadError *loadError `json:"load_error"`
				Delivery  struct {
					Mode  string       `json:"mode"`
					Drift *driftResult `json:"drift"`
				} `json:"delivery"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !got.Editable || got.Delivery.Mode != tc.mode {
				t.Fatalf("viewer response = %s", body)
			}
			if got.Delivery.Drift == nil {
				if tc.mode != "unknown" {
					t.Fatalf("drift missing: %s", body)
				}
			} else if tc.mode == "unknown" || got.Delivery.Drift.State != "unreadable" || got.Delivery.Drift.Message == "" {
				t.Fatalf("unexpected drift: %s", body)
			}
			if got.LoadError == nil || got.LoadError.Message == "" {
				t.Fatalf("load error missing: %s", body)
			}
			logged := logs.String()
			if !strings.Contains(logged, rulesDetail) || strings.Contains(logged, token) {
				t.Fatalf("expected redacted Prometheus detail in logs: %s", logged)
			}
			if tc.mode == "ruler" {
				if !strings.Contains(logged, rulerDetail) {
					t.Fatalf("expected redacted Ruler detail in logs: %s", logged)
				}
				d := s.delivery(t.Context())
				err := s.publishRuler(t.Context(), d, rulerTestCatalog(t, true).group)
				failure := requireRulePublishCode(t, err, "alertrules.ruler_rejected")
				if !strings.Contains(failure.Message, rulerDetail) || strings.Contains(failure.Message, token) {
					t.Fatalf("unexpected editor error = %q", failure.Message)
				}
			}
		})
	}
}
