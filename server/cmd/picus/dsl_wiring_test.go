package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/agenttools"
	"picus/internal/alertrules"
	"picus/internal/auth"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/mcp"
	"picus/internal/telemetry"
)

type stubCatalogApplier struct {
	dir   string
	edits []catalogedit.Edit
	actor string
	note  string
	err   error
}

func (s *stubCatalogApplier) ConfirmEntry(context.Context, string, string, string, int, string) (bool, error) {
	return true, nil
}

func (s *stubCatalogApplier) Apply(_ context.Context, dir string, edits []catalogedit.Edit, actor, note string) ([]catalogedit.Applied, error) {
	s.dir = dir
	s.edits = edits
	s.actor = actor
	s.note = note
	if s.err != nil {
		return nil, s.err
	}
	return []catalogedit.Applied{{Key: edits[0].Key, Version: 1, Op: "create"}}, nil
}

func TestCatalogEditorAdapterApplyEntry(t *testing.T) {
	if _, err := (catalogEditorAdapter{}).ApplyEntry(t.Context(), "alert-rules", "High5xx", json.RawMessage(`{"name":"High5xx"}`), 0, "exec", "admin", "note", nil); err == nil {
		t.Fatal("expected error when catalog service is nil")
	}

	stub := &stubCatalogApplier{}
	adapter := catalogEditorAdapter{svc: stub}
	if _, err := adapter.ApplyEntry(t.Context(), "alert-rules", "High5xx", json.RawMessage("   "), 0, "exec", "admin", "note", nil); err == nil {
		t.Fatal("expected error when value is empty")
	}

	raw := json.RawMessage(`{"name":"High5xx","expr":"up == 0","severity":"error"}`)
	if _, err := adapter.ApplyEntry(t.Context(), "alert-rules", "High5xx", raw, 0, "exec", "op1", "审批通过", nil); err != nil {
		t.Fatalf("ApplyEntry failed: %v", err)
	}
	if stub.dir != "alert-rules" || stub.actor != "op1" || stub.note != "审批通过" || len(stub.edits) != 1 {
		t.Fatalf("unexpected Apply call: %+v", stub)
	}
	gotRaw, ok := stub.edits[0].Value.(json.RawMessage)
	if stub.edits[0].Key != "High5xx" || !ok || string(gotRaw) != string(raw) ||
		stub.edits[0].BaseVersion == nil || *stub.edits[0].BaseVersion != 0 || stub.edits[0].ProposalExecutionID != "exec" {
		t.Fatalf("unexpected edit payload: %+v", stub.edits[0])
	}

	wantErr := errors.New("publish failed")
	stub.err = wantErr
	if _, err := adapter.ApplyEntry(t.Context(), "redaction", "tok", json.RawMessage(`{"name":"tok","pattern":"tok_[0-9]+"}`), 1, "exec", "admin", "note", nil); !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
}

func TestWireDSLCopilotAndAlertsRegistersMCPAndRoutes(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{}
	tel := telemetry.New(cfg, log)
	p := &platform{
		cfg:        cfg,
		log:        log,
		telemetry:  tel,
		catalog:    catalogedit.New(nil, "", log),
		alertRules: alertrules.New(nil, tel, nil, nil, cfg, log),
	}

	readAPI := httpapi.ReadOnly(tel)
	builtinTools := agenttools.BuiltinWith(readAPI, nil, nil, agenttools.Verdicts{Off: true})
	mcpModule := mcp.New(nil, nil, builtinTools, mcp.Options{Version: "test"}, log)

	dslCopilot, extraReadTools := p.wireDSLCopilotAndAlerts(nil, mcpModule)
	if dslCopilot == nil {
		t.Fatal("wireDSLCopilotAndAlerts returned nil dslCopilot")
	}

	// Verify extra read-only tools returned for internal assistant.
	wantRead := []string{
		"discover_alert_metrics",
		"validate_and_backtest_alert_rule",
		"simulate_alert_policy",
		"test_redaction_pattern",
		"translate_observability_query",
	}
	wantProposals := []string{
		"propose_alert_rule",
		"propose_alert_policy_change",
		"propose_redaction_rule",
	}
	extraNames := make(map[string]bool, len(extraReadTools))
	for _, tool := range extraReadTools {
		if !tool.ReadOnly {
			t.Fatalf("assistant extra tool %q must be ReadOnly", tool.Name)
		}
		if extraNames[tool.Name] {
			t.Fatalf("duplicate extra read tool %q", tool.Name)
		}
		extraNames[tool.Name] = true
	}
	for _, name := range wantRead {
		if !extraNames[name] {
			t.Fatalf("missing extra read tool %q", name)
		}
	}
	for _, name := range wantProposals {
		if extraNames[name] {
			t.Fatalf("proposal tool %q must not be in extra read tools", name)
		}
	}

	// Verify MCP endpoint exposes all read tools (without duplicates) and proposal tools.
	mcpRead := httpapi.ReadOnly(mcpModule)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/endpoint", nil)
	req = req.WithContext(httpapi.WithUser(req.Context(), auth.User{Username: "admin", Role: "admin"}))
	rec := httptest.NewRecorder()
	mcpRead.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/mcp/endpoint = %d %s", rec.Code, rec.Body.String())
	}
	var ep struct {
		Tools []struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
		} `json:"tools"`
		ProposalTools []struct {
			Name  string `json:"name"`
			Scope string `json:"scope"`
		} `json:"proposal_tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ep); err != nil {
		t.Fatalf("decode /api/v1/mcp/endpoint: %v", err)
	}
	seenRead := make(map[string]bool, len(ep.Tools))
	for _, item := range ep.Tools {
		if seenRead[item.Name] {
			t.Fatalf("duplicate MCP read tool %q", item.Name)
		}
		seenRead[item.Name] = true
	}
	for _, name := range wantRead {
		if !seenRead[name] {
			t.Fatalf("MCP endpoint missing read tool %q", name)
		}
	}
	seenProp := make(map[string]bool, len(ep.ProposalTools))
	for _, item := range ep.ProposalTools {
		if seenProp[item.Name] {
			t.Fatalf("duplicate MCP proposal tool %q", item.Name)
		}
		seenProp[item.Name] = true
	}
	for _, name := range wantProposals {
		if !seenProp[name] {
			t.Fatalf("MCP endpoint missing proposal tool %q", name)
		}
	}

	// Verify HTTP route registration alongside alertRules & mcpModule has no route conflicts
	// and DSL routes are mounted on httpapi.New.
	handler := httpapi.New(nil, cfg, "test", nil, log, nil, p.alertRules, dslCopilot, mcpModule)
	dslReq := httptest.NewRequest(http.MethodPost, "/api/v1/dsl/redaction/test", strings.NewReader(`{"pattern":"tok_[0-9]+"}`))
	dslRec := httptest.NewRecorder()
	handler.ServeHTTP(dslRec, dslReq)
	if dslRec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/v1/dsl/redaction/test without session = %d %s, want 401 (route registered)", dslRec.Code, dslRec.Body.String())
	}
}
