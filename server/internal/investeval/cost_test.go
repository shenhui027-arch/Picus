package investeval

import (
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/investigate"
)

func TestCallMix(t *testing.T) {
	calls := []CallTrace{
		{Tool: "trace", Args: "private", Status: agent.StepError},
		{Tool: "trace", Status: agent.StepOK},
		{Tool: "logs"}, {Tool: "apm"},
		{Tool: "logs", Prefetch: true}, {Tool: investigate.SubmitName}, {},
	}
	if got := callMix(calls); got != "trace × 2、apm × 1、logs × 1" {
		t.Fatalf("unexpected tool mix %q", got)
	}
	if got := callMix(calls[4:]); got != "—" {
		t.Fatalf("expected empty mix, got %q", got)
	}
}

func TestRepeatCounts(t *testing.T) {
	first := CallTrace{Tool: "query", Args: "window=1", Status: agent.StepOK}
	failed := first
	failed.Status = agent.StepError
	submit := CallTrace{Tool: investigate.SubmitName, Args: "draft"}
	a, b := repeatCounts([]CallTrace{
		{Tool: first.Tool, Args: first.Args, Prefetch: true}, first,
		{Tool: "query", Args: "window=2", Status: agent.StepOK},
		{Tool: "trace", Args: first.Args, Status: agent.StepOK},
		failed, first, submit, submit,
	})
	if a != 1 || b != 1 {
		t.Fatalf("repeats after success %d, retries %d", a, b)
	}
}

func TestPromQLTimeChanges(t *testing.T) {
	const (
		lookback  = `{"query":"up","lookback_minutes":10}`
		start     = `{"query":"up","start":"2026-12-14T11:00:00Z"}`
		rangeArgs = `{"query":"up","start":"2026-12-14T11:00:00Z","end":"2026-12-14T12:00:00Z"}`
	)
	query := func(args string) CallTrace {
		return CallTrace{Tool: "query_promql", Args: args, Status: agent.StepOK}
	}
	prefetch, failed := query(lookback), query(start)
	prefetch.Prefetch = true
	failed.Status = agent.StepError
	for _, tc := range []struct {
		name  string
		calls []CallTrace
		want  int
	}{
		{"only time arguments change", []CallTrace{query(lookback), query(start), query(rangeArgs)}, 2},
		{"reordered same parameters", []CallTrace{query(lookback), query(`{ "lookback_minutes": 10, "query": "up" }`)}, 0},
		{"different expression or instant mode", []CallTrace{query(lookback), query(`{"query":"down"}`), query(`{"query":"up","instant":true}`)}, 0},
		{"failure breaks the successful predecessor", []CallTrace{query(lookback), failed, query(rangeArgs)}, 1},
		{"prefetch excluded", []CallTrace{prefetch, query(start)}, 0},
		{"other tool excluded", []CallTrace{{Tool: "query_logql", Args: lookback, Status: agent.StepOK}, query(start)}, 0},
		{"bad JSON ignored", []CallTrace{query(lookback), query(`{"query":"up"} trailing`), query(start)}, 1},
		{"invalid expressions ignored", []CallTrace{query(`{"query":" "}`), query(`{"query":" ","lookback_minutes":10}`), query(`{"query":1}`), query(`{"query":1,"lookback_minutes":5}`)}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := promQLTimeChanges(tc.calls); got != tc.want {
				t.Fatalf("PromQL time changes = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestCallCosts(t *testing.T) {
	var b strings.Builder
	writeCallCosts(&b, []Result{
		{
			Name:    "question",
			Attempt: 1,
			Usage:   Metrics{FailedCalls: 3, RejectedDrafts: 2, Unrecorded: 1},
			Calls: []CallTrace{
				{Tool: "query_promql", Args: `{"query":"private_metric"}`, Status: agent.StepOK},
				{Tool: "query_promql", Args: `{"query":"private_metric","lookback_minutes":5}`, Status: agent.StepOK},
			},
		},
		{
			Name:    "question",
			Attempt: 2,
			Calls:   []CallTrace{{Tool: "query_promql", Args: `{"query":"private_metric","lookback_minutes":10}`, Status: agent.StepOK}},
		},
	})
	got := b.String()
	for _, want := range []string{
		"| 同表达式换时间参数 | 失败调用 | 草稿退回 | 未录制 |",
		"| question | 1 | 0 | 0 | 1 | 3 | 2 | 1 | — | — | query_promql × 2 |",
		"| question | 2 | 0 | 0 | 0 | 0 | 0 | 0 | — | — | query_promql × 1 |",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in cost table:\n%s", want, got)
		}
	}
	if strings.Contains(got, "private_metric") {
		t.Fatal("cost table contains private arguments")
	}
}
