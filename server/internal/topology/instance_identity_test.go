package topology

import (
	"testing"
	"time"

	"picus/internal/topology/discover"
)

func TestInstanceLabelIsNotIdentity(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "hadoop102", 0)
	f.node(2, "host", "hadoop103", 0)
	const raw = "redis@redis:6379"
	f.node(3, "middleware", raw, 1)
	f.node(4, "middleware", raw, 2)
	f.node(5, "middleware", raw, 0)
	f.node(6, "middleware", "customer alias", 1)
	f.snap.nodes[5].Manual = true
	for _, id := range []int64{3, 4, 5, 6} {
		f.attr(id, discover.AttrSubtype, "redis")
		f.attr(id, discover.AttrPort, 6379)
	}
	g := build(f.snap, staleAfter, true, true)
	views := graphNodes(g, nil, nil, nil)
	a := &Assets{g: g}
	for id, want := range map[int64]string{3: "Redis · hadoop102:6379", 4: "Redis · hadoop103:6379", 5: "", 6: ""} {
		n := g.nodes[id]
		if want != "" {
			if got, err := g.resolveNode(want, "middleware"); err != nil || got != id {
				t.Fatalf("cannot follow displayed label %q: %d %v", want, got, err)
			}
		}
		peer := g.peerOf(n)
		asset, _ := a.Node(id)
		v := views[id-1]
		if v.DisplayName != want || peer.DisplayName != want || asset.DisplayName != want || peer.Subtype != "redis" {
			t.Fatalf("inconsistent middleware label for %d: %q %q %q", id, v.DisplayName, peer.DisplayName, asset.DisplayName)
		}
		if id != 6 && (v.Name != raw || peer.Name != raw || asset.Name != raw || n.row.Name != raw) {
			t.Fatalf("source name changed for %d", id)
		}
	}
}

func TestOwnerServiceRequiresUniqueCurrentEvidence(t *testing.T) {
	f := newFixture()
	f.node(1, "service", "shop", 0)
	f.node(2, "service", "other", 0)
	f.node(3, "container", "shop", 0)
	f.node(4, "process", "shop", 0)
	f.node(5, "container", "shared", 0)
	f.node(6, "container", "shop", 0)
	f.node(7, "container", "shop", 0)
	f.node(8, "process", "worker", 0)
	f.edge(1, 1, 3, relationRunsOn, map[string]any{"via": "trace"}, 0)
	f.edge(2, 2, 3, relationRunsOn, nil, time.Hour)
	f.edge(3, 4, 1, relationTalksTo, nil, 0)
	f.edge(4, 1, 5, relationRunsOn, nil, 0)
	f.edge(5, 2, 5, relationRunsOn, nil, 0)
	f.edge(6, 1, 6, relationRunsOn, map[string]any{"via": "container_name"}, 0)
	f.edge(7, 1, 7, relationRunsOn, nil, 0)
	f.edge(8, 8, 1, relationBelongsTo, nil, 0)
	g := build(f.snap, staleAfter, true, true)
	g.adj[7][0].presence.State = presencePending
	for id, want := range map[int64]int64{3: 1, 4: 0, 5: 0, 6: 0, 7: 0, 8: 1} {
		if got := g.ownerServiceID(g.nodes[id]); got != want {
			t.Errorf("node %d owner %d, want %d", id, got, want)
		}
	}
}
