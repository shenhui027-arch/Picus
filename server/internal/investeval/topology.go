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

func (t simTopology) Query(_ context.Context, _ auth.User, q agent.TopologyQuery) (json.RawMessage, error) {
	edges := t.edges()
	if q.Node == "" {
		return json.Marshal(map[string]any{
			"services": t.sim.Services, "datastores": t.sim.Datastores, "hosts": t.sim.Hosts, "edges": len(edges),
		})
	}
	startKind := t.kind(q.Node)
	if startKind == "" {
		return nil, &agent.UserError{Message: "拓扑里没有节点「" + q.Node + "」"}
	}
	if len(q.Relations) > 0 {
		edges = slices.DeleteFunc(edges, func(e topoEdge) bool { return !slices.Contains(q.Relations, e.Relation) })
	}
	limit := 30
	if q.Limit != 0 {
		limit = min(limit, q.Limit)
	}
	nodes := []topoNode{{Kind: startKind, Name: q.Node}}
	seen := map[string]bool{q.Node: true}
	kept := map[string]bool{q.Node: true}
	frontier := map[string]bool{q.Node: true}
	for hop := 0; hop < q.Hops && len(frontier) > 0 && len(nodes) < limit; hop++ {
		var next []string
		for _, e := range edges {
			if q.Direction != "upstream" && frontier[e.From] && !seen[e.To] {
				seen[e.To] = true
				next = append(next, e.To)
			}
			if q.Direction != "downstream" && frontier[e.To] && !seen[e.From] {
				seen[e.From] = true
				next = append(next, e.From)
			}
		}
		slices.Sort(next)
		clear(frontier)
		for _, name := range next {
			frontier[name] = true
			kind := t.kind(name)
			filterKind := kind
			if kind == "datastore" {
				filterKind = "middleware"
			}
			if len(q.Kinds) > 0 && !slices.Contains(q.Kinds, filterKind) {
				continue
			}
			nodes = append(nodes, topoNode{Kind: kind, Name: name})
			kept[name] = true
			if len(nodes) == limit {
				break
			}
		}
	}
	keptEdges := []topoEdge{}
	for _, e := range edges {
		if kept[e.From] && kept[e.To] {
			keptEdges = append(keptEdges, e)
		}
	}
	return json.Marshal(map[string]any{"nodes": nodes, "edges": keptEdges})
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
