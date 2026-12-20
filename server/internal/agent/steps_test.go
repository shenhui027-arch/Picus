package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// A long run is read a page at a time, newest first: a page holds steps not taken under a delegate
// step, each with the steps taken under it, and says whether older ones remain; the steps evidence
// points at, and the newest calls of one tool, can be read on their own.
func TestFindStepsPagesARun(t *testing.T) {
	e := newEngine(t)
	model := script(
		use("", call(delegateToolName, `{"specialist":"network","task":"查交换机 sw-1 的状态"}`)),
		use("先查设备。", call("query_devices", `{"name":"sw-1"}`), call("query_devices", `{"name":"sw-2"}`)),
		say("sw-1 离线 [E1]。"),
		say("网络专家确认 sw-1 离线 [E1]。"),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: fourTools(map[string]*counter{})})
	if res.Status != StatusCompleted {
		t.Fatalf("result %+v", res)
	}
	all := steps(t, e, res.RunID)
	ctx := context.Background()
	find := func(q StepQuery) StepPage {
		t.Helper()
		page, err := e.FindSteps(ctx, res.RunID, q)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != len(all) {
			t.Fatalf("total %d, the run has %d steps", page.Total, len(all))
		}
		return page
	}
	shape := func(items []Step) string {
		var out []string
		for _, s := range items {
			out = append(out, fmt.Sprintf("%s:%s", s.Kind, s.Name))
		}
		return strings.Join(out, ",")
	}

	// The coordinator took three steps: a model turn, the delegation (with the specialist's five), its answer.
	newest := find(StepQuery{Limit: 1})
	if shape(newest.Items) != "model:协调者" || !newest.HasMore {
		t.Fatalf("newest page %s, more %v", shape(newest.Items), newest.HasMore)
	}
	middle := find(StepQuery{Before: newest.Items[0].Seq, Limit: 1})
	if shape(middle.Items) != "delegate:网络专家,model:网络专家,tool:query_devices,tool:query_devices,model:网络专家" || !middle.HasMore {
		t.Fatalf("middle page %s, more %v", shape(middle.Items), middle.HasMore)
	}
	oldest := find(StepQuery{Before: middle.Items[0].Seq, Limit: 5})
	if shape(oldest.Items) != "model:协调者" || oldest.HasMore {
		t.Fatalf("oldest page %s, more %v", shape(oldest.Items), oldest.HasMore)
	}
	if whole := find(StepQuery{Limit: 200}); shape(whole.Items) != shape(all) || whole.HasMore {
		t.Fatalf("one page for a short run: %s, more %v", shape(whole.Items), whole.HasMore)
	}

	// By ID, with their results: those evidence points at, even under a delegate step.
	calls := find(StepQuery{IDs: []int64{all[4].ID, all[3].ID}})
	if len(calls.Items) != 2 || calls.Items[0].ID != all[3].ID || calls.Items[1].Ref != all[4].Ref || calls.Items[0].Result == "" {
		t.Fatalf("by id: %+v", calls.Items)
	}
	if none := find(StepQuery{IDs: []int64{}}); len(none.Items) != 0 {
		t.Fatalf("no ids: %+v", none.Items)
	}
	// The newest successful call of one tool.
	last := find(StepQuery{Tool: "query_devices", Limit: 1})
	if len(last.Items) != 1 || last.Items[0].ID != all[4].ID || !last.HasMore {
		t.Fatalf("by tool: %+v, more %v", last.Items, last.HasMore)
	}
	// Steps of another run are not this run's.
	other := mustRun(t, e, ctx, Request{Model: script(say("好。"))})
	if page, err := e.FindSteps(ctx, other.RunID, StepQuery{IDs: []int64{all[3].ID}}); err != nil || len(page.Items) != 0 {
		t.Fatalf("another run's step: %+v %v", page.Items, err)
	}
}

// Pruning a run keeps the steps asked for and the steps they were taken under, and nothing else.
func TestPruneStepsKeepsWhatIsPointedAt(t *testing.T) {
	e := newEngine(t)
	model := script(
		use("", call(delegateToolName, `{"specialist":"network","task":"查交换机 sw-1 的状态"}`)),
		use("先查设备。", call("query_devices", `{"name":"sw-1"}`), call("query_devices", `{"name":"sw-2"}`)),
		say("sw-1 离线 [E1]。"),
		say("网络专家确认 sw-1 离线 [E1]。"),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: fourTools(map[string]*counter{})})
	all := steps(t, e, res.RunID)
	if len(all) != 7 || all[1].Kind != StepDelegate || all[4].ParentStepID == nil || *all[4].ParentStepID != all[1].ID {
		t.Fatalf("steps %+v", all)
	}
	deleted, err := e.PruneSteps(context.Background(), res.RunID, []int64{all[4].ID})
	if err != nil {
		t.Fatal(err)
	}
	left := steps(t, e, res.RunID)
	if deleted != 5 || len(left) != 2 || left[0].ID != all[1].ID || left[1].ID != all[4].ID || left[1].Result == "" {
		t.Fatalf("deleted %d, left %+v", deleted, left)
	}
}

// A closed, never-connected pool exercises the write failure without a DB.
func TestDisplayStepRequiresStoredEnd(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://127.0.0.1:1/test?pool_min_conns=0")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	for _, name := range []string{DisplayToolName, "query_devices"} {
		var events []Event
		r := run{e: New(pool, nil), callerCtx: t.Context(), req: Request{OnEvent: func(ev Event) { events = append(events, ev) }},
			steps: []Step{{ID: 42, Kind: StepTool, Name: name, Status: StepOK, Arguments: []byte("{}"), Presentation: []byte("{}"), Result: "result", Summary: "summary"}}}
		if err := r.end(0, true); err == nil || len(events) != 1 || events[0].Type != EventStepEnd || events[0].Step == nil {
			t.Fatalf("missing end event: %v %v", events, err)
		}
		got := events[0].Step
		if name == DisplayToolName {
			if got.ID != 42 || got.Status != StepError || got.ErrorCode != "store_failed" || got.Error == "" || len(got.Presentation) != 0 || len(got.Arguments) != 0 || got.Result != "" || got.Summary != "" || r.steps[0].Status != StepError {
				t.Fatalf("published unrecorded display: %+v", got)
			}
		} else if got.Status != StepOK || got.Result != "result" {
			t.Fatal("changed outcome of unrelated tool")
		}
	}
}
