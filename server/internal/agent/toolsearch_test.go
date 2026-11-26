package agent

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestToolSearchIndex(t *testing.T) {
	tools := []Tool{
		{Name: "snapshot_omega", Category: "日志", Brief: "读取容器日志原文。", Description: "Recent chunks.", Tags: []string{"archive"}},
		{Name: "snapshot_alpha", Category: "日志", Brief: "读取容器日志原文。", Description: "Recent chunks.", Tags: []string{"archive"}},
		{Name: "metric_sample", Category: "指标", Description: "读取容器指标采样。", Tags: []string{"archive"}},
	}
	for _, tc := range []struct {
		query, category string
		limit           int
		want            []string
	}{
		{"容器日志", "", 5, []string{"snapshot_alpha", "snapshot_omega", "metric_sample"}},
		{"读取容器日志原文", "", 2, []string{"snapshot_alpha", "snapshot_omega"}},
		{"SNAPSHOT_OMEGA", "", 1, []string{"snapshot_omega"}},
		{"RECENT chunks", "", 5, []string{"snapshot_alpha", "snapshot_omega"}},
		{"archive", "指标", 5, []string{"metric_sample"}},
		{"日志", "", 5, []string{"snapshot_alpha", "snapshot_omega"}},
		{"RECENT", "指标", 5, nil},
	} {
		for range 2 {
			ix := newToolIndex(tools)
			var names []string
			for _, found := range ix.search(tc.query, tc.category, tc.limit) {
				names = append(names, found.Name)
			}
			if !slices.Equal(names, tc.want) {
				t.Errorf("search(%q, %q, %d) = %v, want %v", tc.query, tc.category, tc.limit, names, tc.want)
			}
			slices.Reverse(tools)
		}
	}
}

func TestSearchToolsLoadsAndRemembers(t *testing.T) {
	e := NewMemory(nil)
	var b counter
	tools := loadingTools(&b)
	for i := range tools {
		tools[i].Tags = []string{"probe"}
		tools[i].Category = "日志"
		tools[i].ReadOnly = true
	}
	pending := tool("pending_metric", "viewer", nil, "metric")
	pending.Category = "指标"
	tools = append(tools, pending)
	model := script(
		use("", call(SearchToolsName, `{"query":"probe"}`), call("tool_b", `{}`)),
		use("", call(SearchToolsName, `{"query":"probe"}`)),
		use("", call(LoadToolsName, `{"names":["pending_metric"]}`)),
		say("完成。"),
	)
	req := Request{Model: model, Role: RoleAssistant, Tools: tools, Loaded: []string{"tool_c"}}
	res := mustRun(t, e, t.Context(), req)
	if res.Status != StatusCompleted || b.n() != 1 {
		t.Fatalf("status %s, tool_b ran %d times", res.Status, b.n())
	}
	first := model.request(t, 0)
	if names := toolNames(first.Tools); !has(names, SearchToolsName) || !has(names, LoadToolsName) || has(names, "tool_b") || !has(names, "tool_a") || !has(names, "tool_c") {
		t.Fatalf("first turn tools %v", names)
	}
	second := model.request(t, 1)
	if !has(toolNames(second.Tools), "tool_b") {
		t.Fatalf("after searching, tools %v", toolNames(second.Tools))
	}
	if reply := toolMessages(second)[0]; reply.IsError || !strings.Contains(reply.Text, "tool_b（日志）") ||
		!strings.Contains(reply.Text, tools[1].Brief) || !strings.Contains(reply.Text, "现在可以调用") ||
		strings.Contains(reply.Text, "tool_a") || strings.Contains(reply.Text, "tool_c") {
		t.Fatalf("search answered %q", reply.Text)
	}
	third := model.request(t, 2)
	messages := toolMessages(third)
	if reply := messages[len(messages)-1]; reply.IsError || !strings.Contains(reply.Text, "没有命中") || !strings.Contains(reply.Text, "指标：1 个") || strings.Contains(reply.Text, "日志") {
		t.Fatalf("second search answered %q", reply.Text)
	}
	last := model.request(t, 3)
	if has(toolNames(last.Tools), SearchToolsName) || last.System != first.System {
		t.Fatalf("after loading all tools, specs %v, system prompt changed: %v", toolNames(last.Tools), last.System != first.System)
	}
	recorded := steps(t, e, res.RunID)
	if i := slices.IndexFunc(recorded, func(s Step) bool { return s.Name == SearchToolsName }); i < 0 ||
		recorded[i].Status != StepOK || recorded[i].Ref != "" || !strings.Contains(string(recorded[i].Arguments), `"query":"probe"`) {
		t.Fatalf("search step missing or invalid: %v", recorded)
	}
	loaded := LoadedTools(recorded)
	if !slices.Equal(loaded, []string{"tool_b", "pending_metric"}) {
		t.Fatalf("LoadedTools = %v", loaded)
	}
	req.User, req.Loaded = viewer, append(req.Loaded, loaded...)
	_, specs := e.Prefix(&req)
	if names := toolNames(specs); !has(names, "tool_b") || has(names, SearchToolsName) {
		t.Fatalf("next run tools %v", names)
	}
}

