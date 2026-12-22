package topology

import (
	"reflect"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/telemetry"
)

var testNow = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)

func staleAfter(string) time.Duration { return 10 * time.Minute }

// graphFixture builds a snapshot from nodes "id kind name [owner]" and edges, all seen just now
// unless listed in old.
type fixture struct {
	snap snapshot
}

func (f *fixture) node(id int64, kind, name string, owner int64) {
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: id, Kind: kind, Name: name, OwnerID: owner, Attrs: map[string]any{},
		Sources: []sourceSeen{{Source: "edge", LastSeen: testNow}}})
}

func (f *fixture) edge(id, from, to int64, relation string, detail map[string]any, age time.Duration) {
	if detail == nil {
		detail = map[string]any{}
	}
	f.snap.edges = append(f.snap.edges, edgeRow{ID: id, From: from, To: to, Relation: relation, Source: "edge", Detail: detail,
		LastSeen: testNow.Add(-age)})
}

func newFixture() *fixture { return &fixture{snap: snapshot{now: testNow}} }

func TestTopologyUsesServiceLatencyVerdict(t *testing.T) {
	seconds := 8.1
	for _, tt := range []struct{ state, code, verdict, reason, tone string }{
		{"unknown", "slow_p99_unconfirmed", statusUnknown, "slow_p99_unconfirmed", "neutral"},
		{"degraded", "slow_p99", statusWarn, "latency_p99", "warn"},
		{"degraded", "downstream_down", statusWarn, "downstream_down", "neutral"},
	} {
		t.Run(tt.code, func(t *testing.T) {
			s := telemetry.ServiceState{Name: "gateway", Status: tt.state, ReasonCode: tt.code, P99Seconds: &seconds}
			if tt.code == "downstream_down" {
				s.DownDependencies = []string{"storage"}
			}
			got, r := serviceStatus(s)
			if got != tt.verdict || r == nil || r.Code != tt.reason {
				t.Fatalf("serviceStatus = %s, %+v", got, r)
			}
			node := &gnode{row: &nodeRow{Kind: "service", Name: s.Name}}
			items := summary(&graph{}, node, statusData{services: []telemetry.ServiceState{s}})
			if len(items) != 3 || items[2].Tone != tt.tone || items[2].Value != s.P99Seconds {
				t.Fatalf("raw P99 or tone changed: %+v", items)
			}
		})
	}
}

func TestServiceStatusDistinguishesTrafficUnknown(t *testing.T) {
	for _, tt := range []struct{ input, want string }{
		{"no_recent_samples", "traffic_unknown"},
		{"no_inbound_requests", "traffic_unknown"},
		{"no_requests", "no_traffic"},
	} {
		t.Run(tt.input, func(t *testing.T) {
			status, reason := serviceStatus(telemetry.ServiceState{Status: "idle", ReasonCode: tt.input})
			if status != statusIdle || reason == nil || reason.Code != tt.want || len(reason.Params) != 0 {
				t.Fatalf("serviceStatus = %s, %+v; want idle, %s", status, reason, tt.want)
			}
		})
	}
}

func TestFoldInterfacesAndUndirectedConnects(t *testing.T) {
	f := newFixture()
	f.node(1, "network_device", "sw1", 0)
	f.node(2, "interface", "Gi0/1", 1)
	f.node(3, "host", "h1", 0)
	f.edge(10, 2, 1, "belongs_to", nil, 0)
	f.edge(11, 2, 3, "connects", map[string]any{"via": "fdb"}, 0)
	f.edge(12, 3, 1, "connects", map[string]any{"via": "lldp", "from_port": "eth0", "to_port": "Gi0/1"}, 0)

	g := build(f.snap, staleAfter, true, false)
	if len(g.order) != 2 || len(g.edges) != 1 {
		t.Fatalf("nodes %v, edges %d: want the interface folded and one link", g.order, len(g.edges))
	}
	e := g.edges[0]
	if e.From != 1 || e.To != 3 || e.FromPort != "Gi0/1" || e.ToPort != "eth0" || !reflect.DeepEqual(e.IDs, []int64{11, 12}) {
		t.Fatalf("edge %+v", e)
	}

	g = build(f.snap, staleAfter, false, false)
	if len(g.order) != 3 || len(g.edges) != 3 {
		t.Fatalf("unfolded: nodes %v, edges %d", g.order, len(g.edges))
	}
}

