package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

// What the AI investigation reads of the graph (agenttools.Topology). It is the same graph the
// console shows, folded the same way, boiled down for a model: names next to ids, English keys,
// and none of the per-source timestamps and ports that only the screen needs.

const (
	agentMaxNodes     = 200 // a subgraph lists at most this many nodes
	agentNamesPerKind = 50  // the overview names at most this many nodes of a kind
	agentMaxAmbiguous = 10  // an ambiguous name lists at most this many candidates
)

type agentNode struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Subtype    string    `json:"subtype,omitempty"`
	Namespace  string    `json:"namespace,omitempty"`
	Status     string    `json:"status"`
	Reason     *reason   `json:"reason,omitempty"`
	Hints      []*reason `json:"hints,omitempty"`
	Stale      bool      `json:"stale"`
	Discovered bool      `json:"discovered"`
	// Presence is "online", "disconnected" (no longer seen), "unknown" (its source cannot look) or
	// "known_offline"; LastSeen says when a source last saw it.
	Presence string     `json:"presence"`
	LastSeen *time.Time `json:"last_seen_at,omitempty"`
}

func agentNodeOf(n *gnode) agentNode {
	v := presentNode(n)
	return agentNode{ID: v.ID, Kind: v.Kind, Name: v.Name, Subtype: v.Subtype, Namespace: v.Namespace, Status: v.Status, Reason: v.Reason, Hints: v.Hints,
		Stale: v.Stale, Discovered: v.Discovered, Presence: v.Presence.State, LastSeen: v.Presence.LastSeen}
}

type agentSource struct {
	Source string `json:"source"`
	Via    string `json:"via,omitempty"`
}

type agentEdge struct {
	From     string        `json:"from"`
	FromID   int64         `json:"from_id"`
	To       string        `json:"to"`
	ToID     int64         `json:"to_id"`
	Relation string        `json:"relation"`
	Stale    bool          `json:"stale"`
	Sources  []agentSource `json:"sources"`
	Presence string        `json:"presence"`
	LastSeen *time.Time    `json:"last_seen_at,omitempty"`
}

// Subgraph answers get_topology without impact: the overview of the whole graph when node is
// empty, otherwise the nodes and edges within depth hops of it.
func (m *Module) Subgraph(ctx context.Context, user auth.User, node string, depth int) (json.RawMessage, error) {
	g, warnings, id, err := m.agentGraph(ctx, user, node)
	if err != nil {
		return nil, err
	}
	if node == "" {
		return json.Marshal(g.overview(warnings))
	}
	keep := g.around(id, depth)
	ids := []int64{id} // the node asked about always makes the cut
	for _, x := range g.order {
		if keep[x] && x != id {
			ids = append(ids, x)
		}
	}
	out := map[string]any{"node": agentNodeOf(g.nodes[id]), "depth": depth, "warnings": warnings}
	if len(ids) > agentMaxNodes {
		out["truncated"] = fmt.Sprintf("已截断，共 %d 个节点，只列出 %d 个；可以减小 depth", len(ids), agentMaxNodes)
		ids = ids[:agentMaxNodes]
		keep = keepSet{}
		for _, x := range ids {
			keep[x] = true
		}
	}
	nodes := make([]agentNode, 0, len(ids))
	for _, x := range ids {
		nodes = append(nodes, agentNodeOf(g.nodes[x]))
	}
	// Only relations seen now are dependencies; the others are listed apart, so that a disconnected
	// or unverifiable relation is never taken for a live one.
	edges, inactive := []agentEdge{}, []agentEdge{}
	for _, e := range g.edges {
		if !keep[e.From] || !keep[e.To] {
			continue
		}
		sources := make([]agentSource, 0, len(e.Sources))
		for _, s := range e.Sources {
			sources = append(sources, agentSource{s.Source, s.Via})
		}
		edge := agentEdge{g.nodes[e.From].row.Name, e.From, g.nodes[e.To].row.Name, e.To, e.Relation, e.Stale, sources, e.presence.State, e.presence.LastSeen}
		if e.presence.State == presenceOnline {
			edges = append(edges, edge)
		} else {
			inactive = append(inactive, edge)
		}
	}
	out["nodes"], out["edges"], out["inactive_edges"] = nodes, edges, inactive
	return json.Marshal(out)
}

