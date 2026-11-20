package topology

import (
	"testing"

	"picus/internal/topology/discover"
)

// joinFixture: host 1 (10.0.0.1, and the VIP 10.0.0.100) runs HAProxy on 3307 and 6380 and Valkey
// on 6379; service 10 calls Redis at the VIP's 6380 and at 10.0.0.1:6379.
func joinFixture() *fixture {
	f := newFixture()
	f.node(1, "host", "h1", 0)
	f.snap.nodes[0].Attrs["listeners"] = []any{
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(3307), "role": "middleware", "subtype": "haproxy"},
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(6380), "role": "middleware", "subtype": "haproxy"},
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(6379), "role": "middleware", "subtype": "valkey"},
	}
	f.snap.aliases = []aliasRow{{NodeID: 1, Type: "ip", Value: "10.0.0.1"}, {NodeID: 1, Type: "ip", Value: "10.0.0.100"}}
	f.node(2, "middleware", "haproxy@h1:3307", 1)
	f.snap.nodes[1].Key = "tcp/3307"
	f.snap.nodes[1].Attrs = map[string]any{discover.AttrSubtype: "haproxy", discover.AttrListenPorts: []any{float64(3307), float64(6380)}}
	f.node(3, "middleware", "valkey@h1:6379", 1)
	f.snap.nodes[2].Key = "tcp/6379"
	f.snap.nodes[2].Attrs = map[string]any{discover.AttrSubtype: "valkey", discover.AttrListenPorts: []any{float64(6379)}}
	traced := func(id int64, name, address string, port int) {
		f.snap.nodes = append(f.snap.nodes, nodeRow{ID: id, Kind: "middleware", Name: name, Key: "prod/" + name,
			Attrs: map[string]any{discover.AttrSubtype: "redis", discover.AttrPeerUnaddressed: false,
				discover.AttrPeerEndpoints: []any{map[string]any{"address": address, "port": float64(port)}}},
			Sources: []sourceSeen{{Source: "traces", LastSeen: testNow}}})
	}
	traced(4, "10.0.0.100", "10.0.0.100", 6380)
	traced(5, "10.0.0.1", "10.0.0.1", 6379)
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: 10, Kind: "service", Name: "ruoyi", Attrs: map[string]any{},
		Sources: []sourceSeen{{Source: "traces", LastSeen: testNow}}})
	f.edge(20, 10, 4, "depends_on", map[string]any{"via": "trace"}, 0)
	f.edge(21, 10, 5, "depends_on", map[string]any{"via": "trace"}, 0)
	return f
}

func TestTraceJoins(t *testing.T) {
	joins := traceJoins(joinFixture().snap, staleAfter)
	if j := joins[4]; j.into != 2 || !j.proxy {
		t.Errorf("redis through the VIP's 6380: %+v, want HAProxy as a proxy", j)
	}
	if j := joins[5]; j.into != 3 || j.proxy {
		t.Errorf("redis at 6379: %+v, want the Valkey instance itself", j)
	}

	// Two instances of the family on the port: no telling which.
	f := joinFixture()
	f.node(6, "middleware", "redis@h1:6379", 1)
	f.snap.nodes[len(f.snap.nodes)-1].Key = "tcp/6379/c1"
	f.snap.nodes[len(f.snap.nodes)-1].Attrs = map[string]any{discover.AttrSubtype: "redis", discover.AttrListenPorts: []any{float64(6379)}}
	f.snap.nodes[0].Attrs["listeners"] = append(f.snap.nodes[0].Attrs["listeners"].([]any),
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(6379), "role": "middleware", "subtype": "redis"})
	if j, ok := traceJoins(f.snap, staleAfter)[5]; ok {
		t.Errorf("joined to one of two candidates: %+v", j)
	}

	// An address no host holds stays the traced peer.
	f = joinFixture()
	f.snap.aliases = f.snap.aliases[:1]
	if j, ok := traceJoins(f.snap, staleAfter)[4]; ok {
		t.Errorf("joined through an address no host holds: %+v", j)
	}
}

// On the graph, a joined peer is the instance: its calls end there, through a proxy marked so.
func TestBuildFoldsJoinedPeers(t *testing.T) {
	g := build(joinFixture().snap, staleAfter, true, true)
	if g.nodes[4] != nil || g.nodes[5] != nil {
		t.Fatal("joined traced peers still on the graph")
	}
	byTo := map[int64]*gedge{}
	for _, e := range g.edges {
		if e.From == 10 {
			byTo[e.To] = e
		}
	}
	if e := byTo[2]; e == nil || e.Relation != relationDependsOn || e.Sources[0].Via != "proxy" {
		t.Errorf("ruoyi -> haproxy = %+v, want depends_on via proxy", e)
	}
	if e := byTo[3]; e == nil || e.Sources[0].Via != "trace" {
		t.Errorf("ruoyi -> valkey = %+v, want depends_on via trace", e)
	}
	if got := g.impact(3); len(got) != 1 || got[0].id != 10 {
		t.Errorf("impact of valkey = %+v, want ruoyi", got)
	}
}
