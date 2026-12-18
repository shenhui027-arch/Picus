package topology

import (
	"fmt"
	"slices"
	"testing"

	"picus/internal/agent"
)

func impactReplay(scrapeRelation string) *fixture {
	f := newFixture()
	for _, n := range []struct {
		id         int64
		kind, name string
		owner      int64
	}{
		{1, "host", "A", 0}, {2, "host", "B", 0}, {3, "host", "C", 0},
		{4, "middleware", "mysql@B:3306", 2}, {5, "middleware", "haproxy@A:3307", 1},
		{6, "container", "ruoyi-container", 2}, {7, "service", "ruoyi", 0},
		{8, "container", "prometheus", 3}, {9, "service", "nginx", 0},
		{10, "middleware", "kafka@B", 2}, {11, "middleware", "zookeeper@B", 2},
		{12, "middleware", "redis@B", 2}, {13, "container", "checkout-container", 1},
		{14, "service", "checkout", 0}, {15, "container", "accounting-container", 1},
		{16, "service", "accounting", 0}, {17, "network_device", "switch", 0},
		{18, "service", "unrelated-on-C", 0}, {19, "container", "batch-worker", 2},
	} {
		f.node(n.id, n.kind, n.name, n.owner)
	}
	for i, e := range []struct {
		from, to int64
		rel      string
	}{
		{4, 2, relationRunsOn}, {5, 1, relationRunsOn}, {5, 4, relationTalksTo},
		{6, 2, relationBelongsTo}, {7, 6, relationRunsOn}, {7, 5, relationDependsOn},
		{6, 5, relationTalksTo}, {8, 3, relationBelongsTo}, {8, 5, scrapeRelation},
		{9, 7, relationCalls}, {10, 2, relationRunsOn}, {11, 2, relationRunsOn},
		{12, 2, relationRunsOn}, {13, 1, relationBelongsTo}, {13, 10, relationTalksTo},
		{14, 13, relationRunsOn}, {15, 1, relationBelongsTo}, {15, 10, relationTalksTo},
		{16, 15, relationRunsOn}, {2, 5, relationTalksTo}, {17, 4, relationDependsOn},
		{17, 3, relationConnects}, {18, 3, relationRunsOn},
		{19, 2, relationBelongsTo}, {19, 4, relationTalksTo},
	} {
		f.edge(int64(100+i), e.from, e.to, e.rel, nil, 0)
	}
	const demoServices = 14
	for i := int64(0); i < demoServices; i++ {
		container, service := 100+i, 200+i
		f.node(container, "container", fmt.Sprintf("otel-container-%02d", i), 1)
		f.node(service, "service", fmt.Sprintf("otel-service-%02d", i), 0)
		f.edge(200+i, container, 1, relationBelongsTo, nil, 0)
		f.edge(300+i, service, container, relationRunsOn, nil, 0)
		f.edge(400+i, service, 200+(i+1)%demoServices, relationCalls, nil, 0)
	}
	return f
}

func TestImpactReplayIncludesContainers(t *testing.T) {
	for _, relation := range []string{relationMonitors, relationTalksTo} {
		t.Run(relation, func(t *testing.T) {
			f := impactReplay(relation)
			g := build(f.snap, staleAfter, true, true)
			// TCP and monitoring observations are not proof of business impact.
			// A declared dependency and its confirmed upstream calls still count.
			for _, tc := range []struct {
				start int64
				want  []int64
			}{{4, nil}, {10, nil}, {5, []int64{7, 9}}} {
				items := g.impact(tc.start)
				var ids []int64
				for _, item := range items {
					ids = append(ids, item.id)
					if item.unavailable {
						t.Errorf("node %d is unavailable along dependency path %v", item.id, item.path)
					}
				}
				if !slices.Equal(ids, tc.want) {
					t.Fatalf("impact of %d = %v, want %v", tc.start, ids, tc.want)
				}
				upstream := g.walk(tc.start, "upstream", nil, 5)[1:]
				if len(upstream) != len(items) {
					t.Fatalf("upstream of %d = %+v, impact = %+v", tc.start, upstream, items)
				}
				for i, hit := range upstream {
					item := items[i]
					if hit.id != item.id || hit.hops != item.hops || hit.via != item.via ||
						hit.parent != item.path[item.hops-1] || !slices.Equal(hit.path, item.path) {
						t.Errorf("upstream %+v, impact %+v", hit, item)
					}
				}
			}

			hostItems := map[int64]impacted{}
			for _, item := range g.impact(2) {
				hostItems[item.id] = item
			}
			for _, id := range []int64{4, 10, 11, 12} {
				if item := hostItems[id]; item.hops != 1 || item.via != relationRunsOn || !item.unavailable {
					t.Errorf("node %d on unavailable host B: %+v", id, item)
				}
			}
			for _, id := range []int64{6, 19} {
				if item := hostItems[id]; item.hops != 1 || item.via != relationBelongsTo || !item.unavailable {
					t.Errorf("container %d on unavailable host B: %+v", id, item)
				}
			}
			if item := hostItems[7]; item.hops != 2 || item.via != relationRunsOn || !item.unavailable {
				t.Errorf("service on unavailable container: %+v", item)
			}
		})
	}
}

