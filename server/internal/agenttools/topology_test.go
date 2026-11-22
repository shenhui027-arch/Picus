package agenttools

import (
	"context"
	"encoding/json"
	"strings"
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

// A name@host query whose same-name nodes have an unknown host is no evidence the node is missing
// (#349): only a confirmed miss is not_found, and a confirmed match is an ordinary observation.
func TestTopologyNameAtHostWithUnknownOwnershipIsNotNotFound(t *testing.T) {
	fake := topologyQueryFake{query: func(q agent.TopologyQuery) (json.RawMessage, error) {
		switch q.Node {
		case "cache@host-a":
			return json.RawMessage(`{"node":{"id":11,"name":"cache","presence":"online"},"direction":"both","hops":2,"nodes":[],"edges":[]}`), nil
		case "cache@host-b":
			return nil, &topology.NodeHostUnknownError{Name: "cache", Host: "host-b", Total: 1,
				Candidates: []topology.NodeCandidate{{ID: 12, Kind: "middleware", Presence: "online", Sources: []string{"edge"}}}}
		}
		return nil, &topology.NodeNotFoundError{Name: q.Node}
	}}
	tool := toolNamed(t, Builtin(newFake(nil).handler(), fake, nil), "get_topology")
	run := func(node string) agent.ToolResult {
		t.Helper()
		res, err := tool.Run(t.Context(), viewer, json.RawMessage(`{"node":"`+node+`"}`))
		if err != nil {
			t.Fatalf("lookup %s: %v", node, err)
		}
		return res
	}
	if res := run("cache@host-a"); res.Observation != "" {
		t.Errorf("confirmed match: observation %q", res.Observation)
	}
	res := run("cache@host-b")
	if res.Observation == agent.ObservationNotFound || res.Observation != agent.ObservationAmbiguousScope || res.Targets != nil ||
		!strings.Contains(res.Content, "ID 12") {
		t.Errorf("unknown ownership: %+v", res)
	}
	if res := run("nope@host-a"); res.Observation != agent.ObservationNotFound {
		t.Errorf("confirmed miss: observation %q", res.Observation)
	}
}
