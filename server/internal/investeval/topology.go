package investeval

import (
	"context"
	"encoding/json"
	"slices"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/rcaeval"
)

// simTopology answers get_topology from the simulated topology (agenttools.Topology): its services,
// datastores and hosts, the call edges between them and what runs on each host. It is the graph as
// the simulation built it, with no stale or undiscovered parts.
type simTopology struct{ sim *rcaeval.Scenario }

type topoNode struct {
	Kind string `json:"kind"` // service | datastore | host
	Name string `json:"name"`
}

type topoEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"` // calls | runs_on
}

func (t simTopology) kind(name string) string {
	switch {
	case slices.Contains(t.sim.Services, name):
		return "service"
	case slices.Contains(t.sim.Datastores, name):
		return "datastore"
	case slices.Contains(t.sim.Hosts, name):
		return "host"
	}
	return ""
}

// edges are every relation of the graph: the calls, then what runs on which host.
func (t simTopology) edges() []topoEdge {
	var out []topoEdge
	for _, e := range t.sim.Edges {
		out = append(out, topoEdge{From: e.From, To: e.To, Relation: "calls"})
	}
	for _, host := range t.sim.Hosts {
		for _, name := range t.sim.OnHost[host] {
			out = append(out, topoEdge{From: name, To: host, Relation: "runs_on"})
		}
	}
	return out
}

func (t simTopology) Subgraph(_ context.Context, _ auth.User, node string, depth int) (json.RawMessage, error) {
	if node == "" {
		return json.Marshal(map[string]any{
			"services": t.sim.Services, "datastores": t.sim.Datastores, "hosts": t.sim.Hosts, "edges": len(t.edges()),
		})
	}
	if t.kind(node) == "" {
		return nil, &agent.UserError{Message: "拓扑里没有节点「" + node + "」"}
	}
	edges := t.edges()
	reached := []string{node}
	for frontier, d := []string{node}, depth; d > 0 && len(frontier) > 0; d-- {
		var next []string
		for _, e := range edges {
			for _, pair := range [][2]string{{e.From, e.To}, {e.To, e.From}} {
				if slices.Contains(frontier, pair[0]) && !slices.Contains(reached, pair[1]) {
					reached = append(reached, pair[1])
					next = append(next, pair[1])
				}
			}
		}
		frontier = next
	}
	nodes := make([]topoNode, 0, len(reached))
	for _, name := range reached {
		nodes = append(nodes, topoNode{Kind: t.kind(name), Name: name})
	}
	var kept []topoEdge
	for _, e := range edges {
		if slices.Contains(reached, e.From) && slices.Contains(reached, e.To) {
			kept = append(kept, e)
		}
	}
	return json.Marshal(map[string]any{"node": topoNode{Kind: t.kind(node), Name: node}, "depth": depth, "nodes": nodes, "edges": kept})
}

// Impact lists what depends on node, nearest first: its callers and theirs, and for a host the
// services and datastores on it and their callers.
func (t simTopology) Impact(_ context.Context, _ auth.User, node string) (json.RawMessage, error) {
	if t.kind(node) == "" {
		return nil, &agent.UserError{Message: "拓扑里没有节点「" + node + "」"}
	}
	type hit struct {
		topoNode
		Hops int `json:"hops"`
	}
	var out []hit
	seen := []string{node}
	frontier, hops := []string{node}, 1
	if t.kind(node) == "host" {
		frontier, hops = nil, 2
		for _, name := range t.sim.OnHost[node] {
			seen = append(seen, name)
			frontier = append(frontier, name)
			out = append(out, hit{topoNode{Kind: t.kind(name), Name: name}, 1})
		}
	}
	for ; len(frontier) > 0; hops++ {
		var next []string
		for _, e := range t.sim.Edges {
			if slices.Contains(frontier, e.To) && !slices.Contains(seen, e.From) {
				seen = append(seen, e.From)
				next = append(next, e.From)
				out = append(out, hit{topoNode{Kind: t.kind(e.From), Name: e.From}, hops})
			}
		}
		frontier = next
	}
	return json.Marshal(map[string]any{"node": topoNode{Kind: t.kind(node), Name: node}, "impacted": out})
}
