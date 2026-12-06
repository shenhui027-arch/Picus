package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"picus/internal/llm"
)

// A read-only call the same as one over a window already past is answered from it; one over a
// window open to the present is carried out again.
func TestSameCallOverAPastWindowIsReused(t *testing.T) {
	e := newEngine(t)
	ctx := context.Background()
	var c counter
	past := `{"query":"up","start":"2026-11-13T08:00:00+08:00","end":"2026-11-13T09:00:00+08:00"}`
	model := script(
		use("", call("query_promql", past)),
		use("", call("query_promql", past)),
		use("", call("query_promql", past)),
		use("", call("query_promql", `{"query":"up"}`)),
		use("", call("query_promql", `{"query":"up"}`)),
		say("好。"),
	)
	q := tool("query_promql", "viewer", &c, "up 1")
	q.ReadOnly = true
	res := mustRun(t, e, ctx, Request{Model: model, Tools: []Tool{q}})
	if c.n() != 3 {
		t.Fatalf("the tool ran %d times", c.n())
	}
	replies := toolMessages(model.request(t, 2))
	if last := replies[len(replies)-1].Text; !strings.Contains(last, "[E1]") || !strings.Contains(last, "没有重新执行") {
		t.Fatalf("second call answered %q", last)
	}
	steps, err := e.Steps(ctx, res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	var origins []string
	for _, s := range steps {
		if s.Kind == StepTool && s.Name == q.Name {
			origins = append(origins, s.Origin)
		}
	}
	if want := []string{"", "E1", "E1", "", ""}; !slices.Equal(origins, want) {
		t.Errorf("step origins = %q, want %q", origins, want)
	}
}

// Near the budget the coordinator is told to conclude and its other calls are not carried out; the
// final tool still is.
func TestClosingTurnNearTheBudget(t *testing.T) {
	e := NewMemory(nil)
	var c counter
	var checked [][]Step
	big := func(r turn) turn {
		return func(req llm.Request) (llm.Response, error) {
			resp, err := r(req)
			resp.Usage.InputTokens = 900
			return resp, err
		}
	}
	model := script(
		big(use("", call("query_promql", `{}`))),
		func(req llm.Request) (llm.Response, error) {
			if last := req.Messages[len(req.Messages)-1]; !last.MidTurn || !strings.Contains(last.Text, "结案轮") {
				t.Errorf("no closing turn: %+v", last)
			}
			return use("", call("query_promql", `{"n":2}`))(req)
		},
		use("", call("submit_report", `{"root_cause":"磁盘满","evidence":["E1"]}`)),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Limits: Limits{MaxInputTokens: 1000},
		Tools: []Tool{tool("query_promql", "viewer", &c, "disk 100%")}, Final: reportTool(&checked)})
	if res.Status != StatusCompleted || res.Final == nil || c.n() != 1 {
		t.Fatalf("result %+v, the tool ran %d times", res, c.n())
	}
}

func TestTokenAndTurnClosingPromptsAreEachSentOnce(t *testing.T) {
	var reads counter
	var checked [][]Step
	query := use("", call("query_promql", `{}`))
	model := script(
		func(req llm.Request) (llm.Response, error) {
			resp, err := query(req)
			resp.Usage.InputTokens = 850
			return resp, err
		},
		query,
		query,
		use("", call("submit_report", `{"root_cause":"磁盘满","evidence":["E1"]}`)),
	)
	res := mustRun(t, NewMemory(nil), t.Context(), Request{
		Kind: KindInvestigation, Model: model, Limits: Limits{MaxTurns: 4, MaxInputTokens: 1000},
		Tools: []Tool{tool("query_promql", "viewer", &reads, "disk 100%")}, Final: reportTool(&checked),
	})
	if res.Final == nil || model.calls() != 4 || reads.n() != 1 {
		t.Fatalf("result %+v, model turns %d, reads %d", res, model.calls(), reads.n())
	}
	for i, want := range [][2]int{{0, 0}, {1, 0}, {1, 0}, {1, 1}} {
		var got [2]int
		for _, msg := range model.request(t, i).Messages {
			if msg.Role != llm.RoleUser || !msg.MidTurn {
				continue
			}
			got[0] += strings.Count(msg.Text, fmt.Sprintf(msgClosing, "submit_report"))
			got[1] += strings.Count(msg.Text, fmt.Sprintf(msgClosingTurns, "submit_report"))
		}
		if got != want {
			t.Errorf("turn %d: token and turn closing prompt counts %v, want %v", i+1, got, want)
		}
	}
}

// A draft sent back when the budget is spent gets one more turn to be corrected: the conclusion is
// not lost over a fixable field.
func TestRejectedDraftGetsOneTurnPastTheBudget(t *testing.T) {
	var checked [][]Step
	spend := func(n int, r turn) turn {
		return func(req llm.Request) (llm.Response, error) {
			resp, err := r(req)
			resp.Usage.InputTokens = n
			return resp, err
		}
	}
	model := script(
		spend(500, use("", call("query_promql", `{}`))),
		spend(600, use("", call("submit_report", `{"root_cause":"磁盘满","evidence":["E9"]}`))),
		spend(700, use("", call("submit_report", `{"evidence":["E1"]}`))),
	)
	res := mustRun(t, NewMemory(nil), t.Context(), Request{Model: model, Limits: Limits{MaxInputTokens: 1000},
		Tools: []Tool{tool("query_promql", "viewer", nil, "disk 100%")}, Final: reportTool(&checked)})
	if res.Status != StatusCompleted || !strings.Contains(string(res.Final), `"root_cause":"磁盘满"`) || model.calls() != 3 {
		t.Fatalf("result %+v after %d turns", res, model.calls())
	}
}

// After a report is sent back, the model resends only what it corrects; the rest stays.
func TestCorrectionIsLaidOverTheDraft(t *testing.T) {
	e := newEngine(t)
	var checked [][]Step
	model := script(
		use("", call("query_promql", `{}`)),
		use("", call("submit_report", `{"root_cause":"磁盘满","evidence":["E9"]}`)),
		use("", call("submit_report", `{"evidence":["E1"]}`)),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model,
		Tools: []Tool{tool("query_promql", "viewer", nil, "disk 100%")}, Final: reportTool(&checked)})
	if res.Status != StatusCompleted || !strings.Contains(string(res.Final), `"root_cause":"磁盘满"`) {
		t.Fatalf("result %+v final %s", res, res.Final)
	}
}
