package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/llm"
)

// routedModel answers concurrent coordinator and specialist turns safely by inspecting the system prompt.
type routedModel struct {
	mu       sync.Mutex
	coord    int
	sre      int
	network  int
	requests []llm.Request
	handle   func(role string, turn int, req llm.Request) (llm.Response, error)
}

func (m *routedModel) Chat(ctx context.Context, req llm.Request, _ func(string)) (llm.Response, error) {
	role := "coord"
	switch {
	case strings.Contains(req.System, "你的角色：SRE 专家"):
		role = "sre"
	case strings.Contains(req.System, "你的角色：网络专家"):
		role = "network"
	}
	m.mu.Lock()
	m.requests = append(m.requests, req)
	var turn int
	switch role {
	case "sre":
		m.sre++
		turn = m.sre
	case "network":
		m.network++
		turn = m.network
	default:
		m.coord++
		turn = m.coord
	}
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	return m.handle(role, turn, req)
}

func TestParallelReadOnlyDelegateTasks(t *testing.T) {
	e := NewMemory(nil)
	e.SetToolConcurrency(4)

	var g gauge
	// SRE tool is slower than network tool so network finishes first; reply order must stay SRE then Network.
	tools := []Tool{
		reader("query_promql", &g, 200*time.Millisecond, `{"error_rate":0.12}`),
		reader("log_overview", &g, 20*time.Millisecond, `{"templates":3}`),
		reader("query_devices", &g, 80*time.Millisecond, `{"switch":"sw-1","status":"up"}`),
		reader("get_topology", &g, 20*time.Millisecond, `{"edges":2}`),
	}

	var coordTurn2 llm.Request
	model := &routedModel{
		handle: func(role string, turn int, req llm.Request) (llm.Response, error) {
			switch role {
			case "coord":
				if turn == 1 {
					return llm.Response{
						ToolCalls: []llm.ToolCall{
							{ID: "del_sre", Name: delegateToolName, Arguments: json.RawMessage(`{"specialist":"sre","task":"检查 checkout 错误率"}`)},
							{ID: "del_net", Name: delegateToolName, Arguments: json.RawMessage(`{"specialist":"network","task":"检查 sw-1 设备状态"}`)},
						},
						StopReason: llm.StopToolUse,
						Usage:      llm.Usage{InputTokens: 100, OutputTokens: 20},
					}, nil
				}
				coordTurn2 = req
				return llm.Response{
					Text:       "汇总完成。",
					StopReason: llm.StopEnd,
					Usage:      llm.Usage{InputTokens: 150, OutputTokens: 30},
				}, nil
			case "sre":
				if turn == 1 {
					return llm.Response{
						ToolCalls:  []llm.ToolCall{{ID: "sre_q", Name: "query_promql", Arguments: json.RawMessage(`{}`)}},
						StopReason: llm.StopToolUse,
						Usage:      llm.Usage{InputTokens: 40, OutputTokens: 10},
					}, nil
				}
				return llm.Response{
					Text:       "SRE 结论：错误率 12%。",
					StopReason: llm.StopEnd,
					Usage:      llm.Usage{InputTokens: 60, OutputTokens: 15},
				}, nil
			case "network":
				if turn == 1 {
					return llm.Response{
						ToolCalls:  []llm.ToolCall{{ID: "net_q", Name: "query_devices", Arguments: json.RawMessage(`{}`)}},
						StopReason: llm.StopToolUse,
						Usage:      llm.Usage{InputTokens: 35, OutputTokens: 8},
					}, nil
				}
				return llm.Response{
					Text:       "网络结论：sw-1 正常。",
					StopReason: llm.StopEnd,
					Usage:      llm.Usage{InputTokens: 55, OutputTokens: 12},
				}, nil
			default:
				return llm.Response{}, fmt.Errorf("unexpected role %s", role)
			}
		},
	}

	var eventCount int
	started := time.Now()
	res, err := e.Run(context.Background(), Request{
		Kind:      KindChat,
		User:      viewer,
		Model:     model,
		ModelName: "test",
		History:   history("并行排查服务和网络"),
		Tools:     tools,
		OnEvent: func(ev Event) {
			eventCount++
		},
	})
	took := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusCompleted {
		t.Fatalf("status = %s, err = %q", res.Status, res.Error)
	}
	if most := g.most.Load(); most < 2 {
		t.Fatalf("max concurrent specialist tools = %d, want >= 2 (delegations ran serially!)", most)
	}
	if took >= 280*time.Millisecond {
		t.Logf("parallel delegate took %s (overlap=%d)", took, g.most.Load())
	}

	// Deterministic reply order matching original tool calls: SRE first, Network second.
	replies := toolMessages(coordTurn2)
	if len(replies) != 2 {
		t.Fatalf("coordinator turn 2 tool replies = %d, want 2", len(replies))
	}
	if replies[0].ToolCallID != "del_sre" || !strings.Contains(replies[0].Text, "SRE 结论") {
		t.Fatalf("reply[0] = %+v, want SRE", replies[0])
	}
	if replies[1].ToolCallID != "del_net" || !strings.Contains(replies[1].Text, "网络结论") {
		t.Fatalf("reply[1] = %+v, want Network", replies[1])
	}

	// Verify unique Seq and unique Ref across coordinator and both specialists.
	recorded, err := e.Steps(context.Background(), res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	seqs := map[int]bool{}
	refs := map[string]bool{}
	for _, s := range recorded {
		if seqs[s.Seq] {
			t.Fatalf("duplicate step seq %d in %+v", s.Seq, recorded)
		}
		seqs[s.Seq] = true
		if s.Ref != "" {
			if refs[s.Ref] {
				t.Fatalf("duplicate ref %s in %+v", s.Ref, recorded)
			}
			refs[s.Ref] = true
		}
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 unique tool refs from the 2 specialists, got %v", refs)
	}

	// Usage and turn accounting must match exact sum of coordinator + both specialists.
	wantIn := 100 + 150 + 40 + 60 + 35 + 55
	wantOut := 20 + 30 + 10 + 15 + 8 + 12
	if res.Usage.InputTokens != wantIn || res.Usage.OutputTokens != wantOut {
		t.Fatalf("usage = %+v, want in=%d out=%d", res.Usage, wantIn, wantOut)
	}
	if res.Steps != 6 || res.ToolCalls != 4 {
		t.Fatalf("steps=%d toolCalls=%d, want 6 and 4", res.Steps, res.ToolCalls)
	}
	if eventCount == 0 {
		t.Fatal("expected events to be delivered")
	}
}

func TestParallelReadResultWithReadOnlyTool(t *testing.T) {
	e := NewMemory(nil)
	e.SetToolConcurrency(4)
	full := logResult(120)
	var readCalls int
	extra := Tool{
		Name: "query_metrics", Description: "metrics", Schema: json.RawMessage(`{"type":"object"}`),
		MinRole: "viewer", Source: "builtin", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			readCalls++
			return ToolResult{Content: `{"cpu":42}`, Summary: "cpu 42%"}, nil
		},
	}
	model := script(
		use("", call("query_logql", `{}`)),
		use("",
			call("read_result", `{"ref":"E1","offset":100}`),
			call("query_metrics", `{}`),
			call("read_result", `{"ref":"E1","contains":"支付网关"}`),
		),
		say("完成。"),
	)
	res, err := e.Run(context.Background(), Request{
		Kind: KindChat, User: viewer, Model: model, ModelName: "test",
		History: history("看日志和指标"),
		Tools:   []Tool{tool("query_logql", "viewer", nil, full), extra},
		Limits:  Limits{MaxResultBytes: 2000},
	})
	if err != nil || res.Status != StatusCompleted || readCalls != 1 {
		t.Fatalf("res=%+v err=%v readCalls=%d", res, err, readCalls)
	}
	turn2 := toolMessages(model.request(t, 2))
	if len(turn2) < 4 {
		t.Fatalf("expected 4 tool messages, got %d", len(turn2))
	}
	batchReplies := turn2[1:]
	wantMarkers := []string{"连接池已满，第 100 行", `"cpu":42`, "支付网关超时"}
	for i, marker := range wantMarkers {
		if batchReplies[i].IsError || !strings.Contains(batchReplies[i].Text, marker) {
			t.Fatalf("batch reply %d = %+v, want %q", i, batchReplies[i], marker)
		}
	}
	recorded, err := e.Steps(context.Background(), res.RunID)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range recorded {
		if s.Kind == StepTool {
			names = append(names, s.Name+":"+s.Ref)
		}
	}
	if !slices.Equal(names, []string{"query_logql:E1", "read_result:E2", "query_metrics:E3", "read_result:E4"}) {
		t.Fatalf("tool steps = %v", names)
	}
}
