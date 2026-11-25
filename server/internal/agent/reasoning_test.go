package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/llm"
)

// secretSignature marks the opaque state in these tests: it must never leave the server.
const secretSignature = "SIG-must-stay-on-the-server"

func thought(text string) *llm.Reasoning {
	return &llm.Reasoning{Text: text, State: json.RawMessage(`[{"type":"thinking","thinking":"` + text + `","signature":"` + secretSignature + `"}]`)}
}

func intPtr(n int) *int { return &n }

// thinking answers like a model that thinks first: the thinking streams, then the answer comes back with it.
func thinking(r *llm.Reasoning, resp llm.Response) turn {
	return func(req llm.Request) (llm.Response, error) {
		if req.OnReasoning != nil {
			req.OnReasoning(r.Text)
		}
		resp.Reasoning = r
		return resp, nil
	}
}

// lockedBuffer is a log sink a run may write to from its goroutine.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestStorableReasoning(t *testing.T) {
	if StorableReasoning(nil) != nil || StorableReasoning(&llm.Reasoning{}) != nil {
		t.Fatal("no thinking is stored as some")
	}
	limit := &llm.Reasoning{Text: strings.Repeat("a", MaxStoredReasoning-2), State: json.RawMessage(`[]`)}
	if StorableReasoning(limit) != limit {
		t.Fatal("thinking at the limit is not kept")
	}
	over := &llm.Reasoning{Text: strings.Repeat("a", MaxStoredReasoning-1), State: json.RawMessage(`[]`)}
	if StorableReasoning(over) != nil {
		t.Fatal("thinking over the limit is kept")
	}
	if text, state := ReasoningParams(over); text != nil || state != nil {
		t.Fatalf("thinking over the limit goes to the columns: %v %v", text, state)
	}
}

func TestAddUsagePreservesUnknown(t *testing.T) {
	var spent usageTotal
	addUsage(&spent, llm.Usage{InputTokens: 10})
	if spent.InputTokens != 10 || spent.OutputTokens != 0 || spent.CacheRead != nil || spent.CacheWrite != nil || spent.Thinking != nil {
		t.Fatalf("usage without optional counts: %+v", spent)
	}
	addUsage(&spent, llm.Usage{InputTokens: 20, OutputTokens: 1, CacheRead: intPtr(3), CacheWrite: intPtr(4), Thinking: intPtr(6)})
	addUsage(&spent, llm.Usage{})
	if spent.CacheRead == nil || *spent.CacheRead != 3 || spent.CacheWrite == nil || *spent.CacheWrite != 4 || spent.Thinking == nil || *spent.Thinking != 6 {
		t.Fatalf("usage after one reported value: %+v", spent)
	}
	addUsage(&spent, llm.Usage{InputTokens: 30, OutputTokens: 2, CacheRead: intPtr(12), CacheWrite: intPtr(5), Thinking: intPtr(7)})
	if spent.InputTokens != 60 || spent.OutputTokens != 3 || spent.CacheRead == nil || *spent.CacheRead != 15 ||
		spent.CacheWrite == nil || *spent.CacheWrite != 9 || spent.Thinking == nil || *spent.Thinking != 13 {
		t.Fatalf("usage after two reported values: %+v", spent)
	}
}

func TestModelUsageTellsUnknownFromZero(t *testing.T) {
	u := modelUsage(llm.Response{StopReason: llm.StopEnd}, llm.Usage{}, nil)
	if u.StopReason == nil || *u.StopReason != llm.StopEnd || u.StopReasonRaw != nil || u.InputTokens != nil || u.OutputTokens != nil ||
		u.CacheReadTokens != nil || u.CacheWriteTokens != nil || u.ThinkingTokens != nil || u.ToolCalls == nil || *u.ToolCalls != 0 {
		t.Fatalf("usage the service did not report: %+v", u)
	}
	u = modelUsage(llm.Response{StopReason: llm.StopToolUse, ToolCalls: []llm.ToolCall{call("one", "{}"), call("two", "{}")}},
		llm.Usage{InputTokens: 100, CacheRead: intPtr(0)}, nil)
	if *u.InputTokens != 100 || u.OutputTokens == nil || *u.OutputTokens != 0 || u.CacheReadTokens == nil || *u.CacheReadTokens != 0 ||
		u.CacheWriteTokens != nil || u.ToolCalls == nil || *u.ToolCalls != 2 {
		t.Fatalf("reported usage: %+v", u)
	}
	if u := modelUsage(llm.Response{StopReason: llm.StopEnd, StopReasonRaw: "end_turn"}, llm.Usage{InputTokens: 30}, errors.New("down")); u.StopReason != nil || u.StopReasonRaw != nil ||
		u.InputTokens == nil || *u.InputTokens != 30 || u.ToolCalls != nil {
		t.Fatalf("a failed call: %+v", u)
	}
}