func TestFoldContainerCallEndpoints(t *testing.T) {
	const host, container, kafka, postgres, accounting, other = 1, 109, 136, 140, 200, 201
	for _, tc := range []struct {
		name, via string
		otherAge  time.Duration
		show      bool
		want      int64
	}{
		{name: "one service", want: accounting},
		{name: "two services", via: "declared", want: host},
		{name: "stale second placement", via: "trace", otherAge: time.Hour, want: accounting},
		{name: "listener is not placement", via: "listen", want: accounting},
		{name: "visible container", show: true, want: container},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			f.node(host, "host", "hadoop101", 0)
			f.node(container, "container", "accounting", host)
			f.node(kafka, "middleware", "kafka", host)
			f.node(postgres, "middleware", "postgresql", host)
			f.node(accounting, "service", "accounting", 0)
			f.node(other, "service", "other", 0)
			f.edge(1, accounting, container, relationRunsOn, map[string]any{"via": "container_name"}, 0)
			f.edge(2, accounting, container, relationRunsOn, map[string]any{"via": "otel"}, 0)
			f.edge(3, container, kafka, relationTalksTo, map[string]any{"via": "tcp", "from_port": "accounting"}, 0)
			f.edge(4, kafka, container, relationCalls, nil, 0)
			f.edge(5, container, postgres, relationDependsOn, nil, 0)
			if tc.via != "" {
				f.edge(6, other, container, relationRunsOn, map[string]any{"via": tc.via}, tc.otherAge)
			}
			g := build(f.snap, staleAfter, true, tc.show)
			placement := int64(host)
			if tc.show {
				placement = container
			}
			got := map[string][2]int64{}
			for _, e := range g.edges {
				got[e.ID] = [2]int64{e.From, e.To}
			}
			for id, endpoints := range map[string][2]int64{
				"e1": {accounting, placement}, "e3": {tc.want, kafka},
				"e4": {kafka, tc.want}, "e5": {tc.want, postgres},
			} {
				if got[id] != endpoints {
					t.Errorf("%s endpoints = %v, want %v", id, got[id], endpoints)
				}
			}
		})
	}
}

func TestStaleness(t *testing.T) {
	f := newFixture()
	f.node(1, "service", "a", 0)
	f.node(2, "service", "b", 0)
	f.snap.nodes[1].Sources[0].LastSeen = testNow.Add(-time.Hour)
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: 3, Kind: "host", Name: "manual", Manual: true, Attrs: map[string]any{}})
	f.edge(10, 1, 2, "calls", nil, time.Hour)
	g := build(f.snap, staleAfter, true, false)
	if g.nodes[1].stale || !g.nodes[2].stale || g.nodes[3].stale || !g.edges[0].Stale {
		t.Fatalf("stale: a=%v b=%v manual=%v edge=%v", g.nodes[1].stale, g.nodes[2].stale, g.nodes[3].stale, g.edges[0].Stale)
	}
}

func TestImpact(t *testing.T) {
	f := newFixture()
	f.node(1, "middleware", "mysql", 0)
	f.node(2, "host", "db-host", 0)
	f.node(3, "service", "order-api", 0)
	f.node(4, "service", "web", 0)
	f.node(5, "application", "shop", 0)
	f.node(6, "network_device", "sw1", 0)
	f.node(7, "network_device", "sw2", 0)
	f.node(8, "host", "h2", 0)
	f.node(9, "service", "s2", 0)
	f.edge(20, 1, 2, "runs_on", nil, 0)
	f.edge(21, 3, 1, "depends_on", nil, 0)
	f.edge(22, 4, 3, "calls", nil, time.Hour) // stale
	f.edge(23, 3, 5, "belongs_to", nil, 0)
	f.edge(24, 4, 5, "belongs_to", nil, 0)
	f.edge(25, 6, 2, "connects", nil, 0)
	f.edge(26, 2, 7, "connects", nil, 0)
	f.edge(27, 6, 8, "connects", nil, 0)
	f.edge(28, 9, 8, "runs_on", nil, 0)
	f.edge(29, 9, 2, "runs_on", nil, 0) // s2 has a second instance on db-host
	g := build(f.snap, staleAfter, true, false)

	type got struct {
		hops             int
		via              string
		stale, redundant bool
	}
	collect := func(start int64) map[string]got {
		out := map[string]got{}
		for _, item := range g.impact(start) {
			out[g.nodes[item.id].row.Name] = got{item.hops, item.via, item.stale, item.redundant}
		}
		return out
	}
	want := map[string]got{
		"order-api": {1, "depends_on", false, false},
		"shop":      {2, "belongs_to", false, false},
	}
	if g := collect(1); !reflect.DeepEqual(g, want) {
		t.Fatalf("mysql: %+v", g)
	}
	if g := collect(2); g["mysql"].hops != 1 || g["order-api"].hops != 2 || !g["s2"].redundant || len(g) != 4 {
		t.Fatalf("db-host: %+v", g)
	}
	want = map[string]got{
		"db-host": {1, "connects", false, true},
		"h2":      {1, "connects", false, false},
		"s2":      {2, "runs_on", false, true},
	}
	if g := collect(6); !reflect.DeepEqual(g, want) {
		t.Fatalf("sw1: %+v", g)
	}

	// A second instance that has not been seen for a while is no safety net.
	f = newFixture()
	f.node(1, "host", "h1", 0)
	f.node(2, "host", "h2", 0)
	f.node(3, "service", "s", 0)
	f.edge(10, 3, 1, "runs_on", nil, 0)
	f.edge(11, 3, 2, "runs_on", nil, time.Hour)
	g = build(f.snap, staleAfter, true, false)
	if got := collect(1); got["s"].redundant {
		t.Fatalf("a stale second runs_on made s redundant: %+v", got)
	}
}

