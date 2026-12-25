package workflows

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
)

func TestCatalogHTTPIncludesMCPWriteTools(t *testing.T) {
	m := &Module{
		deps: Deps{
			MCPWriteTools: func(_ context.Context, origin actions.Origin, _ string) ([]agent.Tool, error) {
				if origin.Kind != actions.OriginWorkflow {
					t.Errorf("origin kind = %q, want %q", origin.Kind, actions.OriginWorkflow)
				}
				return []agent.Tool{{
					Name:        "mcp_jira_create_ticket",
					Description: "create ticket",
					Schema:      json.RawMessage(`{"type":"object"}`),
				}}, nil
			},
		},
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workflows/catalog", nil)
	m.catalogHTTP(rec, req, auth.User{Username: "viewer", Role: "viewer"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		MCPWriteTools []struct {
			Name string `json:"name"`
		} `json:"mcp_write_tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.MCPWriteTools) != 1 || body.MCPWriteTools[0].Name != "mcp_jira_create_ticket" {
		t.Fatalf("mcp_write_tools = %+v", body.MCPWriteTools)
	}
}

func TestRunProposeMCPValidatesInputsBeforeDB(t *testing.T) {
	m := &Module{}
	run := Run{ID: 1, Trigger: json.RawMessage(`{"type":"manual"}`)}
	if o := m.runPropose(context.Background(), run, "p", ProposeConfig{Action: actions.ActionMCPCall, Reason: "r"}); o.status != StepFailed || o.reasonCode != "bad_input" {
		t.Fatalf("missing mcp_tool: %+v", o)
	}
	if o := m.runPropose(context.Background(), run, "p", ProposeConfig{Action: actions.ActionMCPCall, MCPTool: "mcp_jira_create", Reason: "r"}); o.status != StepFailed || o.reasonCode != "proposal_refused" {
		t.Fatalf("missing MCPWriteTools dep: %+v", o)
	}
}