// Every model step records how it ended, its tokens (unknown where the service said nothing) and
// its thinking; the run hands back the thinking of its last turn. Lists leave the thinking out.
func TestModelStepsRecordUsageAndReasoning(t *testing.T) {
	e := newEngine(t)
	first, last := thought("先查主机"), thought("三台都在线")
	model := script(
		thinking(first, llm.Response{ToolCalls: []llm.ToolCall{call("query_devices", `{}`)}, StopReason: llm.StopToolUse, StopReasonRaw: "tool_calls",
			Usage: llm.Usage{InputTokens: 1200, OutputTokens: 40, CacheRead: intPtr(1000), CacheWrite: intPtr(0), Thinking: intPtr(25)}}),
		thinking(last, llm.Response{Text: "共 3 台", StopReason: llm.StopEnd, StopReasonRaw: "stop_sequence"}),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("query_devices", "viewer", nil, `{"hosts":3}`)}})
	if res.Status != StatusCompleted || res.Reasoning != last {
		t.Fatalf("result %s, reasoning %+v", res.Status, res.Reasoning)
	}
	// Within the run the thinking goes back with its answer.
	if got := model.request(t, 1).Messages[1].Reasoning; got != first {
		t.Fatalf("second turn sent thinking %+v", got)
	}

	got := steps(t, e, res.RunID)
	if len(got) != 3 || got[0].Kind != StepModel || got[1].Kind != StepTool || got[2].Kind != StepModel {
		t.Fatalf("steps %+v", got)
	}
	u := got[0].Usage
	if u == nil || *u.StopReason != llm.StopToolUse || *u.InputTokens != 1200 || *u.OutputTokens != 40 || *u.CacheReadTokens != 1000 ||
		*u.CacheWriteTokens != 0 || *u.ThinkingTokens != 25 || u.StopReasonRaw == nil || *u.StopReasonRaw != "tool_calls" {
		t.Fatalf("first model step usage %+v", u)
	}
	u = got[2].Usage
	if u == nil || *u.StopReason != llm.StopEnd || u.StopReasonRaw == nil || *u.StopReasonRaw != "stop_sequence" || u.InputTokens != nil || u.OutputTokens != nil || u.CacheReadTokens != nil || u.CacheWriteTokens != nil || u.ThinkingTokens != nil {
		t.Fatalf("last model step usage %+v", u)
	}
	if got[1].Usage != nil || got[0].Reasoning != nil {
		t.Fatalf("tool step usage %+v, listed thinking %+v", got[1].Usage, got[0].Reasoning)
	}

	for i, want := range map[int]*llm.Reasoning{0: first, 2: last} {
		one, err := e.Step(context.Background(), got[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		if one.Reasoning == nil || one.Reasoning.Text != want.Text || !bytes.Equal(one.Reasoning.State, want.State) {
			t.Fatalf("step %d thinking %+v", i, one.Reasoning)
		}
		raw, _ := json.Marshal(one)
		if bytes.Contains(raw, []byte(secretSignature)) || bytes.Contains(raw, []byte(want.Text)) || !bytes.Contains(raw, []byte(`"usage":{"stop_reason"`)) || !bytes.Contains(raw, []byte(`"stop_reason_raw":"`)) {
			t.Fatalf("step as JSON: %s", raw)
		}
	}
}

// Thinking too large to keep is not stored at all, and the step says nothing of it.
func TestOversizedReasoningIsNotStored(t *testing.T) {
	e := newEngine(t)
	big := &llm.Reasoning{Text: strings.Repeat("想", MaxStoredReasoning/3+1)}
	res := mustRun(t, e, context.Background(), Request{Model: script(thinking(big, llm.Response{Text: "好", StopReason: llm.StopEnd}))})
	got := steps(t, e, res.RunID)
	one, err := e.Step(context.Background(), got[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if one.Reasoning != nil {
		t.Fatalf("oversized thinking stored: %d bytes", len(one.Reasoning.Text))
	}
	var text *string
	var state []byte
	if err := testPool.QueryRow(context.Background(), `SELECT reasoning_text, reasoning_state FROM agent_steps WHERE id = $1`, one.ID).Scan(&text, &state); err != nil {
		t.Fatal(err)
	}
	if text != nil || state != nil {
		t.Fatal("oversized thinking left something in the row")
	}
}

// The state of the thinking reaches neither the events of a run nor its log, also when a turn fails.
func TestReasoningStateStaysOffEventsAndLogs(t *testing.T) {
	e := newEngine(t)
	var logs lockedBuffer
	e.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	model := script(
		thinking(thought("先查主机"), llm.Response{ToolCalls: []llm.ToolCall{call("query_devices", `{}`)}, StopReason: llm.StopToolUse}),
		func(llm.Request) (llm.Response, error) { return llm.Response{}, errors.New("500 upstream") },
	)
	var mu sync.Mutex
	var events []Event
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("query_devices", "viewer", nil, `{"hosts":3}`)},
		OnEvent: func(ev Event) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		}})
	if res.Status != StatusFailed || res.Reasoning != nil {
		t.Fatalf("result %s, reasoning %+v", res.Status, res.Reasoning)
	}
	raw, _ := json.Marshal(events)
	if bytes.Contains(raw, []byte(secretSignature)) || !bytes.Contains(raw, []byte(`"type":"thinking"`)) {
		t.Fatalf("events: %s", raw)
	}
	if out := logs.String(); !strings.Contains(out, "model call failed") || strings.Contains(out, secretSignature) {
		t.Fatalf("log: %s", out)
	}
	if got := steps(t, e, res.RunID); got[2].Usage == nil || got[2].Usage.StopReason != nil || got[2].Usage.InputTokens != nil {
		t.Fatalf("failed turn usage %+v", got[2].Usage)
	}
}

