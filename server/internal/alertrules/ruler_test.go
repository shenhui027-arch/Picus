package alertrules

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"picus/internal/catalog"
	"picus/internal/config"
)

// fakeMimir answers buildinfo as Mimir and keeps one rule group per namespace in its config API.
type fakeMimir struct {
	mu     sync.Mutex
	group  string
	tenant string
	refuse bool
}

func (f *fakeMimir) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/prometheus/api/v1/status/buildinfo":
		_, _ = io.WriteString(w, `{"status":"success","data":{"application":"Grafana Mimir","version":"2.14.0"}}`)
	case r.URL.Path == "/prometheus/config/v1/rules/picus" && r.Method == http.MethodPost:
		if f.refuse {
			f.refuse = false
			http.Error(w, "invalid rule group", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.group, f.tenant = string(body), r.Header.Get("X-Scope-OrgID")
		w.WriteHeader(http.StatusAccepted)
	case r.URL.Path == "/prometheus/config/v1/rules/picus/picus-custom" && r.Method == http.MethodGet:
		if f.group == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, f.group)
	case r.URL.Path == "/prometheus/config/v1/rules/picus/picus-custom" && r.Method == http.MethodDelete:
		f.group = ""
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
	s := New(nil, nil, nil, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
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
	if err := s.publishRuler(ctx, d, value); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mimir.group, "HighLoad") || strings.Contains(mimir.group, "groups:") || mimir.tenant != "team-a" {
		t.Fatalf("pushed %q with tenant %q", mimir.group, mimir.tenant)
	}
	before := activeRules.Load()
	activeRules.Store(value)
	defer activeRules.Store(before)
	if got := s.drift(ctx, d); got.State != "in_sync" {
		t.Fatalf("drift after push: %+v", got)
	}

	previous := mimir.group
	mimir.refuse = true
	changed := &ruleCatalog{enabled: 1}
	changed.content, changed.group, _ = renderRules([]ruleSpec{{Name: "Other", Expr: "up == 0", Severity: "critical", Enabled: true}})
	var refused *catalog.PublishError
	if err := s.publishRuler(ctx, d, changed); !errors.As(err, &refused) || refused.Code != "alertrules.ruler_rejected" {
		t.Fatalf("refused push: %v", err)
	}
	if mimir.group != previous {
		t.Fatal("the previous group was not kept")
	}
}
