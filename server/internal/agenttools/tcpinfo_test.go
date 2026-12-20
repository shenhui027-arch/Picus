package agenttools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func TestTCPInfoPassesLocalPort(t *testing.T) {
	modules := newFake(map[string]reply{
		"GET /api/v1/devices/tcp-info": ok(`{"device":{"device_id":42,"device_name":"node-a","edge_runtime":"k8s"},"snapshot":{"local_port":8443,"matched":0,"connections":[]}}`),
	})
	tool := toolNamed(t, Investigation(modules.handler()), "get_tcp_info")
	got, err := tool.Run(t.Context(), viewer, json.RawMessage(`{"host":"device:42","local_port":8443}`))
	if err != nil {
		t.Fatal(err)
	}
	if query := modules.only(t).query; query.Get("host") != "device:42" || query.Get("local_port") != "8443" {
		t.Fatalf("request parameters: %v", query)
	}
	if got.Observation != agent.ObservationNoData || !strings.Contains(got.Content, `"edge_runtime":"k8s"`) ||
		!strings.Contains(got.Content, `"local_port":8443`) {
		t.Fatalf("empty snapshot = %s, observation = %q", got.Content, got.Observation)
	}
}

func TestInvestigationSharesTCPAllowanceWithNetworkSpecialist(t *testing.T) {
	modules := newFake(map[string]reply{
		"GET /api/v1/devices/tcp-info": ok(`{"snapshot":{"local_port":8443,"matched":1}}`),
	})
	api := modules.handler()
	builtin := Builtin(api, nil, nil)
	extra := Investigation(api)
	for _, tool := range extra {
		if !tool.ReadOnly || tool.MinRole != "viewer" || slices.ContainsFunc(builtin, func(b agent.Tool) bool { return b.Name == tool.Name }) {
			t.Fatalf("unexpected scope for %s", tool.Name)
		}
	}

	const args = `{"host":"device:42","local_port":8443}`
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("delegate", "delegate_task", `{"specialist":"network","task":"查看服务端连接"}`)),
		llmtest.Tools(llmtest.Call("tcp", "get_tcp_info", args)),
		llmtest.Text("查到服务端连接。"),
		llmtest.Text("已核实。"),
	)
	result, err := agent.NewMemory(nil).Run(t.Context(), agent.Request{
		Kind: agent.KindInvestigation, Model: model, User: viewer, Tools: append(builtin, extra...),
		History: []llm.Message{{Role: llm.RoleUser, Text: "检查连接"}},
	})
	if err != nil || result.Status != agent.StatusCompleted || model.Calls() != 4 || modules.only(t).user.ID != viewer.ID {
		t.Fatalf("delegated run: %+v, %v", result, err)
	}

	tcp := toolNamed(t, extra, "get_tcp_info")
	for range 2 {
		if _, err := tcp.Run(t.Context(), viewer, json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tcp.Run(t.Context(), viewer, json.RawMessage(args)); err == nil || len(modules.all()) != 3 {
		t.Fatalf("fourth call: %v, requests=%d", err, len(modules.all()))
	}
	next := toolNamed(t, Investigation(api), "get_tcp_info")
	if _, err := next.Run(t.Context(), viewer, json.RawMessage(args)); err != nil {
		t.Fatalf("new investigation: %v", err)
	}
}
