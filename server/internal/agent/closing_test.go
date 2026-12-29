package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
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

func TestStreamUsageControlsNextClosingTurn(t *testing.T) {
	// The first request alone is larger than the limit by byte estimate. A
	// reported 400 must win over that estimate and leave one more evidence turn.
	first := llm.Usage{InputTokens: 400, OutputTokens: 7}
	last := llm.Usage{InputTokens: 20, OutputTokens: 3}
	for _, tc := range []struct {
		name    string
		reports []llm.Usage
	}{
		{"complete", []llm.Usage{first, {InputTokens: 410, OutputTokens: 8}, last}},
		{"intermittent", []llm.Usage{first, {}, last}},
		{"absent", []llm.Usage{{}, {}}},
		{"output only", []llm.Usage{{OutputTokens: 12}, last}},
		{"input only", []llm.Usage{first, {InputTokens: 410, OutputMissing: true}, last}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewMemory(nil)
			var reads counter
			var stream []llmtest.Step
			for i, report := range tc.reports {
				answer := llmtest.Text("已", "汇总")
				if i < len(tc.reports)-1 {
					answer = llmtest.Tools(llmtest.Call("", "probe", map[string]int{"n": i}))
					answer.Chunks = []string{"查看", "状态"}
				}
				answer.Response.Usage = report
				stream = append(stream, answer)
			}
			model := llmtest.NewScripted(stream...)
			res := mustRun(t, e, t.Context(), Request{Model: model, History: history(strings.Repeat("查", 1200)),
				Limits: Limits{MaxInputTokens: 1000}, Tools: []Tool{tool("probe", "viewer", &reads, "ok")}})
			if res.Status != StatusCompleted || res.Text != "已汇总" || model.Calls() != len(tc.reports) || reads.n() != len(tc.reports)-1 {
				t.Fatalf("result %+v, calls=%d reads=%d", res, model.Calls(), reads.n())
			}
			var want llm.UsageCounts
			var in, out int
			recorded := steps(t, e, res.RunID)
			for i, req := range model.Requests() {
				if got := req.Messages[len(req.Messages)-1].MidTurn; got != (i == len(tc.reports)-1) {
					t.Fatalf("turn %d closing=%t", i+1, got)
				}
				report := tc.reports[i]
				in, out = in+report.InputTokens, out+report.OutputTokens
				if report.InputTokens == 0 {
					want.EstimatedInputTokens += int64(req.InputTokens)
				}
				if report.InputTokens == 0 || report.OutputMissing {
					want.MissingCalls++
				} else {
					want.ReportedCalls++
				}
				u := recorded[2*i].Usage
				if u == nil || (u.InputTokens == nil) != (report.InputTokens == 0) ||
					(u.OutputTokens == nil) != (report.OutputMissing || report == (llm.Usage{})) {
					t.Fatalf("turn %d: reported %+v, recorded %+v", i+1, report, u)
				}
			}
			if res.Usage.InputTokens != in || res.Usage.OutputTokens != out || res.UsageCoverage != want {
				t.Fatalf("usage %+v coverage %+v, want %d/%d %+v", res.Usage, res.UsageCoverage, in, out, want)
			}
		})
	}
	t.Run("retry inside a step", func(t *testing.T) {
		e := NewMemory(nil)
		noWait(e)
		model := script(func(llm.Request) (llm.Response, error) { return llm.Response{}, nil }, say("已汇总"))
		res := mustRun(t, e, t.Context(), Request{Model: model, History: history(strings.Repeat("查", 1200)),
			Limits: Limits{MaxInputTokens: 1000}})
		retry := model.request(t, 1)
		want := llm.UsageCounts{ReportedCalls: 1, MissingCalls: 1, EstimatedInputTokens: int64(model.request(t, 0).InputTokens)}
		u := steps(t, e, res.RunID)[0].Usage
		if !retry.Messages[len(retry.Messages)-1].MidTurn || res.Usage.InputTokens != 10 || res.UsageCoverage != want ||
			u == nil || u.UsageCoverage == nil || *u.UsageCoverage != want || u.InputTokens == nil || *u.InputTokens != 10 {
			t.Fatalf("result %+v, step %+v", res, u)
		}
	})
	t.Run("failed stream with reported usage", func(t *testing.T) {
		e := NewMemory(nil)
		noWait(e)
		model := script(func(llm.Request) (llm.Response, error) {
			return llm.Response{Usage: first}, &llm.Error{Status: 503}
		}, say("已汇总"))
		res := mustRun(t, e, t.Context(), Request{Model: model, History: history(strings.Repeat("查", 1200)),
			Limits: Limits{MaxInputTokens: 1000}})
		retry := model.request(t, 1)
		if retry.Messages[len(retry.Messages)-1].MidTurn || res.Usage.InputTokens != 410 || res.Usage.OutputTokens != 12 ||
			res.UsageCoverage != (llm.UsageCounts{ReportedCalls: 2}) {
			t.Fatalf("result after interrupted stream %+v", res)
		}
	})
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