// A turn that fails leaves the run's text and thinking from one turn: the last text and the thinking
// of the turn that wrote it, not the empty thinking of the failed call (nor that of a later turn
// that only called tools); a reply cut off while it streamed keeps that text and no thinking.
func TestFailedTurnKeepsTheThinkingOfTheText(t *testing.T) {
	wrote, toolsOnly := thought("先查主机"), thought("再查日志")
	late := func(text string) turn {
		return func(llm.Request) (llm.Response, error) {
			time.Sleep(time.Second) // past the run's time
			return llm.Response{Text: text, StopReason: llm.StopEnd}, nil
		}
	}
	for _, c := range []struct {
		name, streamed, text string
		reasoning            *llm.Reasoning
	}{
		{"nothing streamed", "", "我先查主机", wrote},
		{"cut off while streaming", "写到一半", "写到一半", nil},
	} {
		e := newEngine(t)
		model := script(
			thinking(wrote, llm.Response{Text: "我先查主机", ToolCalls: []llm.ToolCall{call("query_devices", `{}`)}, StopReason: llm.StopToolUse}),
			thinking(toolsOnly, llm.Response{ToolCalls: []llm.ToolCall{call("query_devices", `{"page":2}`)}, StopReason: llm.StopToolUse}),
			late(c.streamed),
		)
		res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("query_devices", "viewer", nil, `{"hosts":3}`)},
			Limits: Limits{MaxDuration: 500 * time.Millisecond}})
		if res.Status != StatusLimit || res.StopReason != StopMaxDuration || model.calls() != 3 {
			t.Fatalf("%s: result %s / %s after %d calls", c.name, res.Status, res.StopReason, model.calls())
		}
		if res.Text != c.text || res.Reasoning != c.reasoning {
			t.Fatalf("%s: text %q, reasoning %+v", c.name, res.Text, res.Reasoning)
		}
	}
}
