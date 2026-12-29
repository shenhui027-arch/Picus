package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
)

func TestMCPProposalVisibility(t *testing.T) {
	const tool = "mcp_issues_create"
	proposal := ProposeConfig{
		Action: actions.ActionMCPCall, MCPTool: tool, Reason: "reason-marker-v1",
		MCPArguments: map[string]any{"items": []any{map[string]any{"title": "argument-marker-{{ run.id }}"}}},
	}
	roles := []struct {
		role string
		full bool
	}{{"viewer", false}, {"operator", true}, {"admin", true}}

	t.Run("snapshots", func(t *testing.T) {
		def := proposeDefinition()
		def.Steps = append(def.Steps, Step{ID: "write", Type: StepPropose, Config: cfg(proposal)})
		for _, tc := range roles {
			user := auth.User{Role: tc.role}
			view := def.forUser(user)
			if string(view.Steps[0].Config) != string(def.Steps[0].Config) {
				t.Errorf("%s: catalog proposal changed", tc.role)
			}
			steps := []RunStep{
				{Type: StepPropose, Input: cfg(proposal), Output: json.RawMessage(`{"request_id":42,"status":"failed","error_text":"error-marker","result":{"arguments":"result-marker"}}`)},
				{Type: StepPropose, ReasonCode: "proposal_refused", ReasonParams: map[string]any{"code": "mcp_refused", "reason": "refusal-marker"}},
			}
			hideDetails(steps, user)
			body := string(cfg(Run{Definition: view, Steps: steps}))
			for _, marker := range []string{"argument-marker", "reason-marker", "error-marker", "result-marker", "refusal-marker"} {
				if strings.Contains(body, marker) != tc.full {
					t.Errorf("%s: unexpected visibility of %s", tc.role, marker)
				}
			}
			var receipt struct {
				ID int64 `json:"request_id"`
			}
			if json.Unmarshal(steps[0].Output, &receipt) != nil || receipt.ID != 42 || steps[1].ReasonParams["code"] != "mcp_refused" {
				t.Errorf("%s: lost public approval details", tc.role)
			}
		}
		if string(def.Steps[1].Config) != string(cfg(proposal)) {
			t.Fatal("rendering a response modified the definition")
		}
	})

	t.Run("http", func(t *testing.T) {
		e := newRealEnv(t)
		// File a real approval through the local actions module. No external call runs.
		e.m.deps.MCPWriteTools = func(_ context.Context, origin actions.Origin, reason string) ([]agent.Tool, error) {
			return []agent.Tool{{Name: tool, Run: func(ctx context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
				req, _, err := e.m.deps.Actions.(*actions.Module).ProposeMCPCall(ctx, actions.MCPProposal{
					Call:         actions.MCPCall{ServerID: 1, Server: "issues", Tool: tool, Arguments: args},
					RawArguments: args, Context: reason,
				}, origin)
				return agent.ToolResult{Content: fmt.Sprintf(`{"request_id":%d}`, req.ID)}, err
			}}}, nil
		}
		def := proposeDefinition()
		def.Steps[0].Config = cfg(proposal)
		w := e.create(def)
		run := e.runManually(w)
		e.start(run.ID, RunWaiting)
		approval := e.requestOf(run.ID)
		proposal.Reason = "reason-marker-v2"
		def.Steps[0].Config = cfg(proposal)
		if _, err := e.save(t.Context(), adminUser, w.ID, w.Name, "", def, nil); err != nil {
			t.Fatal(err)
		}
		base := fmt.Sprintf("/api/v1/workflows/%d", w.ID)
		runPath := fmt.Sprintf("%s/runs/%d", base, run.ID)
		approvalPath := fmt.Sprintf("/api/v1/approvals/%d", approval)
		for _, tc := range roles {
			_, headers := e.user("reader-"+tc.role, tc.role)
			for _, path := range []string{base, base + "/versions/1", runPath, approvalPath} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Header.Set("Cookie", headers["Cookie"])
				rec := httptest.NewRecorder()
				e.handler.ServeHTTP(rec, req)
				body := rec.Body.String()
				if rec.Code != http.StatusOK || !strings.Contains(body, tool) {
					t.Fatalf("%s GET %s: %d %s", tc.role, path, rec.Code, body)
				}
				if strings.Contains(body, "argument-marker") != tc.full ||
					strings.Contains(body, "reason-marker-v1") != (tc.full && path != base) ||
					strings.Contains(body, "reason-marker-v2") != (tc.full && path == base) {
					t.Errorf("%s GET %s: unexpected proposal details: %s", tc.role, path, body)
				}
				if path == runPath || path == approvalPath {
					if strings.Contains(body, fmt.Sprintf("argument-marker-%d", run.ID)) != tc.full {
						t.Errorf("%s GET %s: unexpected resolved arguments", tc.role, path)
					}
				}
				if path == approvalPath {
					var request actions.Request
					if json.Unmarshal(rec.Body.Bytes(), &request) != nil || request.CanDecide != tc.full || request.ReasonHidden == tc.full {
						t.Errorf("%s: unexpected approval rights or reason visibility", tc.role)
					}
				}
			}
		}
	})
}
