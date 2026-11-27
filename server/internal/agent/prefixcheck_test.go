package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"picus/internal/llm"
)

// checking is a model that checks the prefix of the thinking sent back (llm.FixedPrefix).
type checking struct{ *fakeModel }

func (checking) FixedPrefix() bool { return true }

// For such a model the tools stay what they were on the first turn, every tool in full and no
// load_tools, whatever the role; Prefix gives the same.
func TestFixedPrefixKeepsTheTools(t *testing.T) {
	e := newEngine(t)
	var b counter
	model := checking{script(
		use("", call("tool_b", `{}`)),
		use("", call("tool_c", `{}`)),
		say("好。"),
	)}
	req := Request{Kind: KindChat, User: viewer, Model: model, Role: RoleAssistant, Tools: loadingTools(&b), Loaded: []string{"tool_c"},
		Resident: []string{"tool_a"}}
	res := mustRun(t, e, context.Background(), req)
	if res.Status != StatusCompleted || b.n() != 1 {
		t.Fatalf("result %+v, tool_b ran %d times", res, b.n())
	}
	first := model.request(t, 0)
	names := toolNames(first.Tools)
	for _, want := range []string{"tool_a", "tool_b", "tool_c"} {
		if !strings.Contains(strings.Join(names, ","), want) {
			t.Fatalf("first turn tools %v lack %s", names, want)
		}
	}
	if strings.Contains(strings.Join(names, ","), LoadToolsName) || strings.Contains(first.System, "可按需加载") {
		t.Fatalf("tools %v, system offers loading", names)
	}
	for i := 1; i < 3; i++ {
		if r := model.request(t, i); !reflect.DeepEqual(r.Tools, first.Tools) || r.System != first.System {
			t.Fatalf("turn %d changed the prefix", i)
		}
	}
	if system, specs := e.Prefix(&req); system != first.System || !reflect.DeepEqual(specs, first.Tools) {
		t.Fatal("Prefix differs from what the run sent")
	}
}

// Nothing a run already sent is rewritten for such a model: no compression near the window, and a
// request too long fails at once.
func TestFixedPrefixRewritesNothing(t *testing.T) {
	e := newEngine(t)
	waits := noWait(e)
	turns := []turn{}
	for i := 0; i <= keepRecentResults+1; i++ {
		turns = append(turns, use("", call("query_logs", `{"n":`+string(rune('0'+i))+`}`)))
	}
	turns = append(turns, fail(&llm.Error{Status: 400, Code: "context_length_exceeded"}), say("不该到这里。"))
	model := checking{script(turns...)}
	res := mustRun(t, e, context.Background(), Request{Model: model, ContextWindow: 1,
		Tools: []Tool{tool("query_logs", "viewer", nil, strings.Repeat("日志", 100))}})
	if res.Status != StatusFailed || res.ErrorReason.Code != ErrorContextTooLong || len(*waits) != 0 {
		t.Fatalf("result %+v", res)
	}
	n := model.calls()
	if n != keepRecentResults+3 {
		t.Fatalf("%d calls", n)
	}
	for i := 0; i < n; i++ {
		for _, m := range model.request(t, i).Messages {
			if strings.Contains(m.Text, "已省略") {
				t.Fatalf("turn %d sent a rewritten result", i)
			}
		}
	}
}

// caching is a model whose service caches the start of requests on its own (llm.CachesPrefix).
type caching struct{ *fakeModel }

func (caching) CachesPrefix() bool { return true }

// A service that caches prefixes gets every tool in full from the first turn, with no load_tools, so
// no turn of the run changes the start of the request.
func TestCachedPrefixKeepsTheTools(t *testing.T) {
	e := newEngine(t)
	var b counter
	model := caching{script(use("", call("tool_b", `{}`)), say("好。"))}
	res := mustRun(t, e, context.Background(), Request{Kind: KindChat, User: viewer, Model: model, Role: RoleAssistant, Tools: loadingTools(&b)})
	if res.Status != StatusCompleted || b.n() != 1 {
		t.Fatalf("result %+v, tool_b ran %d times", res, b.n())
	}
	first, second := model.request(t, 0), model.request(t, 1)
	names := strings.Join(toolNames(first.Tools), ",")
	if !strings.Contains(names, "tool_b") || strings.Contains(names, LoadToolsName) || strings.Contains(first.System, "可按需加载") {
		t.Fatalf("tools %s", names)
	}
	if !reflect.DeepEqual(first.Tools, second.Tools) || first.System != second.System {
		t.Fatal("the prefix changed between turns")
	}
	if llm.StableTools(script()) || !llm.StableTools(model) || !llm.StableTools(checking{script()}) {
		t.Fatal("StableTools")
	}
}

// A set of resident tools chosen for the run holds for such a service: what is not in it is declared
// and loaded on demand.
func TestCachedPrefixKeepsTheResidentSet(t *testing.T) {
	e := newEngine(t)
	model := caching{script(say("好。"))}
	mustRun(t, e, context.Background(), Request{Model: model, Role: RoleInvestigation, Tools: loadingTools(nil), Resident: []string{"tool_b"}})
	first := model.request(t, 0)
	names := strings.Join(toolNames(first.Tools), ",")
	if !strings.Contains(names, "tool_b") || strings.Contains(names, "tool_a") || !strings.Contains(names, LoadToolsName) ||
		!strings.Contains(first.System, "- tool_a") || strings.Contains(first.System, "- tool_b") {
		t.Fatalf("tools %s, system: %s", names, first.System)
	}
}

func TestInvestigationPrefetchKeepsTheResidentSet(t *testing.T) {
	var queried counter
	e := NewMemory(nil)
	model := caching{script(use("", call(LoadToolsName, `{"names":["tool_b"]}`)), say("完成。"))}
	req := Request{Kind: KindInvestigation, Model: model, User: viewer, Role: RoleInvestigation, Tools: loadingTools(&queried), Resident: []string{"tool_a"},
		Prefetch: []Prefetch{{Name: "tool_b", Arguments: json.RawMessage(`{}`)}}}
	system, specs := e.Prefix(&req)
	mustRun(t, e, t.Context(), req)
	first, second := model.request(t, 0), model.request(t, 1)
	if queried.n() != 1 || first.System != system || !reflect.DeepEqual(first.Tools, specs) {
		t.Fatalf("prefetch ran %d times, first tool definitions: %v", queried.n(), toolNames(first.Tools))
	}
	if !slices.Contains(toolNames(second.Tools), "tool_b") {
		t.Fatalf("load_tools did not expose tool_b: %v", toolNames(second.Tools))
	}
}
