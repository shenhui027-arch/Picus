package topology

import (
	"context"
	"slices"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
)

// HistorySnapshot reads the same in-memory graph used by fault grouping.
func (m *Module) HistorySnapshot(ctx context.Context, user auth.User, members []incidents.Incident, hops int) (incidents.HistoryTopology, error) {
	if !user.Can("viewer") {
		return incidents.HistoryTopology{}, &agent.UserError{Message: "没有权限查看拓扑"}
	}
	view, err := m.FusionView(ctx)
	if err != nil {
		return incidents.HistoryTopology{}, err
	}
	v := view.(*fusionView)
	g := v.g
	starts := map[int64]bool{}
	var since time.Time
	for _, inc := range members {
		if !inc.StartedAt.IsZero() && (since.IsZero() || inc.StartedAt.Before(since)) {
			since = inc.StartedAt
		}
		for _, id := range incidents.LocateHistoryIncident(v, inc) {
			starts[id] = true
		}
		service := inc.Service
		if service != "" && (service != inc.Labels["job"] || service == inc.Labels["service"] || service == inc.Labels["service_name"]) {
			for _, id := range v.Locate(incidents.ObjectService, service, incidents.ScopeOf(inc.Labels)) {
				starts[id] = true
			}
		}
	}
	relations := map[string]bool{
		relationCalls: true, relationDependsOn: true, relationConnects: true,
		relationTalksTo: true, relationRunsOn: true, relationBelongsTo: true,
	}
	allowed := func(e *gedge) bool {
		return relations[e.Relation] && !e.excluded() &&
			(e.Manual || e.LastTraffic == nil || since.IsZero() || !e.LastTraffic.Before(since.Add(-7*24*time.Hour)))
	}
	kept := map[int64]int{}
	for start := range starts {
		for _, hit := range g.walkWhere(start, "both", relations, hops, allowed) {
			if n, ok := kept[hit.id]; !ok || hit.hops < n {
				kept[hit.id] = hit.hops
			}
		}
	}
	ids := make([]int64, 0, len(kept))
	for id := range kept {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b int64) int {
		if d := kept[a] - kept[b]; d != 0 {
			return d
		}
		if a < b {
			return -1
		}
		return 1
	})
	const maxNodes = 60
	for _, id := range ids[min(len(ids), maxNodes):] {
		delete(kept, id)
	}
	var out incidents.HistoryTopology
	for _, id := range ids[:min(len(ids), maxNodes)] {
		row := g.nodes[id].row
		node := incidents.HistoryNode{ID: id, Kind: row.Kind, Name: row.Name, Start: starts[id]}
		for _, a := range v.aliases {
			if a.NodeID == id && a.Value != row.Name {
				node.Aliases = append(node.Aliases, a.Value)
			}
		}
		slices.Sort(node.Aliases)
		node.Aliases = slices.Compact(node.Aliases)
		out.Nodes = append(out.Nodes, node)
		for _, e := range g.adj[id] {
			if _, ok := kept[e.To]; ok && e.From == id && allowed(e) &&
				(e.presence.State != presenceDormant || e.Manual) {
				out.Edges = append(out.Edges, incidents.HistoryEdge{From: id, To: e.To, Relation: e.Relation})
			}
		}
	}
	return out, nil
}
