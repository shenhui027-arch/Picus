package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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

func readOnlyDelegations() (turn, []Tool) {
	tools := fourTools(map[string]*counter{})
	for i := range tools {
		tools[i].ReadOnly = true
	}
	sre := call(delegateToolName, `{"specialist":"sre","task":"核对服务错误率"}`)
	network := call(delegateToolName, `{"specialist":"network","task":"检查交换机"}`)
	sre.ID, network.ID = "sre", "network"
	return use("", sre, network), tools
}

func TestDelegateTurnBudget(t *testing.T) {
	for _, slots := range []int{1, 4} {
		for _, limit := range []int{3, 4, 5, 6} {
			t.Run(fmt.Sprintf("slots=%d/limit=%d", slots, limit), func(t *testing.T) {
				e := NewMemory(nil)
				e.SetToolConcurrency(slots)
				delegate, tools := readOnlyDelegations()
				started := map[string]chan struct{}{"sre": make(chan struct{}), "network": make(chan struct{})}
				model := &routedModel{handle: func(role string, n int, req llm.Request) (llm.Response, error) {
					if role == "coord" {
						if n == 1 {
							return delegate(req)
						}
						return say("已汇总服务和网络的排查结果。")(req)
					}
					if n > 1 {
						return say(role + " 已完成")(req)
					}
					if slots > 1 && limit >= 4 {
						// Neither first request may return until both are in flight.
						close(started[role])
						for _, ch := range started {
							select {
							case <-ch:
							case <-time.After(2 * time.Second):
								return llm.Response{}, fmt.Errorf("delegations did not overlap")
							}
						}
					}
					if role == "sre" {
						return use("", call("query_promql", "{}"), call("query_logql", "{}"))(req)
					}
					return use("", call("query_devices", "{}"))(req)
				}}
				res := mustRun(t, e, t.Context(), Request{Model: model, Tools: tools, Limits: Limits{MaxTurns: limit}})
				wantSRE := min(2, limit-2)
				if slots > 1 && limit == 4 {
					wantSRE = 1 // one evidence turn each, both return partial findings
				}
				if res.Status != StatusCompleted || res.Text != "已汇总服务和网络的排查结果。" ||
					res.Steps != limit || len(model.requests) != limit || model.coord != 2 ||
					model.sre != wantSRE || model.network != limit-2-wantSRE {
					t.Fatalf("result %+v, coordinator=%d sre=%d network=%d", res, model.coord, model.sre, model.network)
				}
				last := model.requests[limit-1]
				back := toolMessages(last)
				if len(back) != 2 || back[0].ToolCallID != "sre" || back[1].ToolCallID != "network" ||
					!last.Messages[len(last.Messages)-1].MidTurn {
					t.Fatalf("closing request: %+v", last.Messages)
				}
				if model.sre == 1 && (!strings.Contains(back[0].Text, "query_promql data") || !strings.Contains(back[0].Text, "query_logql data")) ||
					model.network == 1 && !strings.Contains(back[1].Text, "query_devices data") {
					t.Fatalf("partial evidence lost: %+v", back)
				}
			})
		}
	}
}

func TestDelegateInputBudgetSharedBeforeJoin(t *testing.T) {
	e := NewMemory(nil)
	e.SetToolConcurrency(2)
	delegate, tools := readOnlyDelegations()
	// Both model requests are already in flight. Neither specialist can ask
	// for another turn until both responses have been charged.
	arrived := map[string]chan struct{}{"query_promql": make(chan struct{}), "query_devices": make(chan struct{})}
	for i := range tools {
		name := tools[i].Name
		if arrived[name] == nil {
			continue
		}
		tools[i].Run = func(ctx context.Context, _ auth.User, _ json.RawMessage) (ToolResult, error) {
			close(arrived[name])
			for _, ch := range arrived {
				select {
				case <-ch:
				case <-ctx.Done():
					return ToolResult{}, ctx.Err()
				}
			}
			return ToolResult{Content: name + " data"}, nil
		}
	}
	model := &routedModel{handle: func(role string, n int, req llm.Request) (llm.Response, error) {
		if role == "coord" && n == 1 {
			return delegate(req)
		}
		if n > 1 {
			return say("已汇总")(req)
		}
		name := map[string]string{"sre": "query_promql", "network": "query_devices"}[role]
		resp, err := use("", call(name, "{}"))(req)
		resp.Usage.InputTokens = 410
		return resp, err
	}}
	res := mustRun(t, e, t.Context(), Request{Model: model, Tools: tools, Limits: Limits{MaxInputTokens: 1000, ToolTimeout: 3 * time.Second}})
	if res.Status != StatusCompleted || model.sre != 1 || model.network != 1 || model.coord != 2 || res.Usage.InputTokens != 840 {
		t.Fatalf("result %+v, coordinator=%d sre=%d network=%d", res, model.coord, model.sre, model.network)
	}
	last := model.requests[len(model.requests)-1]
	back := toolMessages(last)
	if !last.Messages[len(last.Messages)-1].MidTurn || len(back) != 2 || !strings.Contains(back[0].Text, "query_promql data") || !strings.Contains(back[1].Text, "query_devices data") {
		t.Fatalf("closing turn lost evidence: %+v", last.Messages)
	}
}

