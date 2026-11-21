package agenttools

import (
	"context"
	"encoding/json"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/topology"
)

type topologyQueryFake struct {
	Topology
	query func(agent.TopologyQuery) (json.RawMessage, error)
}

func (f topologyQueryFake) Query(_ context.Context, _ auth.User, q agent.TopologyQuery) (json.RawMessage, error) {
	return f.query(q)
}

func TestTopologyLookupDistinguishesMissingFromAmbiguous(t *testing.T) {
	const node = "192.168.10.100:6379"
	fake := topologyQueryFake{query: func(q agent.TopologyQuery) (json.RawMessage, error) {
		if q.Node == "duplicate" {
			return nil, userError("有 2 个节点叫「duplicate」；请改用 ID 重试")
		}
		return nil, &topology.NodeNotFoundError{Name: q.Node}
	}}
	modules := newFake(nil)
	tool := toolNamed(t, Builtin(modules.handler(), fake, nil), "get_topology")
	for _, raw := range []string{`{"node":"` + node + `"}`, `{"node":"` + node + `","impact":true}`} {
		res, err := tool.Run(t.Context(), viewer, json.RawMessage(raw))
		if err != nil {
			t.Fatalf("lookup %s: %v", raw, err)
		}
		out := content(t, res)
		if out["node"] != node || out["found"] != false || res.Observation != agent.ObservationNotFound || res.Span != nil ||
			len(res.Targets) != 1 || res.Targets[0].Labels["instance"] != node {
			t.Errorf("lookup %s: %+v", raw, res)
		}
		if _, _, ok := tool.Digest(res.Content); ok {
			t.Errorf("digest replaced the not_found result: %s", res.Content)
		}
	}
	_, err := tool.Run(t.Context(), viewer, json.RawMessage(`{"node":"duplicate"}`))
	wantUserError(t, err, "请改用 ID 重试")
}