// Impact answers get_topology with impact: what is affected when node is unavailable, nearest first.
func (m *Module) Impact(ctx context.Context, user auth.User, node string) (json.RawMessage, error) {
	g, _, id, err := m.agentGraph(ctx, user, node)
	if err != nil {
		return nil, err
	}
	type item struct {
		ID        int64    `json:"id"`
		Name      string   `json:"name"`
		Kind      string   `json:"kind"`
		Status    string   `json:"status"`
		Hops      int      `json:"hops"`
		Via       string   `json:"via"`
		PathNames []string `json:"path_names"`
		Stale     bool     `json:"stale"`
		Redundant bool     `json:"redundant"`
		Presence  string   `json:"presence"`
	}
	counts := newImpactCounts()
	items := []item{}
	for _, x := range g.impact(id) {
		n := g.nodes[x.id]
		names := make([]string, 0, len(x.path))
		for _, p := range x.path {
			names = append(names, g.nodes[p].row.Name)
		}
		items = append(items, item{n.row.ID, n.row.Name, n.kind(), n.status, x.hops, x.via, names, x.stale, x.redundant, n.presence.State})
		if bucket := impactBucket(n.kind()); bucket != "" {
			counts[bucket]++
			counts["total"]++
		}
	}
	return json.Marshal(map[string]any{"node": agentNodeOf(g.nodes[id]), "counts": counts, "items": items})
}

// overview counts the graph and names what is not healthy and what exists, so the model learns
// which names it can ask about.
func (g *graph) overview(warnings []*reason) map[string]any {
	type kindList struct {
		Count   int      `json:"count"`
		Names   []string `json:"names"`
		Omitted int      `json:"omitted,omitempty"`
	}
	type abnormal struct {
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Status string `json:"status"`
		Reason string `json:"reason_code,omitempty"`
	}
	// missing are the nodes no source sees now: disconnected, unknown or kept offline.
	type missing struct {
		Name     string     `json:"name"`
		Kind     string     `json:"kind"`
		Presence string     `json:"presence"`
		LastSeen *time.Time `json:"last_seen_at"`
	}
	byKind := map[string]*kindList{}
	problems := []abnormal{}
	gone := []missing{}
	for _, id := range g.order {
		n := g.nodes[id]
		list := byKind[n.kind()]
		if list == nil {
			list = &kindList{Names: []string{}}
			byKind[n.kind()] = list
		}
		list.Count++
		if len(list.Names) < agentNamesPerKind {
			list.Names = append(list.Names, n.row.Name)
		} else {
			list.Omitted++
		}
		if n.presence.State != presenceOnline && len(gone) < agentNamesPerKind {
			gone = append(gone, missing{n.row.Name, n.kind(), n.presence.State, n.presence.LastSeen})
		}
		switch n.status {
		case statusWarn, statusBad, statusOffline:
			a := abnormal{Name: n.row.Name, Kind: n.kind(), Status: n.status}
			if n.reason != nil {
				a.Reason = n.reason.Code
			}
			problems = append(problems, a)
		}
	}
	return map[string]any{"total_nodes": len(g.order), "total_edges": len(g.edges), "kinds": byKind, "abnormal": problems, "not_online": gone, "warnings": warnings}
}

// agentGraph checks the role once, loads the graph as the console shows it by default (interfaces
// folded into their owners) and finds the node asked about; id is 0 when node is empty.
func (m *Module) agentGraph(ctx context.Context, user auth.User, node string) (*graph, []*reason, int64, error) {
	if !user.Can("viewer") {
		return nil, nil, 0, &agent.UserError{Message: "没有权限查看拓扑"}
	}
	g, _, warnings, _, err := m.loadGraph(ctx, true, false)
	if err != nil {
		return nil, nil, 0, err
	}
	node = strings.TrimSpace(node)
	if node == "" {
		return g, warnings, 0, nil
	}
	// An id wins over a name; a node may well be named "443", so a number that is no id falls through.
	if n, err := strconv.ParseInt(node, 10, 64); err == nil {
		if id := g.visible(n); g.nodes[id] != nil {
			return g, warnings, id, nil
		}
	}
	var found []*gnode
	for _, id := range g.order {
		if strings.EqualFold(g.nodes[id].row.Name, node) {
			found = append(found, g.nodes[id])
		}
	}
	switch len(found) {
	case 0:
		return nil, nil, 0, &agent.UserError{Message: fmt.Sprintf("没有找到名为或 ID 为「%s」的节点；不带 node 调用可以先看概览里有哪些节点", node)}
	case 1:
		return g, warnings, found[0].row.ID, nil
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].kind() < found[j].kind() })
	var list []string
	for i, n := range found {
		if i == agentMaxAmbiguous {
			list = append(list, "…")
			break
		}
		list = append(list, fmt.Sprintf("%s（ID %d）", n.kind(), n.row.ID))
	}
	return nil, nil, 0, &agent.UserError{Message: fmt.Sprintf("有 %d 个节点叫「%s」：%s；请改用 ID 重试", len(found), node, strings.Join(list, "、"))}
}