func TestSearchToolsLimit(t *testing.T) {
	var tools []Tool
	for i := range 17 {
		tools = append(tools, tool(fmt.Sprintf("probe_%02d", i), "viewer", nil, ""))
	}
	e := NewMemory(nil)
	model := script(
		use("", call(SearchToolsName, `{"query":"probe"}`)),
		use("", call(SearchToolsName, `{"query":"probe","limit":100}`)),
		say("完成。"),
	)
	res := mustRun(t, e, t.Context(), Request{Model: model, Role: RoleAssistant, Tools: tools})
	if res.Status != StatusCompleted {
		t.Fatalf("status = %s", res.Status)
	}
	var counts []int
	for _, step := range steps(t, e, res.RunID) {
		if step.Name == SearchToolsName {
			counts = append(counts, len(LoadedTools([]Step{step})))
		}
	}
	if !slices.Equal(counts, []int{5, 10}) {
		t.Fatalf("tools loaded per search = %v, want [5 10]", counts)
	}
}

func TestDeclareToolSearch(t *testing.T) {
	var tools []Tool
	for i := range declareAll + 1 {
		tool := tool(fmt.Sprintf("tool_%02d", i), "viewer", nil, "")
		tool.Category = "日志"
		if i%2 == 1 {
			tool.Category = "指标"
		}
		tools = append(tools, tool)
	}
	e := NewMemory(nil)
	req := Request{User: viewer, Role: RoleAssistant, Tools: tools[:declareAll]}
	small, _ := e.Prefix(&req)
	if n := strings.Count(small, "\n- tool_"); n != declareAll {
		t.Fatalf("listed %d tools, want %d", n, declareAll)
	}
	if !(strings.Index(small, "- tool_01：") < strings.Index(small, "- tool_03：") &&
		strings.Index(small, "- tool_03：") < strings.Index(small, "- tool_00：")) {
		t.Fatalf("small list is out of category or name order: %s", small)
	}
	req.Tools = tools
	large, specs := e.Prefix(&req)
	if strings.Contains(large, "\n- tool_") || !strings.Contains(large, "search_tools") ||
		!strings.Contains(large, "- 指标：15 个\n- 日志：16 个") || !has(toolNames(specs), SearchToolsName) {
		t.Fatalf("unexpected category list: %s", large)
	}
	slices.Reverse(tools)
	if reversed, _ := e.Prefix(&req); reversed != large {
		t.Fatal("the category list depends on registration order")
	}
	req.Loaded = []string{"tool_00"}
	if prompt, _ := e.Prefix(&req); strings.Count(prompt, "\n- tool_") != declareAll || strings.Contains(prompt, "- tool_00：") {
		t.Fatalf("already loaded tool affected the declaration threshold: %s", prompt)
	}
}
