package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// loadingTools: a resident for the assistant, b and c loaded on demand.
func loadingTools(b *counter) []Tool {
	a := tool("tool_a", "viewer", nil, "a")
	a.Resident = []string{RoleAssistant}
	tb := tool("tool_b", "viewer", b, "b 的数据")
	tb.Brief = "查 b 时用：返回 b 的数据。"
	tc := tool("tool_c", "viewer", nil, "c")
	tc.Description = "第三方工具的说明。后面还有很多细节。"
	tc.Source = "mcp:ext"
	return []Tool{a, tb, tc}
}

func TestLoadToolsBeforeCalling(t *testing.T) {
	e := newEngine(t)
	var b counter
	model := script(
		use("", call("tool_b", `{}`)),
		use("", call(LoadToolsName, `{"names":["tool_b","tool_a","nope"]}`)),
		use("", call("tool_b", `{}`)),
		say("b 正常 [E1]。"),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Role: RoleAssistant, Tools: loadingTools(&b)})
	if res.Status != StatusCompleted || b.n() != 1 {
		t.Fatalf("status %s, tool_b ran %d times", res.Status, b.n())
	}
	first := model.request(t, 0)
	if names := toolNames(first.Tools); slices.Contains(names, "tool_b") || !slices.Contains(names, "tool_a") || !slices.Contains(names, LoadToolsName) {
		t.Fatalf("first turn tools %v", names)
	}
	for _, line := range []string{"- tool_b：查 b 时用：返回 b 的数据。", "- tool_c（mcp:ext）：第三方工具的说明。"} {
		if !strings.Contains(first.System, line) {
			t.Fatalf("system prompt lacks %q:\n%s", line, first.System)
		}
	}
	if strings.Contains(first.System, "- tool_a") {
		t.Fatal("a resident tool is declared for loading")
	}
	refused := model.request(t, 1).Messages
	if text := refused[len(refused)-1].Text; !strings.Contains(text, "还没有加载") {
		t.Fatalf("unloaded call answered %q", text)
	}
	loaded := model.request(t, 2)
	if !slices.Contains(toolNames(loaded.Tools), "tool_b") || slices.Contains(toolNames(loaded.Tools), "tool_c") {
		t.Fatalf("after loading, tools %v", toolNames(loaded.Tools))
	}
	if text := loaded.Messages[len(loaded.Messages)-1].Text; !strings.Contains(text, "已加载：tool_b") || !strings.Contains(text, "不用加载：tool_a") || !strings.Contains(text, "没有这些工具：nope") {
		t.Fatalf("load_tools answered %q", text)
	}
	if loaded.System != first.System {
		t.Fatal("the system prompt changed within the run")
	}
	if got := LoadedTools(steps(t, e, res.RunID)); !slices.Equal(got, []string{"tool_b", "tool_a", "nope"}) {
		t.Fatalf("LoadedTools = %v", got)
	}
}

func TestLoadedEarlierInConversation(t *testing.T) {
	e := newEngine(t)
	model := script(say("好。"))
	mustRun(t, e, context.Background(), Request{Model: model, Role: RoleAssistant, Tools: loadingTools(nil), Loaded: []string{"tool_c", "unknown"}})
	names := toolNames(model.request(t, 0).Tools)
	if !slices.Contains(names, "tool_c") || slices.Contains(names, "tool_b") {
		t.Fatalf("tools %v", names)
	}
}

func TestNoRoleGivesEveryToolInFull(t *testing.T) {
	e := newEngine(t)
	model := script(say("好。"))
	mustRun(t, e, context.Background(), Request{Model: model, Tools: loadingTools(nil)})
	req := model.request(t, 0)
	names := toolNames(req.Tools)
	if !slices.Contains(names, "tool_b") || !slices.Contains(names, "tool_c") || slices.Contains(names, LoadToolsName) || strings.Contains(req.System, "可按需加载") {
		t.Fatalf("tools %v", names)
	}
}

func TestPrefetchLoadsItsTool(t *testing.T) {
	e := newEngine(t)
	var b counter
	model := script(say("好。"))
	mustRun(t, e, context.Background(), Request{Model: model, Role: RoleAssistant, Tools: loadingTools(&b),
		Prefetch: []Prefetch{{Name: "tool_b", Arguments: json.RawMessage(`{}`)}}})
	if b.n() != 1 || !slices.Contains(toolNames(model.request(t, 0).Tools), "tool_b") {
		t.Fatalf("prefetch ran %d times, tools %v", b.n(), toolNames(model.request(t, 0).Tools))
	}
}

func TestBriefOf(t *testing.T) {
	for in, want := range map[string]string{
		"查日志。返回日志行。":                   "查日志。",
		"Reads logs. Returns lines.":   "Reads logs.",
		"no stop\nat all":              "no stop at all",
		strings.Repeat("长", 130) + "。": strings.Repeat("长", 119) + "…",
	} {
		if got := BriefOf(in); got != want {
			t.Errorf("BriefOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadedToolsIgnoresOthers(t *testing.T) {
	parent := int64(1)
	got := LoadedTools([]Step{
		{Kind: StepTool, Name: LoadToolsName, Status: StepOK, Arguments: json.RawMessage(`{"names":["x"]}`)},
		{Kind: StepTool, Name: LoadToolsName, Status: StepError, Arguments: json.RawMessage(`{"names":["y"]}`)},
		{Kind: StepTool, Name: LoadToolsName, Status: StepOK, ParentStepID: &parent, Arguments: json.RawMessage(`{"names":["z"]}`)},
		{Kind: StepTool, Name: "other", Status: StepOK, Arguments: json.RawMessage(`{"names":["w"]}`)},
		{Kind: StepTool, Name: LoadToolsName, Status: StepOK, Arguments: json.RawMessage(`{"names":["x"," v "]}`)},
	})
	if !slices.Equal(got, []string{"x", "v"}) {
		t.Fatalf("LoadedTools = %v", got)
	}
}
