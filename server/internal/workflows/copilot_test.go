package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/notify"
)

type stubLLMClient struct {
	mu        sync.Mutex
	responses []string
	requests  []llm.Request
}

func (s *stubLLMClient) Chat(_ context.Context, req llm.Request, _ func(string)) (llm.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := len(s.requests)
	s.requests = append(s.requests, req)
	if idx >= len(s.responses) {
		return llm.Response{Text: s.responses[len(s.responses)-1], StopReason: llm.StopEnd}, nil
	}
	return llm.Response{Text: s.responses[idx], StopReason: llm.StopEnd}, nil
}

type stubModels struct {
	client llm.Client
	err    error
}

func (s stubModels) Default(context.Context, string) (llm.Client, llm.Model, error) {
	if s.err != nil {
		return nil, llm.Model{}, s.err
	}
	return s.client, llm.Model{Name: "stub-model", ContextWindow: 32000}, nil
}

func copilotTestModule(models Models) *Module {
	return &Module{
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		deps: Deps{
			Tools: []agent.Tool{{
				Name:        "query_devices",
				Description: "List devices",
				MinRole:     "viewer",
				Schema:      json.RawMessage(`{"type":"object"}`),
			}},
			Notifier: &fakeNotifier{},
			Models:   models,
		},
	}
}

func TestCopilotValidDraftAndAutoLayout(t *testing.T) {
	// Model returns a valid workflow with all positions omitted (0,0) -> auto-layout must arrange it cleanly.
	client := &stubLLMClient{
		responses: []string{
			"```json\n" + `{
				"name": "每日设备巡检",
				"description": "每天早上 9 点检查设备状态并发送通知",
				"summary": "定时查询设备列表并发送到 ops 渠道",
				"definition": {
					"trigger": {"type": "schedule", "cron": "0 9 * * *", "timezone": "Asia/Shanghai"},
					"steps": [
						{"id": "q1", "type": "query", "name": "查询设备", "config": {"tool": "query_devices", "args": {}}},
						{"id": "n1", "type": "notify", "name": "发送通知", "config": {"channel_id": 1, "title": "巡检结果", "text": "{{ steps.q1.output.summary }}"}}
					],
					"edges": [
						{"from": "trigger", "to": "q1"},
						{"from": "q1", "to": "n1"}
					]
				}
			}` + "\n```",
		},
	}
	m := copilotTestModule(stubModels{client: client})
	// Note: m.pool is nil -> proves copilot never writes to the database.

	req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/copilot",
		bytes.NewBufferString(`{"prompt":"每天 9 点检查设备并通知运维群","language":"zh-CN"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	m.copilotHTTP(rec, req, operatorUser)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var resp CopilotResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Name != "每日设备巡检" || len(resp.Issues) != 0 {
		t.Fatalf("unexpected copilot response: %+v", resp)
	}
	if len(client.requests) != 1 {
		t.Fatalf("expected 1 LLM call, got %d", len(client.requests))
	}
	// System prompt must be grounded in actual catalog tools and channels.
	sys := client.requests[0].System
	if !strings.Contains(sys, "query_devices") || !strings.Contains(sys, `"ops"`) {
		t.Errorf("system prompt missing live catalog grounding")
	}
	// Verify left-to-right non-overlapping auto-layout.
	trig := resp.Definition.Trigger.Position
	s0 := resp.Definition.Steps[0].Position
	s1 := resp.Definition.Steps[1].Position
	if !(trig.X < s0.X && s0.X < s1.X) {
		t.Errorf("expected left-to-right X ordering, got trigger=%+v s0=%+v s1=%+v", trig, s0, s1)
	}
}

func TestCopilotOnePassAutoRepair(t *testing.T) {
	// First draft uses an unknown tool ("nonexistent_tool"); repair pass fixes it to "query_devices".
	client := &stubLLMClient{
		responses: []string{
			`{
				"name": "检查设备",
				"description": "检查设备",
				"summary": "初稿",
				"definition": {
					"trigger": {"type": "manual"},
					"steps": [
						{"id": "q1", "type": "query", "name": "查设备", "config": {"tool": "nonexistent_tool", "args": {}}}
					],
					"edges": [{"from": "trigger", "to": "q1"}]
				}
			}`,
			`{
				"name": "检查设备",
				"description": "检查设备",
				"summary": "已修复工具名",
				"definition": {
					"trigger": {"type": "manual"},
					"steps": [
						{"id": "q1", "type": "query", "name": "查设备", "config": {"tool": "query_devices", "args": {}}}
					],
					"edges": [{"from": "trigger", "to": "q1"}]
				}
			}`,
		},
	}
	m := copilotTestModule(stubModels{client: client})
	resp, err := m.generateCopilotDraft(context.Background(), operatorUser, CopilotRequest{Prompt: "手动检查设备"})
	if err != nil {
		t.Fatalf("generateCopilotDraft: %v", err)
	}
	if len(resp.Issues) != 0 {
		t.Fatalf("expected repaired draft with 0 issues, got %+v", resp.Issues)
	}
	if len(client.requests) != 2 {
		t.Fatalf("expected exactly 2 LLM calls (initial + 1 repair), got %d", len(client.requests))
	}
	repairPrompt := client.requests[1].Messages[len(client.requests[1].Messages)-1].Text
	if !strings.Contains(repairPrompt, "unknown_tool") {
		t.Errorf("repair prompt did not include exact validation issue code: %s", repairPrompt)
	}
}

func TestCopilotModelUnavailableReturns503(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models Models
	}{
		{"nil models", nil},
		{"ErrNoModel", stubModels{err: llm.ErrNoModel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := copilotTestModule(tc.models)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/workflows/copilot",
				bytes.NewBufferString(`{"prompt":"创建一个巡检工作流"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			m.copilotHTTP(rec, req, operatorUser)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
			}
			var errBody struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
			if errBody.Code != "workflows.model_unavailable" {
				t.Fatalf("code = %q, want workflows.model_unavailable", errBody.Code)
			}
		})
	}
}

