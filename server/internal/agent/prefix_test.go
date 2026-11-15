package agent

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Prefix gives what the run then sends on its first turn, even when the clock moved in between, and
// leaves out the tools the role of the user does not allow.
func TestPrefixIsWhatTheRunSends(t *testing.T) {
	e := newEngine(t)
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))
	e.now = func() time.Time {
		at = at.Add(time.Minute)
		return at
	}
	model := script(say("好的"))
	req := Request{Kind: KindChat, User: viewer, Model: model, ModelName: "fake", History: history("看看 checkout"),
		Instructions: "附加说明",
		Tools:        []Tool{tool("query_promql", "viewer", nil, "{}"), tool("restart", "operator", nil, "{}")}}
	system, specs := e.Prefix(&req)
	if req.PromptTime.IsZero() || !strings.Contains(system, "附加说明") {
		t.Fatalf("prefix: time %v, system %q", req.PromptTime, system)
	}
	if _, err := e.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	sent := model.request(t, 0)
	if sent.System != system || !reflect.DeepEqual(sent.Tools, specs) {
		t.Fatalf("run sent another prefix:\n%q\n%q", sent.System, system)
	}
	for _, spec := range specs {
		if spec.Name == "restart" {
			t.Fatal("prefix offers a tool the role does not allow")
		}
	}
	if EstimateTokens(system, specs, sent.Messages) != measure(system, specs, sent.Messages).total()/BytesPerToken {
		t.Fatal("estimate differs from the run's own")
	}
}
