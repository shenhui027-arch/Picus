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

// A service that caches prefixes gets every tool in full when neither an explicit resident set
// nor role-tagged resident tools are present.
func TestCachedPrefixKeepsTheTools(t *testing.T) {
	e := newEngine(t)
	var b counter
	model := caching{script(use("", call("tool_b", `{}`)), say("好。"))}
	res := mustRun(t, e, context.Background(), Request{Kind: KindChat, User: viewer, Model: model, Role: RoleInvestigation, Tools: loadingTools(&b)})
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

// On prefix-caching providers (DeepSeek / OpenAI), RoleAssistant keeps lazy tool loading active
// against its compact role-tagged resident core set, while preserving the resident prefix order
// across turns as additional tools are loaded on demand.
func TestCachedPrefixAssistantLazyTools(t *testing.T) {
	e := NewMemory(nil)
	var logCalls, traceCalls counter
	tools := []Tool{
		func() Tool {
			tl := tool("query_logql", "viewer", &logCalls, "logs")
			tl.Category = "日志"
			return tl
		}(),
		func() Tool {
			tl := tool("query_promql", "viewer", nil, "metrics")
			tl.Resident = []string{RoleAssistant}
			return tl
		}(),
		func() Tool {
			tl := tool("query_traces", "viewer", &traceCalls, "traces")
			tl.Category = "调用链"
			return tl
		}(),
		func() Tool {
			tl := tool("get_service_overview", "viewer", nil, "overview")
			tl.Resident = []string{RoleAssistant}
			return tl
		}(),
		func() Tool {
			tl := tool("query_kube", "viewer", nil, "pods")
			tl.Category = "容器"
			return tl
		}(),
		func() Tool {
			tl := tool("show_ui", "viewer", nil, "ui")
			tl.Resident = []string{RoleAssistant}
			return tl
		}(),
	}
	model := caching{script(
		use("", call(LoadToolsName, `{"names":["query_traces"]}`)),
		use("", call("query_traces", `{}`), call(LoadToolsName, `{"names":["query_logql"]}`)),
		use("", call("query_logql", `{}`)),
		say("已完成排查。"),
	)}
	req := Request{Kind: KindChat, User: viewer, Model: model, Role: RoleAssistant, Tools: tools}
	system, prefixSpecs := e.Prefix(&req)
	res := mustRun(t, e, context.Background(), req)
	if res.Status != StatusCompleted || traceCalls.n() != 1 || logCalls.n() != 1 {
		t.Fatalf("result %+v, trace=%d, log=%d", res, traceCalls.n(), logCalls.n())
	}

	first := model.request(t, 0)
	if first.System != system || !reflect.DeepEqual(first.Tools, prefixSpecs) {
		t.Fatal("first turn prefix differed from Prefix()")
	}
	firstNames := toolNames(first.Tools)
	wantResident := []string{"query_promql", "get_service_overview", "show_ui"}
	if len(firstNames) < len(wantResident) || !slices.Equal(firstNames[:len(wantResident)], wantResident) {
		t.Fatalf("first turn resident prefix = %v, want prefix %v", firstNames, wantResident)
	}
	if !slices.Contains(firstNames, LoadToolsName) || !slices.Contains(firstNames, SearchToolsName) {
		t.Fatalf("first turn missing load/search meta tools: %v", firstNames)
	}
	for _, unloaded := range []string{"query_logql", "query_traces", "query_kube"} {
		if slices.Contains(firstNames, unloaded) {
			t.Fatalf("unloaded tool %s leaked into first turn: %v", unloaded, firstNames)
		}
	}

	second := model.request(t, 1)
	third := model.request(t, 2)
	for i, reqTurn := range []llm.Request{second, third} {
		if reqTurn.System != first.System {
			t.Fatalf("turn %d changed system prompt", i+1)
		}
		names := toolNames(reqTurn.Tools)
		if !slices.Equal(names[:len(wantResident)], wantResident) {
			t.Fatalf("turn %d shifted resident prefix: %v", i+1, names)
		}
		if slices.Contains(names, "query_kube") {
			t.Fatalf("turn %d unexpectedly exposed unloaded tool query_kube: %v", i+1, names)
		}
	}
	if !slices.Contains(toolNames(second.Tools), "query_traces") || slices.Contains(toolNames(second.Tools), "query_logql") {
		t.Fatalf("turn 2 tools = %v", toolNames(second.Tools))
	}
	if !slices.Contains(toolNames(third.Tools), "query_traces") || !slices.Contains(toolNames(third.Tools), "query_logql") {
		t.Fatalf("turn 3 tools = %v", toolNames(third.Tools))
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

func TestFixedPrefixFinalClosesNearWindowAndAvoidsRewrite(t *testing.T) {
	e := NewMemory(nil)
	bigResult := strings.Repeat("日志正文", 800) // ~9600 bytes (~3200 estimated tokens)
	model := checking{script(
		use("", call("query_logs", `{}`)),
		use("", call("query_logs", `{}`)),
		use("", call("submit_report", `{}`)),
	)}
	var events []Event
	res := mustRun(t, e, context.Background(), Request{
		Kind:          KindInvestigation,
		Model:         model,
		ContextWindow: 4000,
		Tools:         []Tool{tool("query_logs", "viewer", nil, bigResult)},
		Final:         &FinalTool{Name: "submit_report", Schema: json.RawMessage(`{"type":"object"}`)},
		OnEvent:       func(ev Event) { events = append(events, ev) },
	})
	if res.Status != StatusCompleted || len(res.Final) == 0 {
		t.Fatalf("expected closing turn to submit final cleanly, got %+v", res)
	}
	if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Type == EventNotice && strings.Contains(ev.Message, "结案轮") }) {
		t.Fatalf("expected closing notice, got %+v", events)
	}
	lastReq := model.request(t, model.calls()-1)
	var sawRefused, sawCompressed bool
	for _, m := range lastReq.Messages {
		if strings.Contains(m.Text, "结案轮里不再执行新的查询") {
			sawRefused = true
		}
		if strings.Contains(m.Text, "已省略") {
			sawCompressed = true
		}
	}
	if !sawRefused || sawCompressed {
		t.Fatalf("closing refusal=%v compressed=%v", sawRefused, sawCompressed)
	}

	// If FixedPrefix still hits window exhaustion before submitting, it settles as StopBudget instead of StatusFailed.
	overResult := strings.Repeat("日志正文", 1100) // ~13200 bytes (~4400 estimated tokens)
	overModel := checking{script(
		use("", call("query_logs", `{}`)),
		say("unused"),
	)}
	overRes := mustRun(t, e, context.Background(), Request{
		Kind:          KindInvestigation,
		Model:         overModel,
		ContextWindow: 4000,
		Tools:         []Tool{tool("query_logs", "viewer", nil, overResult)},
		Final:         &FinalTool{Name: "submit_report", Schema: json.RawMessage(`{"type":"object"}`)},
	})
	if overRes.Status != StatusLimit || overRes.StopReason != StopBudget {
		t.Fatalf("expected StopBudget fallback on FixedPrefix overflow, got %+v", overRes)
	}

	// Even if provider returns 400 context_length_exceeded first on a FixedPrefix Final run, settle cleanly as StopBudget.
	errModel := checking{script(
		use("", call("query_logs", `{}`)),
		fail(&llm.Error{Status: 400, Code: "context_length_exceeded"}),
	)}
	errRes := mustRun(t, e, context.Background(), Request{
		Kind:          KindInvestigation,
		Model:         errModel,
		ContextWindow: 100000,
		Tools:         []Tool{tool("query_logs", "viewer", nil, "short")},
		Final:         &FinalTool{Name: "submit_report", Schema: json.RawMessage(`{"type":"object"}`)},
	})
	if errRes.Status != StatusLimit || errRes.StopReason != StopBudget {
		t.Fatalf("expected StopBudget fallback on FixedPrefix 400 overflow, got %+v", errRes)
	}
}

func TestSteerRedactsSecretsBeforeModel(t *testing.T) {
	e := NewMemory(nil)
	steering := &Steering{}
	model := script(
		use("", call("query_logs", `{}`)),
		say("收到"),
	)
	var sentToModel string
	res := mustRun(t, e, context.Background(), Request{
		Kind:     KindChat,
		Model:    model,
		Tools:    []Tool{tool("query_logs", "viewer", nil, "ok")},
		Steering: steering,
		OnEvent: func(ev Event) {
			if ev.Type == EventStepEnd && ev.Step != nil && ev.Step.Name == "query_logs" {
				steering.Add("检查 postgres://app:secret123@db/prod")
			}
		},
	})
	if res.Status != StatusCompleted {
		t.Fatalf("unexpected res %+v", res)
	}
	for _, m := range model.request(t, 1).Messages {
		sentToModel += m.Text
	}
	if strings.Contains(sentToModel, "secret123") || !strings.Contains(sentToModel, "[REDACTED]") {
		t.Fatalf("steer secret leaked to model: %q", sentToModel)
	}
	steps, err := e.Steps(t.Context(), res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.Kind == StepSteer && (strings.Contains(s.Text, "secret123") || !strings.Contains(s.Text, "[REDACTED]")) {
			t.Fatalf("steer step kept unredacted secret: %+v", s)
		}
	}
}