func TestViews(t *testing.T) {
	f := newFixture()
	f.node(1, "application", "shop", 0)
	f.node(2, "service", "web", 0)
	f.node(3, "middleware", "redis", 0)
	f.node(4, "host", "h1", 0)
	f.node(5, "network_device", "sw1", 0)
	f.node(6, "host", "h-other", 0)
	f.node(7, "service", "other", 0)
	f.edge(10, 2, 1, "belongs_to", nil, 0)
	f.edge(11, 2, 3, "depends_on", nil, 0)
	f.edge(12, 3, 4, "runs_on", nil, 0)
	f.edge(13, 5, 4, "connects", nil, 0)
	f.edge(14, 5, 6, "connects", nil, 0)
	f.edge(15, 7, 6, "runs_on", nil, 0)
	f.snap.nodes[5].Attrs["discovered"] = true
	g := build(f.snap, staleAfter, true, false)
	ids := func(k keepSet) []int64 {
		var out []int64
		for _, id := range g.order {
			if k[id] {
				out = append(out, id)
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		got  keepSet
		want []int64
	}{
		"kinds":     {g.byKinds(map[string]bool{"service": true}), []int64{2, 7}},
		"app":       {g.application(1), []int64{1, 2, 3, 4, 5}},
		"focus":     {g.around(4, 1), []int64{3, 4, 5}},
		"managed":   {g.managedOnly(), []int64{1, 2, 3, 4, 5, 7}},
		"incident":  {g.incidentView(g.matchIncident("", map[string]string{"instance": "redis:6379"}, nil)), []int64{1, 2, 3, 4, 5}},
		"no-match":  {g.incidentView(g.matchIncident("nothing", nil, nil)), nil},
		"intersect": {intersect(g.application(1), g.byKinds(map[string]bool{"host": true})), []int64{4}},
	} {
		if got := ids(c.got); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// TestKubeNodeStatus: NotReady is a warning on a machine only a cluster knows, and a hint beside
// the Edge's own verdict on a machine running an Edge.
func TestKubeNodeStatus(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "kube-only", 0)
	f.node(2, "host", "edge-host", 0)
	f.node(3, "host", "ready", 0)
	f.snap.nodes[0].Attrs = map[string]any{"kube_ready": false}
	f.snap.nodes[1].Attrs = map[string]any{"kube_ready": false, "device_id": float64(7)}
	f.snap.nodes[2].Attrs = map[string]any{"kube_ready": true}
	for i := range f.snap.nodes {
		f.snap.nodes[i].Sources = []sourceSeen{{Source: "kube", LastSeen: testNow}}
	}
	g := build(f.snap, staleAfter, true, false)
	g.judge(statusData{devices: map[int64]devices.Device{7: {ID: 7, Health: "ok"}}})

	if n := g.nodes[1]; n.status != statusWarn || n.reason == nil || n.reason.Code != "node_not_ready" || n.hints != nil {
		t.Errorf("kube-only: %s %+v %+v", n.status, n.reason, n.hints)
	}
	if n := g.nodes[2]; n.status != statusOK || n.reason != nil || len(n.hints) != 1 || n.hints[0].Code != "node_not_ready" {
		t.Errorf("edge host: %s %+v %+v", n.status, n.reason, n.hints)
	}
	if n := g.nodes[3]; n.status != statusOK || n.reason != nil || n.hints != nil {
		t.Errorf("ready: %s %+v %+v", n.status, n.reason, n.hints)
	}

	// A cluster that stopped reporting the Edge host leaves no hint behind.
	f.snap.nodes[1].Sources[0].LastSeen = testNow.Add(-time.Hour)
	g = build(f.snap, staleAfter, true, false)
	g.judge(statusData{devices: map[int64]devices.Device{7: {ID: 7, Health: "ok"}}})
	if n := g.nodes[2]; n.hints != nil {
		t.Errorf("stale kube hint: %+v", n.hints)
	}
}