func TestEvidenceHintAfterDelegationOnlyReachesCoordinatorOnce(t *testing.T) {
	const hint = "核对同一时段的链路"
	model := script(
		use("", call(delegateToolName, `{"specialist":"network","task":"检查链路"}`)),
		use("", call("query_devices", `{}`)),
		say("链路在线。"),
		use("", call("query_promql", `{}`)),
		use("", call("submit_report", `{"evidence":["E1","E2"]}`)),
	)
	var checked [][]Step
	hints := 0
	res := mustRun(t, NewMemory(nil), t.Context(), Request{
		Kind: KindInvestigation, Model: model, Tools: fourTools(map[string]*counter{}), Final: reportTool(&checked),
		EvidenceHint: func(steps []Step, submission json.RawMessage) string {
			hints++
			if submission != nil || !slices.ContainsFunc(steps, func(s Step) bool {
				return s.Kind == StepDelegate && s.Status == StepOK
			}) {
				t.Errorf("hint before the specialist returned: %+v", steps)
			}
			return hint
		},
	})
	if res.Status != StatusCompleted || hints != 1 || model.calls() != 5 {
		t.Fatalf("result %+v, hint checks %d, turns %d", res, hints, model.calls())
	}
	for i, want := range []int{0, 0, 0, 1, 1} {
		got := 0
		for _, msg := range model.request(t, i).Messages {
			if strings.Contains(msg.Text, hint) {
				if !msg.MidTurn || msg.Role != llm.RoleUser {
					t.Errorf("hint became evidence: %+v", msg)
				}
				got++
			}
		}
		if got != want {
			t.Errorf("turn %d has %d hints, want %d", i+1, got, want)
		}
	}
}

func TestEvidenceHintDefersAllSubmissionsWithoutRejectingDraft(t *testing.T) {
	const hint = "再核实一次目标连接"
	report := call("submit_report", `{"evidence":["E1"]}`)
	model := script(
		use("", call("query_promql", `{}`)),
		use("", report, report),
		use("", call("query_promql", `{"n":2}`)),
		use("", report),
	)
	var submitting []bool
	var checked [][]Step
	res := mustRun(t, NewMemory(nil), t.Context(), Request{
		Kind: KindInvestigation, Model: model, Tools: []Tool{tool("query_promql", "viewer", nil, "up 1")},
		Final: reportTool(&checked), Limits: Limits{MaxFinalRejections: 1},
		EvidenceHint: func(steps []Step, submission json.RawMessage) string {
			submitting = append(submitting, submission != nil)
			if submission == nil {
				return " "
			}
			if len(checked) != 1 || string(submission) != string(report.Arguments) {
				t.Errorf("submission %s after %d checks", submission, len(checked))
			}
			return hint
		},
	})
	if res.Status != StatusCompleted || res.ToolCalls != 2 || len(checked) != 2 ||
		!slices.Equal(submitting, []bool{false, true}) || slices.ContainsFunc(checked[1], func(s Step) bool { return s.Name == report.Name }) {
		t.Fatalf("result %+v, checks %d, hint calls %v", res, len(checked), submitting)
	}
	replies := toolMessages(model.request(t, 2))
	if len(replies) != 3 || !replies[1].IsError || !replies[2].IsError ||
		!strings.Contains(replies[1].Text, hint) || strings.Contains(replies[2].Text, hint) {
		t.Fatalf("submission replies %+v", replies)
	}
}

