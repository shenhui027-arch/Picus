package topology

import (
	"slices"

	"picus/internal/topology/discover"
)

// AlignInferred redirects new Edge observations once a traced identity is known.
// Its earlier inferred placement remains in the history. Reconcile that old
// placement only for the component map, without coalescing actual replicas or
// changing IDs, edges, acknowledgements or persisted observations.
func reconcileInferredServices(g *graph, components map[string]*MapComponent, keys map[int64]string, overrides []mapOverride) {
	byName := make(map[string][]*gnode)
	for _, id := range g.order {
		n := g.nodes[id]
		if n.kind() == MapKindService {
			byName[n.row.Name] = append(byName[n.row.Name], n)
		}
	}
	protected := map[string]bool{}
	for _, o := range overrides {
		protected[o.ComponentKey] = true
		if o.Action == OverrideMergeInto {
			protected[o.Value] = true
		}
	}
	for _, pair := range byName {
		if len(pair) != 2 { // Multiple namespaces or potential successors are ambiguous.
			continue
		}
		old, current := pair[0], pair[1]
		if current.stale {
			old, current = current, old
		}
		key, target := keys[old.row.ID], keys[current.row.ID]
		source, _ := old.row.Attrs[discover.AttrIdentitySource].(string)
		if key == "" || target == "" || key == target || protected[key] || protected[target] ||
			!old.stale || current.stale || old.row.Manual || current.row.Manual || old.presence.New ||
			!discover.IsInferredSource(source) ||
			!slices.Equal(old.sources, []string{string(discover.SourceEdge)}) ||
			!slices.Contains(current.sources, string(discover.SourceTraces)) ||
			!slices.Contains(current.sources, string(discover.SourceEdge)) {
			continue
		}
		oldNS, _ := old.row.Attrs[discover.AttrNamespace].(string)
		newNS, _ := current.row.Attrs[discover.AttrNamespace].(string)
		oldEnv, _ := old.row.Attrs[discover.AttrEnvironment].(string)
		newEnv, _ := current.row.Attrs[discover.AttrEnvironment].(string)
		if oldNS == "" || newNS != "" || oldEnv != newEnv || !samePlacement(g, old, current, oldNS, source) {
			continue
		}
		delete(components, key)
		delete(keys, old.row.ID)
	}
}

// Both membership and placement must have moved. In particular a stopped
// service with a name reused elsewhere, or with its own calls, stays visible.
func samePlacement(g *graph, old, current *gnode, namespace, source string) bool {
	// RunsOn can be reported directly by the runtime even when the service
	// identity has since been supplied explicitly. Trace-only placement is
	// insufficient to retire an Edge observation.
	placement := func(e *gedge) bool {
		return mapEdgeVia(e, source) || (e.Relation == relationRunsOn && mapEdgeVia(e, "container"))
	}
	hosts := make(map[int64]*gedge)
	var membership *gedge
	for _, e := range g.adj[current.row.ID] {
		if e.From != current.row.ID {
			continue
		}
		switch e.Relation {
		case relationRunsOn:
			if !e.Stale && !e.Manual && placement(e) {
				hosts[e.To] = e
			}
		case relationBelongsTo:
			if e.Manual || !placement(e) || membership != nil {
				return false
			}
			membership = e
		}
	}
	if membership == nil {
		return false
	}
	var host, app *gedge
	for _, e := range g.adj[old.row.ID] {
		dst := g.nodes[e.To]
		if e.From != old.row.ID || dst == nil || !e.Stale || e.Manual || !placement(e) {
			return false
		}
		switch e.Relation {
		case relationRunsOn:
			if hosts[e.To] == nil || dst.kind() != string(discover.KindHost) || !completeContainerInventory(dst) {
				return false
			}
			host = hosts[e.To]
		case relationBelongsTo:
			if membership.To != e.To || dst.stale || dst.kind() != string(discover.KindApplication) || dst.row.Name != namespace {
				return false
			}
			app = e
		default:
			return false
		}
	}
	if host == nil || app == nil {
		return false
	}
	if !membership.Stale {
		return true
	}
	// A runtime identity can replace its labels. Expired memberships then
	// prove a handover only if the same agent moved the label after the
	// original identity was last seen and still reports the same deployment.
	if len(hosts) != 1 || len(app.Sources) != 1 || len(membership.Sources) != 1 {
		return false
	}
	before, after := app.Sources[0], membership.Sources[0]
	if before.Source != string(discover.SourceEdge) || after.Source != before.Source ||
		before.Reporter == "" || before.Reporter != after.Reporter ||
		before.LastSeen == nil || after.LastSeen == nil || !after.LastSeen.After(*before.LastSeen) ||
		old.lastSeen == nil || !after.LastSeen.After(*old.lastSeen) {
		return false
	}
	return slices.ContainsFunc(host.Sources, func(s edgeSource) bool {
		return !s.Stale && s.Source == after.Source && s.Reporter == after.Reporter &&
			(s.Via == source || s.Via == "container")
	})
}
