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
		{18, "service", "unrelated-on-C", 0},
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

func TestImpactReplayFoldedContainers(t *testing.T) {
	for _, relation := range []string{relationMonitors, relationTalksTo} {
		t.Run(relation, func(t *testing.T) {
			f := impactReplay(relation)
			g := build(f.snap, staleAfter, true, false)
			for _, tc := range []struct {
				start int64
				want  []int64
			}{{4, []int64{5, 7, 9}}, {10, []int64{16, 14}}} {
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
				if tc.start == 10 {
					for i, item := range items {
						hostingEdge := []string{"e118", "e115"}[i]
						if item.hops != 1 || item.via != relationTalksTo || !slices.Equal(item.path, []int64{10, item.id}) ||
							!slices.Equal(item.edges, []string{"e114", hostingEdge}) {
							t.Errorf("folded container should be one dependency hop: %+v", item)
						}
					}
				}
			}

			hostItems := map[int64]impacted{}
			for _, item := range g.impact(2) {
				hostItems[item.id] = item
			}
			for _, id := range []int64{4, 7, 10, 11, 12} {
				if item := hostItems[id]; item.hops != 1 || item.via != relationRunsOn || !item.unavailable {
					t.Errorf("node %d on unavailable host B: %+v", id, item)
				}
			}
		})
	}
}

func TestImpactThroughVisibleContainers(t *testing.T) {
	f := impactReplay(relationMonitors)
	g := build(f.snap, staleAfter, true, true)
	items := g.impact(10)
	if len(items) != 4 {
		t.Fatalf("Kafka impact = %+v", items)
	}
	for i, want := range []struct {
		id, container int64
	}{{15, 15}, {13, 13}, {16, 15}, {14, 13}} {
		item := items[i]
		via, path := relationTalksTo, []int64{10, want.container}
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
	f.edge(10, 2, 1, relationTalksTo, nil, 0)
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
	if hits := g.walk(1, "upstream", map[string]bool{relationTalksTo: true, relationBelongsTo: true}, 3); len(hits) != 2 {
		t.Fatalf("degraded container must not pass impact through belongs_to: %+v", hits)
	}
}
