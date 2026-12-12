package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/llm"
)

// gauge counts the calls running at the same time and the most there ever were.
type gauge struct {
	now, most atomic.Int32
}

func (g *gauge) enter() {
	n := g.now.Add(1)
	for {
		m := g.most.Load()
		if n <= m || g.most.CompareAndSwap(m, n) {
			return
		}
	}
}

func (g *gauge) leave() { g.now.Add(-1) }

// reader is a read-only tool that takes d and answers content.
func reader(name string, g *gauge, d time.Duration, content string) Tool {
	return Tool{Name: name, Description: "test tool " + name, Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", ReadOnly: true,
		Run: func(ctx context.Context, _ auth.User, _ json.RawMessage) (ToolResult, error) {
			g.enter()
			defer g.leave()
			select {
			case <-time.After(d):
				return ToolResult{Content: content, Summary: name + " ok"}, nil
			case <-ctx.Done():
				return ToolResult{}, ctx.Err()
			}
		}}
}

func callsOf(names ...string) []llm.ToolCall {
	calls := make([]llm.ToolCall, len(names))
	for i, name := range names {
		calls[i] = llm.ToolCall{ID: fmt.Sprintf("c%d", i+1), Name: name, Arguments: json.RawMessage(`{}`)}
	}
	return calls
}

// The read-only calls of a turn run together, no more than the concurrency at once; their refs,
// steps and replies follow the order of the calls, while each step ends as its call finishes.
func TestReadOnlyCallsRunTogetherInOrder(t *testing.T) {
	e := newEngine(t)
	e.SetToolConcurrency(4)
	var g gauge
	// The first call is the slowest: in order it would also finish first.
	tools := []Tool{
		reader("t1", &g, 400*time.Millisecond, `{"n":1}`), reader("t2", &g, 300*time.Millisecond, `{"n":2}`),
		reader("t3", &g, 200*time.Millisecond, `{"n":3}`), reader("t4", &g, 100*time.Millisecond, `{"n":4}`),
		reader("t5", &g, 50*time.Millisecond, `{"n":5}`),
	}
	model := script(use("", callsOf("t1", "t2", "t3", "t4", "t5")...), say("好"))
	var mu sync.Mutex
	var ended []string
	started := time.Now()
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: tools, OnEvent: func(ev Event) {
		if ev.Type == EventStepEnd {
			mu.Lock()
			ended = append(ended, ev.Step.Name)
			mu.Unlock()
		}
	}})
	took := time.Since(started)
	if res.Status != StatusCompleted {
		t.Fatalf("status %s", res.Status)
	}
	if most := g.most.Load(); most < 2 || most > 4 {
		t.Fatalf("%d calls at once, want 2 to 4", most)
	}
	if took >= 1050*time.Millisecond {
		t.Fatalf("took %s: the calls did not overlap", took)
	}
	replies := toolMessages(model.request(t, 1))
	for i, reply := range replies {
		ref := fmt.Sprintf("E%d", i+1)
		if reply.ToolCallID != fmt.Sprintf("c%d", i+1) || !strings.Contains(reply.Text, "["+ref+"] 工具 t"+fmt.Sprint(i+1)) || !strings.Contains(reply.Text, fmt.Sprintf(`{"n":%d}`, i+1)) {
			t.Fatalf("reply %d out of order: %+v", i, reply)
		}
	}
	var shape []string
	for _, s := range steps(t, e, res.RunID) {
		if s.Kind == StepTool {
			shape = append(shape, s.Name+":"+s.Ref+":"+s.Status)
		}
	}
	if strings.Join(shape, ",") != "t1:E1:ok,t2:E2:ok,t3:E3:ok,t4:E4:ok,t5:E5:ok" {
		t.Fatalf("steps %v", shape)
	}
	if ended[0] == "t1" || ended[len(ended)-1] != "t1" {
		t.Fatalf("steps ended in the order %v, want the order they finished", ended)
	}
}

