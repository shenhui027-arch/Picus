package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

type cachingAssistantModel struct{ *llmtest.Scripted }

func (cachingAssistantModel) CachesPrefix() bool { return true }

func TestAgentRequestSetsCompactResidentCoreOnCachingModels(t *testing.T) {
	schema := json.RawMessage(`{"type":"object"}`)
	mk := func(name string, resident bool) agent.Tool {
		tl := agent.Tool{
			Name: name, Description: "desc " + name, Brief: "brief " + name,
			Category: "监控", Schema: schema, MinRole: "viewer", Source: "builtin", ReadOnly: true,
			Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
				return agent.ToolResult{Content: "ok:" + name, Summary: name}, nil
			},
		}
		if resident {
			tl.Resident = []string{agent.RoleAssistant}
		}
		return tl
	}
	tools := []agent.Tool{
		mk("query_logql", false),
		mk("query_promql", true),
		mk("query_traces", false),
		mk("get_service_overview", true),
		mk("query_kube", false),
		mk("load_skill", true),
		mk("search_skills", true),
		mk("show_ui", true),
	}

	model := cachingAssistantModel{llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("l1", agent.LoadToolsName, `{"names":["query_logql"]}`)),
		llmtest.Tools(llmtest.Call("q1", "query_logql", `{}`)),
		llmtest.Text("日志正常。"),
	)}

	m := &Module{}
	req := m.agentRequest(auth.User{Username: "alice", Role: "viewer"}, runInput{
		client:  model,
		model:   llm.Model{ID: 1, Name: "deepseek-flash", ContextWindow: 64000},
		history: []llm.Message{{Role: llm.RoleUser, Text: "查下日志"}},
		tools:   tools,
	})

	wantResident := []string{"query_promql", "get_service_overview", "load_skill", "search_skills", "show_ui"}
	if req.Role != agent.RoleAssistant || !slices.Equal(req.Resident, wantResident) {
		t.Fatalf("role=%q resident=%v, want %v", req.Role, req.Resident, wantResident)
	}

	engine := agent.NewMemory(nil)
	res, err := engine.Run(context.Background(), req)
	if err != nil || res.Status != agent.StatusCompleted {
		t.Fatalf("run = %+v, err = %v", res, err)
	}
	reqs := model.Requests()
	if len(reqs) != 3 {
		t.Fatalf("got %d model turns, want 3", len(reqs))
	}
	specNames := func(specs []llm.ToolSpec) []string {
		out := make([]string, len(specs))
		for i, s := range specs {
			out[i] = s.Name
		}
		return out
	}
	turn1 := specNames(reqs[0].Tools)
	if !slices.Equal(turn1[:len(wantResident)], wantResident) {
		t.Fatalf("turn 1 resident prefix = %v, want %v", turn1, wantResident)
	}
	if !slices.Contains(turn1, agent.LoadToolsName) || !slices.Contains(turn1, agent.SearchToolsName) {
		t.Fatalf("turn 1 missing lazy meta-tools: %v", turn1)
	}
	for _, lazy := range []string{"query_logql", "query_traces", "query_kube"} {
		if slices.Contains(turn1, lazy) {
			t.Fatalf("turn 1 dumped non-resident tool %s: %v", lazy, turn1)
		}
	}
	turn2 := specNames(reqs[1].Tools)
	if reqs[1].System != reqs[0].System || !slices.Equal(turn2[:len(wantResident)], wantResident) || !slices.Contains(turn2, "query_logql") || slices.Contains(turn2, "query_kube") {
		t.Fatalf("turn 2 tools=%v systemChanged=%v", turn2, reqs[1].System != reqs[0].System)
	}
}
