package agenttools

import (
	"encoding/json"
	"testing"

	"picus/internal/agent"
)

func TestTCPInfoPassesLocalPort(t *testing.T) {
	modules := newFake(map[string]reply{
		"GET /api/v1/devices/tcp-info": ok(`{"local_port":8443,"matched":0,"connections":[]}`),
	})
	tool := TCPInfo(modules.handler())
	got, err := tool.Run(t.Context(), viewer, json.RawMessage(`{"host":"node-a","local_port":8443}`))
	if err != nil {
		t.Fatal(err)
	}
	if query := modules.only(t).query; query.Get("host") != "node-a" || query.Get("local_port") != "8443" {
		t.Fatalf("request parameters: %v", query)
	}
	if got.Observation != agent.ObservationNoData {
		t.Fatalf("empty snapshot observation: %q", got.Observation)
	}
}