// The same turn, run twice, gives the model the same history: refs and order do not depend on timing.
func TestBatchIsDeterministic(t *testing.T) {
	e := newEngine(t)
	var texts []string
	for range 3 {
		var g gauge
		model := script(use("", callsOf("a", "b", "c")...), say("好"))
		mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{
			reader("a", &g, time.Duration(len(texts)%2)*30*time.Millisecond, "A"), reader("b", &g, 10*time.Millisecond, "B"), reader("c", &g, 0, "C")}})
		var joined []string
		for _, m := range toolMessages(model.request(t, 1)) {
			joined = append(joined, m.ToolCallID+"="+m.Text)
		}
		texts = append(texts, strings.Join(joined, "|"))
	}
	if texts[0] != texts[1] || texts[1] != texts[2] {
		t.Fatalf("histories differ:\n%s\n%s\n%s", texts[0], texts[1], texts[2])
	}
}

// One call that is not read-only makes the whole turn run one by one, in order, as before; a tool
// that hands the turn back (ask_user) still stops the calls after it.
func TestMixedBatchRunsInOrder(t *testing.T) {
	e := newEngine(t)
	var g gauge
	var after counter
	ask := Tool{Name: "ask_user", Description: "ask", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer",
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "已提问", EndRun: true}, nil
		}}
	model := script(use("", callsOf("r1", "r2")...), use("先问一下", callsOf("r1", "ask_user", "later")...))
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{
		reader("r1", &g, 50*time.Millisecond, "1"), reader("r2", &g, 50*time.Millisecond, "2"), ask, tool("later", "viewer", &after, "x")}})
	if res.Status != StatusCompleted || after.n() != 0 {
		t.Fatalf("status %s, later ran %d times", res.Status, after.n())
	}
	if g.most.Load() != 2 {
		t.Fatalf("the read-only turn ran %d at once", g.most.Load())
	}
	// The second turn mixed in ask_user: r1 ran alone, before it.
	var g2 gauge
	model = script(use("", callsOf("r1", "plain", "r2")...), say("好"))
	var plain counter
	mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{
		reader("r1", &g2, 50*time.Millisecond, "1"), reader("r2", &g2, 50*time.Millisecond, "2"), tool("plain", "viewer", &plain, "p")}})
	if g2.most.Load() != 1 || plain.n() != 1 {
		t.Fatalf("a turn with a tool not marked read-only ran %d at once", g2.most.Load())
	}
}

// With a concurrency of 1 every call runs in turn.
func TestConcurrencyOneRunsInTurn(t *testing.T) {
	e := newEngine(t)
	e.SetToolConcurrency(1)
	var g gauge
	model := script(use("", callsOf("a", "b", "c")...), say("好"))
	mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{reader("a", &g, 20*time.Millisecond, "A"), reader("b", &g, 20*time.Millisecond, "B"), reader("c", &g, 20*time.Millisecond, "C")}})
	if g.most.Load() != 1 {
		t.Fatalf("%d at once", g.most.Load())
	}
}