func TestImpactThroughVisibleContainers(t *testing.T) {
	f := impactReplay(relationMonitors)
	f.edge(700, 13, 10, relationDependsOn, nil, 0)
	f.edge(701, 15, 10, relationDependsOn, nil, 0)
	g := build(f.snap, staleAfter, true, true)
	items := g.impact(10)
	if len(items) != 4 {
		t.Fatalf("Kafka impact = %+v", items)
	}
	for i, want := range []struct {
		id, container int64
	}{{15, 15}, {13, 13}, {16, 15}, {14, 13}} {
		item := items[i]
		via, path := relationDependsOn, []int64{10, want.container}
		if want.id != want.container {
			via, path = relationRunsOn, append(path, want.id)
		}
		if item.id != want.id || item.unavailable || item.via != via || item.hops != len(path)-1 || !slices.Equal(item.path, path) {
			t.Errorf("Kafka impact hit %+v, want degraded node %d via %s along %v", item, want.id, via, path)
		}
	}
}

func TestImpactContinuesFromLaterUnavailablePath(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "host", 0)
	f.node(2, "container", "container", 1)
	f.node(3, "workload", "workload", 0)
	f.node(4, "process", "member", 0)
	f.edge(10, 2, 1, relationDependsOn, nil, 0)
	f.edge(11, 3, 1, relationRunsOn, nil, 0)
	f.edge(12, 2, 3, relationRunsOn, nil, 0)
	f.edge(13, 4, 2, relationBelongsTo, nil, 0)
	g := build(f.snap, staleAfter, true, true)
	if items := g.impact(1); len(items) != 3 || items[0].id != 2 || items[0].unavailable ||
		items[2].id != 4 || !items[2].unavailable || !slices.Equal(items[2].path, []int64{1, 3, 2, 4}) {
		t.Fatalf("host impact = %+v", items)
	}
	q := agent.TopologyQuery{Direction: "upstream", Hops: 3}
	limits := agentLimits{nodes: 30, edges: 60}
	var result queryResult
	roundTrip(t, g.agentQuery(1, q, limits, nil), &result)
	if len(result.Nodes) != 4 || result.Nodes[3].ID != 4 ||
		!slices.Equal(result.Nodes[3].Path, []string{"host", "workload", "container", "member"}) {
		t.Fatalf("upstream = %+v", result.Nodes)
	}
	if hits := g.walk(1, "upstream", nil, 2); len(hits) != 3 {
		t.Fatalf("two-hop upstream = %+v", hits)
	}
	if hits := g.walk(1, "upstream", map[string]bool{relationDependsOn: true, relationBelongsTo: true}, 3); len(hits) != 2 {
		t.Fatalf("degraded container must not pass impact through belongs_to: %+v", hits)
	}
}

func TestImpactRequiresLiveEvidenceBeyondTheFault(t *testing.T) {
	f := newFixture()
	f.node(1, "middleware", "redis", 0)
	f.node(2, "service", "api", 0)
	f.node(3, "service", "shop", 0)
	f.edge(10, 2, 1, relationDependsOn, nil, 0)
	f.edge(11, 3, 2, relationCalls, nil, 0)
	g := build(f.snap, staleAfter, true, true)
	g.nodes[1].presence.State = presenceDisconnected
	if got := g.impact(1); len(got) != 2 || got[1].id != 3 {
		t.Fatalf("a fault at the source suppressed live dependents: %+v", got)
	}
	for _, state := range []string{presenceUnknown, presenceKnownOffline, presenceDisconnected, presencePending, presenceDormant} {
		g.nodes[2].presence.State = state
		if got := g.impact(1); len(got) != 0 {
			t.Fatalf("propagated through %s node: %+v", state, got)
		}
		g.nodes[2].presence.State = presenceOnline
		g.edges[0].presence.State = state
		if got := g.impact(1); len(got) != 0 {
			t.Fatalf("propagated through %s link: %+v", state, got)
		}
		g.edges[0].presence.State = presenceOnline
	}
	g.edges[0].candidate = true
	if got := g.impact(1); len(got) != 0 {
		t.Fatalf("propagated through unresolved candidate: %+v", got)
	}
}

func TestImpactRedundancyNeedsIndependentLivePlacement(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "h1", 0)
	f.node(2, "host", "h2", 0)
	f.node(3, "container", "api", 1)
	f.node(4, "service", "api", 0)
	f.node(5, "service", "shop", 0)
	f.edge(10, 4, 1, relationRunsOn, nil, 0)
	f.edge(11, 4, 3, relationRunsOn, nil, 0)
	f.edge(12, 5, 4, relationCalls, nil, 0)
	g := build(f.snap, staleAfter, true, true)
	check := func(redundant bool) {
		t.Helper()
		got := g.impact(1)
		if len(got) == 0 || got[0].id != 4 || got[0].redundant != redundant || got[0].unavailable == redundant ||
			(redundant && len(got) != 1) || (!redundant && (len(got) != 2 || got[1].id != 5)) {
			t.Fatalf("expected redundancy %t, got %+v", redundant, got)
		}
	}
	check(false) // two records of the same deployment
	g.nodes[3].row.OwnerID = 2
	check(true)
	g.nodes[2].presence.State = presenceDisconnected
	check(false)
	g.nodes[2].presence.State = presenceOnline
	g.edges[1].presence.State = presencePending
	check(false)
}
