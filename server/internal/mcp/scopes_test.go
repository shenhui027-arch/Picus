package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"picus/internal/agent"
	"picus/internal/auth"
)

func TestMCPTokenScopesAndProposalGating(t *testing.T) {
	setup(t)

	var proposalCalls atomic.Int32
	proposalTool := agent.Tool{
		Name:          "propose_alert_rule",
		Description:   "file pending alert rule proposal",
		MinRole:       "viewer",
		ReadOnly:      false,
		FilesApproval: true,
		Schema:        json.RawMessage(`{"type":"object","required":["name"],"properties":{"name":{"type":"string"}}}`),
		Run: func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
			proposalCalls.Add(1)
			var in struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(args, &in)
			var id int64
			err := testPool.QueryRow(ctx,
				`INSERT INTO config_proposals (domain, entry_key, title, payload, status, source, proposed_by)
				 VALUES ('alert_rule', $1, $2, $3, 'pending', 'mcp', $4) RETURNING id`,
				in.Name, "MCP 提案 "+in.Name, `{"name":"`+in.Name+`","expr":"up == 0","severity":"warning"}`, user.Username,
			).Scan(&id)
			if err != nil {
				return agent.ToolResult{}, err
			}
			out, _ := json.Marshal(map[string]any{"proposal_id": id, "status": "pending"})
			return agent.ToolResult{Content: string(out)}, nil
		},
	}

	origProposals := slices.Clone(off.mod.proposalTools)
	off.mod.AddProposalTools(proposalTool)
	t.Cleanup(func() {
		off.mod.mu.Lock()
		off.mod.proposalTools = origProposals
		off.mod.mu.Unlock()
		_, _ = testPool.Exec(context.Background(), `DELETE FROM config_proposals WHERE proposed_by LIKE 'mcp:%'`)
	})

	srv := httptest.NewServer(off.h)
	defer srv.Close()

	// 1. Endpoint reports both read-only tools and proposal_tools with scope tags.
	ep := decode[struct {
		URL           string                         `json:"url"`
		Tools         []struct{ Name, Scope string } `json:"tools"`
		ProposalTools []struct{ Name, Scope string } `json:"proposal_tools"`
	}](t, off.expect(t, http.StatusOK, "GET", "/api/v1/mcp/endpoint", nil))
	if len(ep.Tools) == 0 || ep.Tools[0].Scope != ScopeReadOnly {
		t.Fatalf("expected read_only tools in endpoint: %+v", ep.Tools)
	}
	if len(ep.ProposalTools) != 1 || ep.ProposalTools[0].Name != "propose_alert_rule" || ep.ProposalTools[0].Scope != ScopeProposeRules {
		t.Fatalf("expected propose_alert_rule in proposal_tools: %+v", ep.ProposalTools)
	}

	// 2. Invalid scope is rejected with 400.
	if code, _ := off.api(t, "admin", "POST", "/api/v1/mcp/tokens", map[string]any{
		"name":   "bad-scope",
		"scopes": []string{"admin_write"},
	}); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid scope, got %d", code)
	}

	// 3. Default token has strictly ["read_only"] and CANNOT see or invoke propose_alert_rule.
	ro := decode[struct {
		ID     int64    `json:"id"`
		Token  string   `json:"token"`
		Scopes []string `json:"scopes"`
	}](t, off.expect(t, http.StatusCreated, "POST", "/api/v1/mcp/tokens", map[string]any{"name": "ro-bot"}))
	if !slices.Equal(ro.Scopes, []string{ScopeReadOnly}) {
		t.Fatalf("default scopes: %v", ro.Scopes)
	}

	ctx := context.Background()
	roSession, err := serveClient(t, srv, "Bearer "+ro.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer roSession.Close()
	roList, err := roSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range roList.Tools {
		if tool.Name == "propose_alert_rule" {
			t.Fatalf("read_only token MUST NOT see propose_alert_rule")
		}
	}
	if res, callErr := roSession.CallTool(ctx, &sdk.CallToolParams{
		Name:      "propose_alert_rule",
		Arguments: map[string]any{"name": "ShouldFail"},
	}); callErr == nil && !res.IsError {
		t.Fatalf("read_only token MUST NOT call propose_alert_rule: %+v", res)
	}
	if proposalCalls.Load() != 0 {
		t.Fatalf("read_only call reached proposal tool")
	}

	// 4. Token with propose_rules CAN see and invoke propose_alert_rule, creating a pending config_proposal!
	propTok := decode[struct {
		ID     int64    `json:"id"`
		Token  string   `json:"token"`
		Scopes []string `json:"scopes"`
	}](t, off.expect(t, http.StatusCreated, "POST", "/api/v1/mcp/tokens", map[string]any{
		"name":   "proposer-bot",
		"scopes": []string{ScopeProposeRules},
	}))
	if !slices.Equal(propTok.Scopes, []string{ScopeReadOnly, ScopeProposeRules}) {
		t.Fatalf("expected normalized scopes [read_only propose_rules], got %v", propTok.Scopes)
	}

	// Verify GET /api/v1/mcp/tokens returns scopes for every token.
	listed := decode[struct {
		Items []tokenRow `json:"items"`
	}](t, off.expect(t, http.StatusOK, "GET", "/api/v1/mcp/tokens", nil))
	foundProposer := false
	for _, item := range listed.Items {
		if item.Name == "proposer-bot" && slices.Equal(item.Scopes, []string{ScopeReadOnly, ScopeProposeRules}) {
			foundProposer = true
		}
	}
	if !foundProposer {
		t.Fatalf("GET /api/v1/mcp/tokens missing scopes: %+v", listed.Items)
	}

	propSession, err := serveClient(t, srv, "Bearer "+propTok.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer propSession.Close()
	propList, err := propSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var seenTool *sdk.Tool
	for _, tool := range propList.Tools {
		if tool.Name == "propose_alert_rule" {
			seenTool = tool
		}
	}
	if seenTool == nil {
		t.Fatalf("propose_rules token did not see propose_alert_rule")
	}
	if seenTool.Annotations == nil || seenTool.Annotations.ReadOnlyHint || seenTool.Annotations.DestructiveHint == nil || *seenTool.Annotations.DestructiveHint {
		t.Fatalf("unexpected annotations on proposal tool: %+v", seenTool.Annotations)
	}

	res, err := propSession.CallTool(ctx, &sdk.CallToolParams{
		Name:      "propose_alert_rule",
		Arguments: map[string]any{"name": "McpProposedAlert"},
	})
	if err != nil || res.IsError {
		t.Fatalf("propose_rules call failed: err=%v res=%+v", err, res)
	}
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM config_proposals WHERE entry_key = 'McpProposedAlert'`).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("expected pending config_proposal row, got status=%q err=%v", status, err)
	}
}
