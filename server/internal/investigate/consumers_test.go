package investigate

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
)

// The consumer check asks the run's query_promql for the backlog of groups that lost every member
// over the fault window, and says so in one line when there is none.
func TestConsumerCheck(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	began := time.Date(2026, 12, 7, 15, 30, 0, 0, loc)
	var asked map[string]any
	answer := agent.ToolResult{}
	promql := agent.Tool{Name: "query_promql", MinRole: "viewer", Run: func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		asked = nil
		_ = json.Unmarshal(raw, &asked)
		return answer, nil
	}}
	inc := incidents.Incident{Service: "clickhouse", StartedAt: began}
	req := NewRequest(Setup{Incident: inc, Tools: []agent.Tool{promql}, Started: began.Add(3 * time.Minute), Location: loc, ConsumerCheck: true})
	i := slices.IndexFunc(req.Prefetch, func(p agent.Prefetch) bool { return p.Name == ConsumerCheckName })
	if i < 0 || req.Prefetch[i].Tool == nil {
		t.Fatalf("prefetch %+v", req.Prefetch)
	}
	check := req.Prefetch[i]

	answer = agent.ToolResult{Content: `{"series":[]}`, Conclusion: "query_promql 没有返回任何序列"}
	out, err := check.Tool.Run(context.Background(), auth.User{Role: "viewer"}, check.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	if asked["query"] != consumerLagQuery || asked["start"] != "2026-12-07T15:25:00+08:00" || asked["end"] != "2026-12-07T15:33:00+08:00" {
		t.Fatalf("asked %v", asked)
	}
	if !strings.HasPrefix(out.Conclusion, "消费组检查：") || !strings.Contains(out.Conclusion, "未见下游消费中断") || out.Content != `{"series":[]}` {
		t.Fatalf("nothing found: %+v", out)
	}

	answer = agent.ToolResult{Content: `{"series":[{"labels":{"consumergroup":"clickhouse","topic":"lab-orders"}}]}`}
	if out, _ = check.Tool.Run(context.Background(), auth.User{Role: "viewer"}, check.Arguments); out.Conclusion != "" ||
		!strings.Contains(out.Content, "下游受影响的范围") || !strings.HasSuffix(out.Content, answer.Content) {
		t.Fatalf("found: %+v", out)
	}

	// A replay leaves it out: it answers only the calls it recorded.
	req = NewRequest(Setup{Incident: inc, Tools: []agent.Tool{promql}, Started: began.Add(3 * time.Minute), Location: loc})
	if slices.ContainsFunc(req.Prefetch, func(p agent.Prefetch) bool { return p.Name == ConsumerCheckName }) {
		t.Fatalf("replay prefetch %+v", req.Prefetch)
	}
}
