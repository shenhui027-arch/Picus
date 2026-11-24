package agenttools

import (
	"encoding/json"
	"strings"
	"testing"

	"picus/internal/agent"
)

func TestTCPInfoPassesLocalPort(t *testing.T) {
	modules := newFake(map[string]reply{
		"GET /api/v1/devices/tcp-info": ok(`{"device":{"device_id":42,"device_name":"node-a","edge_runtime":"k8s"},"snapshot":{"local_port":8443,"matched":0,"connections":[]}}`),
	})
	tool := TCPInfo(modules.handler())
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