// A call that fails, panics, times out or is refused fails alone; the others of its turn come back.
func TestBatchFailuresStayWithTheirCall(t *testing.T) {
	e := newEngine(t)
	var g gauge
	failing := Tool{Name: "bad", Description: "bad", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			return ToolResult{}, &UserError{Message: "数据源不可用：连接 Loki 异常"}
		}}
	panicking := Tool{Name: "boom", Description: "boom", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) { panic("nil map") }}
	strict := Tool{Name: "strict", Description: "strict", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`), MinRole: "viewer", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "never"}, nil
		}}
	model := script(use("", callsOf("good", "bad", "boom", "slow", "strict", "nosuch", "good")...), say("好"))
	res := mustRun(t, e, context.Background(), Request{Model: model, Limits: Limits{ToolTimeout: 150 * time.Millisecond},
		Tools: []Tool{reader("good", &g, 10*time.Millisecond, `{"ok":true}`), failing, panicking, reader("slow", &g, time.Hour, "late"), strict}})
	if res.Status != StatusCompleted {
		t.Fatalf("status %s", res.Status)
	}
	replies := toolMessages(model.request(t, 1))
	if len(replies) != 7 {
		t.Fatalf("%d replies", len(replies))
	}
	want := []struct {
		err  bool
		text string
	}{{false, `{"ok":true}`}, {true, "连接 Loki 异常"}, {true, "工具内部出错"}, {true, "内没有返回"}, {true, "参数没有通过校验"}, {true, "没有名为 nosuch 的工具"}, {false, `{"ok":true}`}}
	for i, w := range want {
		if replies[i].IsError != w.err || !strings.Contains(replies[i].Text, w.text) || replies[i].ToolCallID != fmt.Sprintf("c%d", i+1) {
			t.Errorf("reply %d: %+v, want error=%v with %q", i, replies[i], w.err, w.text)
		}
	}
	// Refs go to the calls that ran, in order: the refused ones have none.
	var refs []string
	for _, s := range steps(t, e, res.RunID) {
		if s.Kind == StepTool {
			refs = append(refs, s.Name+":"+s.Ref)
		}
	}
	if strings.Join(refs, ",") != "good:E1,bad:E2,boom:E3,slow:E4,strict:,nosuch:,good:E5" {
		t.Fatalf("refs %v", refs)
	}
}

// Cancelling the run reaches every call still running, through its context, and the run ends at once.
func TestCancelReachesRunningCalls(t *testing.T) {
	e := newEngine(t)
	var g gauge
	ctx, cancel := context.WithCancel(context.Background())
	var seen atomic.Int32
	waiting := func(name string) Tool {
		return Tool{Name: name, Description: name, Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", ReadOnly: true,
			Run: func(tctx context.Context, _ auth.User, _ json.RawMessage) (ToolResult, error) {
				g.enter()
				defer g.leave()
				if g.now.Load() == 3 {
					cancel()
				}
				<-tctx.Done()
				if errors.Is(tctx.Err(), context.Canceled) {
					seen.Add(1)
				}
				return ToolResult{}, tctx.Err()
			}}
	}
	model := script(use("", callsOf("w1", "w2", "w3")...), say("不会到这里"))
	started := time.Now()
	res := mustRun(t, e, ctx, Request{Model: model, Tools: []Tool{waiting("w1"), waiting("w2"), waiting("w3")}})
	if res.Status != StatusCancelled || model.calls() != 1 {
		t.Fatalf("status %s after %d model calls", res.Status, model.calls())
	}
	if seen.Load() != 3 || time.Since(started) > 5*time.Second {
		t.Fatalf("%d of 3 calls saw the cancellation", seen.Load())
	}
	for _, s := range steps(t, e, res.RunID) {
		if s.Kind == StepTool && (s.Status != StepError || s.Error != msgCancelled) {
			t.Fatalf("step %s: %s %q", s.Name, s.Status, s.Error)
		}
	}
}

// A turn cut off at the output limit runs none of its calls, read-only or not.
func TestCutOffBatchRunsNothing(t *testing.T) {
	e := newEngine(t)
	var g gauge
	cut := func(llm.Request) (llm.Response, error) {
		return llm.Response{ToolCalls: callsOf("a", "b"), StopReason: llm.StopMaxTokens}, nil
	}
	model := script(cut, say("好"))
	mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{reader("a", &g, 0, "A"), reader("b", &g, 0, "B")}})
	if g.most.Load() != 0 {
		t.Fatal("a call of a cut-off turn ran")
	}
}

func TestTurnStateSetsRunBeforeNeeds(t *testing.T) {
	e := newEngine(t)
	e.SetToolConcurrency(4)
	const used = "技能已调用"
	check := func(t *testing.T, names ...string) {
		t.Helper()
		var mu sync.Mutex
		var loaded bool
		load := Tool{
			Name: "load", Description: "load state", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer",
			ReadOnly: true, TurnState: TurnStateSets,
			Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
				time.Sleep(30 * time.Millisecond)
				mu.Lock()
				loaded = true
				mu.Unlock()
				return ToolResult{Content: "已加载"}, nil
			},
		}
		useSkill := Tool{
			Name: "use", Description: "use loaded state", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer",
			ReadOnly: true, TurnState: TurnStateNeeds,
			Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
				mu.Lock()
				defer mu.Unlock()
				if !loaded {
					return ToolResult{}, &UserError{Message: "先加载"}
				}
				return ToolResult{Content: used}, nil
			},
		}
		calls := callsOf(names...)
		model := script(use("", calls...), say("好"))
		res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{load, useSkill}})
		if res.Status != StatusCompleted {
			t.Fatalf("calls %v: status %s", names, res.Status)
		}
		uses := 0
		for _, s := range steps(t, e, res.RunID) {
			if s.Kind == StepTool && s.Name == "use" {
				uses++
				if s.Status != StepOK {
					t.Fatalf("calls %v: step %s: %s %q", names, s.Ref, s.Status, s.Error)
				}
			}
		}
		if uses != len(calls)-1 {
			t.Fatalf("calls %v: got %d use steps, want %d", names, uses, len(calls)-1)
		}
		replies := toolMessages(model.request(t, 1))
		if len(replies) != len(calls) {
			t.Fatalf("calls %v: replies %+v", names, replies)
		}
		for i, call := range calls {
			reply := replies[i]
			if call.Name == "use" && (reply.ToolCallID != call.ID || reply.IsError || !strings.Contains(reply.Text, used)) {
				t.Fatalf("calls %v: reply %d: %+v", names, i, reply)
			}
		}
	}
	// The delayed load must still finish before use, including under -race and repeated -count runs.
	for range 50 {
		check(t, "load", "use")
	}
	check(t, "use", "load")

	t.Run("waiting needs leave slots available", func(t *testing.T) {
		e.SetToolConcurrency(2)
		check(t, "use", "use", "use", "load")
	})
}

func TestIndependentReadersDoNotWaitForSets(t *testing.T) {
	e := newEngine(t)
	e.SetToolConcurrency(4)
	var g gauge
	var mu sync.Mutex
	var loadEnded, useStarted time.Time
	const used = "技能已调用"
	load := reader("load", &g, 200*time.Millisecond, "已加载")
	load.TurnState = TurnStateSets
	runLoad := load.Run
	load.Run = func(ctx context.Context, user auth.User, args json.RawMessage) (ToolResult, error) {
		result, err := runLoad(ctx, user, args)
		mu.Lock()
		loadEnded = time.Now()
		mu.Unlock()
		return result, err
	}
	useSkill := Tool{
		Name: "use", Description: "use loaded state", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer",
		ReadOnly: true, TurnState: TurnStateNeeds,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			started := time.Now()
			mu.Lock()
			useStarted = started
			mu.Unlock()
			return ToolResult{Content: used}, nil
		},
	}
	model := script(use("", callsOf("load", "r1", "r2", "use")...), say("好"))
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{
		load, reader("r1", &g, 100*time.Millisecond, "1"), reader("r2", &g, 100*time.Millisecond, "2"), useSkill,
	}})
	if res.Status != StatusCompleted {
		t.Fatalf("status %s", res.Status)
	}
	if most := g.most.Load(); most < 3 {
		t.Fatalf("%d calls at once, want load and both readers", most)
	}
	mu.Lock()
	defer mu.Unlock()
	if loadEnded.IsZero() || !loadEnded.Before(useStarted) {
		t.Fatalf("load ended at %v, use started at %v", loadEnded, useStarted)
	}
	replies := toolMessages(model.request(t, 1))
	if len(replies) != 4 || replies[3].IsError || !strings.Contains(replies[3].Text, used) {
		t.Fatalf("replies %+v", replies)
	}
}
