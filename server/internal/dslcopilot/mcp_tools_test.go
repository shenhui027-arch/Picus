package dslcopilot

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
	"picus/internal/telemetry"
)

// Compile-time checks guaranteeing zero-adapter wiring in cmd/picus/main.go.
var (
	_ Models          = (*llm.Service)(nil)
	_ TelemetryReader = (*telemetry.Module)(nil)
	_ httpapi.Module  = (*Service)(nil)
)

func TestMCPTools_SchemasAndExecution(t *testing.T) {
	svc := New(Deps{}, nil)
	tools := svc.MCPTools()
	if len(tools) != 3 {
		t.Fatalf("expected 3 MCP tools, got %d", len(tools))
	}

	byName := make(map[string]agent.Tool, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
		if tool.MinRole != "viewer" {
			t.Errorf("tool %s MinRole = %q, want viewer", tool.Name, tool.MinRole)
		}
		if !tool.ReadOnly {
			t.Errorf("tool %s ReadOnly = false, want true", tool.Name)
		}
		if len(tool.Schema) == 0 || !json.Valid(tool.Schema) {
			t.Errorf("tool %s has invalid JSON schema", tool.Name)
		}
		if tool.Brief == "" || tool.Description == "" {
			t.Errorf("tool %s missing brief or description", tool.Name)
		}
	}

	viewer := auth.User{Username: "mcp:viewer", Role: "viewer"}

	// 1. simulate_alert_policy
	simTool, ok := byName["simulate_alert_policy"]
	if !ok {
		t.Fatalf("missing simulate_alert_policy tool")
	}
	simArgs := json.RawMessage(`{
		"kind": "silence",
		"candidate": {"matchers": [{"label": "service", "op": "=", "value": "billing"}]},
		"synthetic_alerts": [{"alertname": "BillingDown", "severity": "P1", "service": "billing"}]
	}`)
	if checked, problems := agent.CheckArguments(simTool.Schema, simArgs); len(problems) > 0 {
		t.Fatalf("simulate_alert_policy schema rejected valid args: %v", problems)
	} else {
		res, err := simTool.Run(context.Background(), viewer, checked)
		if err != nil {
			t.Fatalf("simulate_alert_policy Run failed: %v", err)
		}
		var out SimulatePolicyResponse
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			t.Fatalf("invalid JSON content: %v", err)
		}
		if !out.Valid || out.RiskLevel != "high" || out.P1AffectedCount != 1 {
			t.Fatalf("unexpected simulate_alert_policy output: %+v", out)
		}
	}

	// 2. test_redaction_pattern
	redTool, ok := byName["test_redaction_pattern"]
	if !ok {
		t.Fatalf("missing test_redaction_pattern tool")
	}
	redArgs := json.RawMessage(`{
		"name": "acme_secret",
		"pattern": "acme_sec_(?P<s>[A-Za-z0-9]{12,})",
		"positive_samples": ["key=acme_sec_ABCDEF12345678"],
		"negative_samples": ["trace_id=4bf92f3577b34da6a3ce929d0e0e4736"]
	}`)
	if checked, problems := agent.CheckArguments(redTool.Schema, redArgs); len(problems) > 0 {
		t.Fatalf("test_redaction_pattern schema rejected valid args: %v", problems)
	} else {
		res, err := redTool.Run(context.Background(), viewer, checked)
		if err != nil {
			t.Fatalf("test_redaction_pattern Run failed: %v", err)
		}
		var out TestRedactionResponse
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			t.Fatalf("invalid JSON content: %v", err)
		}
		if !out.Valid || !out.ReadyToSave || out.PositivePassed != 1 || out.NegativePassed != 1 {
			t.Fatalf("unexpected test_redaction_pattern output: %+v", out)
		}
	}

	// 3. translate_observability_query (query_to_nl deterministic PromQL)
	trTool, ok := byName["translate_observability_query"]
	if !ok {
		t.Fatalf("missing translate_observability_query tool")
	}
	trArgs := json.RawMessage(`{
		"dialect": "promql",
		"direction": "query_to_nl",
		"input": "rate(http_requests_total{service=\"gateway\"}[5m])"
	}`)
	if checked, problems := agent.CheckArguments(trTool.Schema, trArgs); len(problems) > 0 {
		t.Fatalf("translate_observability_query schema rejected valid args: %v", problems)
	} else {
		res, err := trTool.Run(context.Background(), viewer, checked)
		if err != nil {
			t.Fatalf("translate_observability_query Run failed: %v", err)
		}
		var out TranslateQueryResponse
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			t.Fatalf("invalid JSON content: %v", err)
		}
		if !out.Valid || len(out.MetricsUsed) != 1 || out.MetricsUsed[0] != "http_requests_total" {
			t.Fatalf("unexpected translate_observability_query output: %+v", out)
		}
	}

	// Verify invalid input returns *agent.UserError
	_, err := trTool.Run(context.Background(), viewer, json.RawMessage(`{"dialect":"unknown","direction":"query_to_nl","input":"x"}`))
	var ue *agent.UserError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *agent.UserError for invalid dialect, got %T: %v", err, err)
	}
}