func TestDelegateTurnBudgetCountsRetries(t *testing.T) {
	e := NewMemory(nil)
	waits := noWait(e)
	delegate, tools := readOnlyDelegations()
	model := &routedModel{handle: func(role string, n int, req llm.Request) (llm.Response, error) {
		switch {
		case role == "network":
			return llm.Response{}, nil // empty, but its only turn has been spent
		case n == 1:
			return llm.Response{}, &llm.Error{Status: 503}
		case role == "coord" && n == 2:
			return delegate(req)
		case role == "sre":
			return say("已确认服务正常。")(req)
		default:
			return say("服务正常，网络状态待确认。")(req)
		}
	}}
	res := mustRun(t, e, t.Context(), Request{Model: model, Tools: tools, Limits: Limits{MaxTurns: 6}})
	if res.Status != StatusCompleted || res.Text != "服务正常，网络状态待确认。" || res.Steps != 6 ||
		len(model.requests) != 6 || model.coord != 3 || model.sre != 2 || model.network != 1 || len(*waits) != 2 {
		t.Fatalf("result %+v, coordinator=%d sre=%d network=%d waits=%v", res, model.coord, model.sre, model.network, *waits)
	}
}

func TestDelegateTurnBudgetReturnsUnusedTurns(t *testing.T) {
	delegate, tools := readOnlyDelegations()
	var reads counter
	query := tool("check", "viewer", &reads, "ok")
	model := &routedModel{handle: func(role string, n int, req llm.Request) (llm.Response, error) {
		if role != "coord" {
			return say("无需继续查询。")(req)
		}
		switch n {
		case 1:
			return delegate(req)
		case 2:
			return use("", call("check", "{}"))(req)
		default:
			return say("已完成核对。")(req)
		}
	}}
	res := mustRun(t, NewMemory(nil), t.Context(), Request{Model: model, Tools: append(tools, query), Limits: Limits{MaxTurns: 5}})
	if res.Status != StatusCompleted || res.Steps != 5 || model.coord != 3 || reads.n() != 1 {
		t.Fatalf("result %+v, coordinator=%d checks=%d", res, model.coord, reads.n())
	}
}

func TestDelegateTurnBudgetInterrupted(t *testing.T) {
	for _, stop := range []string{StopMaxDuration, StopUserCancelled} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := NewMemory(nil)
				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				if stop == StopUserCancelled {
					time.AfterFunc(time.Second, func() { cancel(ErrUserCancelled) })
				}
				e.wait = func(ctx context.Context, _ time.Duration) bool {
					<-ctx.Done()
					return false
				}
				delegate, tools := readOnlyDelegations()
				model := &routedModel{handle: func(role string, n int, req llm.Request) (llm.Response, error) {
					if role == "coord" && n == 1 {
						return delegate(req)
					}
					return llm.Response{}, &llm.Error{Status: 503}
				}}
				res := mustRun(t, e, ctx, Request{Model: model, Tools: tools, Limits: Limits{MaxTurns: 6, MaxDuration: 2 * time.Second}})
				if res.StopReason != stop || res.Steps != 3 || model.coord != 1 || model.sre != 1 || model.network != 1 {
					t.Fatalf("result %+v, coordinator=%d sre=%d network=%d", res, model.coord, model.sre, model.network)
				}
				for _, s := range steps(t, e, res.RunID) {
					if s.Status == StepRunning || s.Retries != 0 {
						t.Fatalf("unfinished step or retry after stop: %+v", s)
					}
				}
			})
		})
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