func TestAutoLayoutParallelBranchesNoOverlap(t *testing.T) {
	def := Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "a", Type: StepQuery},
			{ID: "b", Type: StepQuery},
			{ID: "c", Type: StepCondition},
			{ID: "t", Type: StepNotify},
			{ID: "f", Type: StepWait},
		},
		Edges: []Edge{
			{From: TriggerNode, To: "a"},
			{From: TriggerNode, To: "b"},
			{From: "a", To: "c"},
			{From: "b", To: "c"},
			{From: "c", To: "t", Branch: "true"},
			{From: "c", To: "f", Branch: "false"},
		},
	}
	autoLayoutIfNeeded(&def)
	// a and b share layer 1 with distinct Y; c is layer 2; t (true) sits above f (false) in layer 3.
	if def.Steps[0].Position.X != def.Steps[1].Position.X {
		t.Errorf("parallel steps a and b should share X: %+v vs %+v", def.Steps[0].Position, def.Steps[1].Position)
	}
	if math.Abs(def.Steps[0].Position.Y-def.Steps[1].Position.Y) < 100 {
		t.Errorf("parallel steps a and b overlap vertically: %+v vs %+v", def.Steps[0].Position, def.Steps[1].Position)
	}
	if !(def.Steps[2].Position.X > def.Steps[0].Position.X && def.Steps[3].Position.X > def.Steps[2].Position.X) {
		t.Errorf("layers should increase left-to-right: %+v", def.Steps)
	}
	if !(def.Steps[3].Position.Y < def.Steps[4].Position.Y) {
		t.Errorf("true branch should be placed above false branch: t=%+v f=%+v", def.Steps[3].Position, def.Steps[4].Position)
	}
	_ = notify.ChannelRef{}
}
