package topology

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"picus/internal/agent"
)

type queryResult struct {
	Nodes []struct {
		ID   int64    `json:"id"`
		Name string   `json:"name"`
		Kind string   `json:"kind"`
		Hops int      `json:"hops"`
		Path []string `json:"path"`
	} `json:"nodes"`
	Edges        []map[string]any `json:"edges"`
	PendingEdges []map[string]any `json:"pending_edges"`
	Omitted      struct {
		Nodes map[string]int `json:"nodes"`
		Edges int            `json:"edges"`
	} `json:"omitted"`
	Hint string `json:"hint"`
}

func roundTrip(t *testing.T, v any, into any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

func (r queryResult) names() []string {
	var out []string
	for _, n := range r.Nodes {
		out = append(out, n.Name)
	}
	return out
}

// bigGraph: 2000 services, each calling the one at half its number (a heap): service 1 is called,
// through some hops, by every other one.
func bigGraph() *graph {
	f := newFixture()
	for i := int64(1); i <= 2000; i++ {
		f.node(i, "service", fmt.Sprintf("svc-%04d", i), 0)
	}
	for i := int64(2); i <= 2000; i++ {
		f.edge(10000+i, i, i/2, "calls", nil, 0)
	}
	return build(f.snap, staleAfter, true, true)
}

func TestAgentQueriesStayWithinLimitsOnALargeGraph(t *testing.T) {
	g := bigGraph()
	limits := agentLimits{nodes: 30, edges: 60}
	var sub queryResult
	roundTrip(t, g.agentQuery(1, agent.TopologyQuery{Node: "1", Direction: "both", Hops: 5}, limits, nil), &sub)
	if len(sub.Nodes) > 30 || len(sub.Edges)+len(sub.PendingEdges) > 60 {
		t.Fatalf("subgraph: %d nodes, %d edges", len(sub.Nodes), len(sub.Edges)+len(sub.PendingEdges))
	}
	if names := sub.names(); len(names) == 0 || names[0] != "svc-0001" || !slices.Contains(names, "svc-0002") || !slices.Contains(names, "svc-0003") {
		t.Fatalf("the start and its nearest nodes are missing: %v", names)
	}
	for i := 1; i < len(sub.Nodes); i++ {
		if sub.Nodes[i].Hops < sub.Nodes[i-1].Hops {
			t.Fatalf("not nearest first: %v then %v", sub.Nodes[i-1], sub.Nodes[i])
		}
	}
	if sub.Omitted.Nodes["service"] == 0 || sub.Hint == "" {
		t.Fatalf("truncation not told: omitted %+v, hint %q", sub.Omitted, sub.Hint)
	}
	if n := sub.Nodes[len(sub.Nodes)-1]; len(n.Path) != n.Hops+1 || n.Path[0] != "svc-0001" || n.Path[len(n.Path)-1] != n.Name {
		t.Fatalf("path of %s = %v", n.Name, n.Path)
	}
	for _, e := range sub.Edges {
		if _, ok := e["sources"]; ok {
			t.Fatalf("edge carries sources without detail: %v", e)
		}
	}

	raw, err := json.Marshal(g.agentOverview(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 4000 {
		t.Fatalf("overview of 2000 nodes is %d bytes", len(raw))
	}
	var overview struct {
		TotalNodes int            `json:"total_nodes"`
		Kinds      map[string]int `json:"kinds"`
		Abnormal   []any          `json:"abnormal"`
		NotOnline  []any          `json:"not_online"`
	}
	roundTrip(t, json.RawMessage(raw), &overview)
	if overview.TotalNodes != 2000 || overview.Kinds["service"] != 2000 || len(overview.Abnormal) > 10 || len(overview.NotOnline) > 10 {
		t.Fatalf("overview: %+v", overview)
	}

	var impact struct {
		Items []struct {
			Name string `json:"name"`
			Hops int    `json:"hops"`
		} `json:"items"`
		Counts  map[string]int `json:"counts"`
		Omitted map[string]int `json:"omitted"`
	}
	roundTrip(t, g.agentImpact(1, 30), &impact)
	if len(impact.Items) != 30 || impact.Items[0].Hops != 1 || impact.Counts["total"] != 1999 ||
		impact.Counts["service"] != 1999 || impact.Omitted["service"] != 1969 {
		t.Fatalf("impact: %d items, counts %v, omitted %v", len(impact.Items), impact.Counts, impact.Omitted)
	}
	got := map[string]bool{}
	for _, item := range impact.Items {
		got[item.Name] = true
	}
	if !got["svc-0002"] || !got["svc-0003"] {
		t.Fatalf("the nearest callers are missing from the impact: %v", impact.Items)
	}
}

// web -calls-> api -depends_on-> db; api runs_on host; exporter monitors db; a <-> b call each other.
func smallGraph() *graph {
	f := newFixture()
	for _, n := range []struct {
		id         int64
		kind, name string
	}{{1, "service", "web"}, {2, "service", "api"}, {3, "middleware", "db"}, {4, "host", "host-1"}, {5, "process", "exporter"},
		{6, "service", "a"}, {7, "service", "b"}} {
		f.node(n.id, n.kind, n.name, 0)
	}
	f.edge(10, 1, 2, "calls", nil, 0)
	f.edge(11, 2, 3, "depends_on", nil, 0)
	f.edge(12, 2, 4, "runs_on", nil, 0)
	f.edge(13, 5, 3, "monitors", nil, 0)
	f.edge(14, 6, 7, "calls", nil, 0)
	f.edge(15, 7, 6, "calls", nil, 0)
	return build(f.snap, staleAfter, true, true)
}

func TestAgentQueryDirectionsAndFilters(t *testing.T) {
	g := smallGraph()
	limits := agentLimits{nodes: 30, edges: 60}
	query := func(start int64, q agent.TopologyQuery) []string {
		t.Helper()
		var r queryResult
		roundTrip(t, g.agentQuery(start, q, limits, nil), &r)
		names := r.names()
		slices.Sort(names)
		return names
	}
	for _, c := range []struct {
		name  string
		start int64
		q     agent.TopologyQuery
		want  []string
	}{
		{"downstream of api", 2, agent.TopologyQuery{Direction: "downstream", Hops: 2}, []string{"api", "db", "host-1"}},
		{"downstream of api, dependencies only", 2, agent.TopologyQuery{Direction: "downstream", Relations: []string{"depends_on"}, Hops: 2}, []string{"api", "db"}},
		{"upstream of db", 3, agent.TopologyQuery{Direction: "upstream", Hops: 3}, []string{"api", "db", "web"}},
		{"upstream of db, one hop", 3, agent.TopologyQuery{Direction: "upstream", Hops: 1}, []string{"api", "db"}},
		{"both around db, hosts only", 3, agent.TopologyQuery{Direction: "both", Kinds: []string{"host"}, Hops: 2}, []string{"db", "host-1"}},
		{"monitors only when asked", 3, agent.TopologyQuery{Direction: "both", Hops: 1}, []string{"api", "db"}},
		{"monitors asked for", 3, agent.TopologyQuery{Direction: "both", Relations: []string{"monitors"}, Hops: 1}, []string{"db", "exporter"}},
		{"a cycle ends", 6, agent.TopologyQuery{Direction: "downstream", Hops: 5}, []string{"a", "b"}},
	} {
		if got := query(c.start, c.q); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