func TestMixedInvestigationTurnReturnsEvidenceBeforeAcceptingReport(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprintf("submit_first=%t", first), func(t *testing.T) {
			var reads, writes, forbidden counter
			query := tool("query_promql", "viewer", &reads, "up 1")
			query.ReadOnly = true
			approval := tool("propose_action", "viewer", &writes, "filed")
			approval.FilesApproval = true
			calls := []llm.ToolCall{call("submit_report", `{}`), call(query.Name, `{}`)}
			if !first {
				slices.Reverse(calls)
			}
			calls = append(calls, call(approval.Name, `{}`), call("private", `{}`))
			model := script(use("", calls...), use("", call("submit_report", `{"evidence":["E1"]}`)))
			var checked [][]Step
			res := mustRun(t, NewMemory(nil), t.Context(), Request{
				Kind: KindInvestigation, Model: model, Final: reportTool(&checked),
				Tools:  []Tool{query, approval, tool("private", "admin", &forbidden, "private")},
				Limits: Limits{MaxTurns: 2, MaxFinalRejections: 1},
			})
			if res.Status != StatusCompleted || !strings.Contains(string(res.Final), "E1") || len(checked) != 1 ||
				reads.n() != 1 || writes.n() != 0 || forbidden.n() != 0 || model.calls() != 2 {
				t.Fatalf("result %+v, reads %d, approvals %d, forbidden %d, checks %d", res, reads.n(), writes.n(), forbidden.n(), len(checked))
			}
			replies := toolMessages(model.request(t, 1))
			if len(replies) != len(calls) {
				t.Fatalf("missing replies: %+v", replies)
			}
			for i, c := range calls {
				if replies[i].ToolCallID != c.ID || replies[i].IsError != (c.Name != query.Name) ||
					(c.Name == query.Name && !strings.Contains(replies[i].Text, "[E1]")) {
					t.Fatalf("call %+v got %+v", c, replies[i])
				}
			}
		})
	}
}

func TestEvidenceHintDoesNotInterruptClosingOrOtherRunKinds(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		limits     Limits
		mixed      bool
	}{
		{"last turn", KindInvestigation, Limits{MaxTurns: 1}, true},
		{"only closing remains", KindInvestigation, Limits{MaxTurns: 2}, false},
		{"token threshold crossed on submission", KindInvestigation, Limits{MaxInputTokens: 12}, false},
		{"chat", KindChat, Limits{}, true},
		{"workflow", KindWorkflow, Limits{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads counter
			query := tool("query_promql", "viewer", &reads, "up 1")
			query.ReadOnly = true
			calls := []llm.ToolCall{call("submit_report", `{}`)}
			if tc.mixed {
				calls = append(calls, call(query.Name, `{}`))
			}
			var checked [][]Step
			res := mustRun(t, NewMemory(nil), t.Context(), Request{
				Kind: tc.kind, Model: script(use("", calls...)), Tools: []Tool{query}, Final: reportTool(&checked), Limits: tc.limits,
				EvidenceHint: func([]Step, json.RawMessage) string {
					t.Error("unexpected evidence check")
					return "more evidence"
				},
			})
			if res.Status != StatusCompleted || res.Steps != 1 || reads.n() != 0 || len(checked) != 1 {
				t.Fatalf("result %+v, reads %d, checks %d", res, reads.n(), len(checked))
			}
		})
	}
}
