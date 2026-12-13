package investeval

import (
	"picus/internal/agent"
	"picus/internal/investigate"
	"testing"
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
