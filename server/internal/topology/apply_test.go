package topology

import (
	"context"
	"sync"
	"testing"

	"picus/internal/topology/discover"
)

const machines = `SELECT count(*) FROM topology_nodes WHERE kind IN ('host', 'network_device')`

// TestIdentityMerge covers the merge rules: each case applies observations in order and checks
// what is stored.
func TestIdentityMerge(t *testing.T) {
	e := setup(t)
	snmpDevice := func(ref, name string, aliases ...discover.Alias) discover.Node {
		return discover.Node{Ref: ref, Kind: discover.KindNetworkDevice, Name: name, Aliases: aliases}
	}
	cases := []struct {
		name  string
		obs   []discover.Observation
		check func(t *testing.T)
	}{
		{
			name: "same MAC is one machine; a weak sighting neither renames nor re-kinds it",
			obs: []discover.Observation{
				obs(discover.SourceDevices, []discover.Node{managed("h", 1, "web1", mac("aa:00:00:00:00:01"), host("web1"))}),
				obs(discover.SourceSNMP, []discover.Node{{Ref: "n", Kind: discover.KindNetworkDevice, Name: "lldp-name",
					Aliases: []discover.Alias{mac("aa:00:00:00:00:01")}, Weak: true}}),
			},
			check: func(t *testing.T) {
				n := e.node(e.aliasNode("mac", "aa:00:00:00:00:01"))
				if got := e.count(machines); got != 1 || n.Name != "web1" || n.Kind != "host" || n.Key != "device:1" {
					t.Fatalf("machines %d, node %+v", got, n)
				}
			},
		},
		{
			name: "a placeholder known by host name joins the real machine",
			obs: []discover.Observation{
				obs(discover.SourceTraces, []discover.Node{weakHost("p", host("db1"))}),
				obs(discover.SourceDevices, []discover.Node{managed("h", 2, "db1", host("db1"), mac("bb:00:00:00:00:01"))}),
			},
			check: func(t *testing.T) {
				n := e.node(e.aliasNode("hostname", "db1"))
				if got := e.count(machines); got != 1 || n.Key != "device:2" || n.Discovered {
					t.Fatalf("machines %d, node %+v", got, n)
				}
				if got := e.count(`SELECT count(*) FROM topology_node_sources WHERE node_id = $1`, n.ID); got != 2 {
					t.Fatalf("sources %d, want traces and devices", got)
				}
			},
		},
		{
			name: "two machines with MACs and the same host name stay apart; the name moves to the latest",
			obs: []discover.Observation{
				obs(discover.SourceDevices, []discover.Node{managed("a", 3, "ubuntu", host("ubuntu"), mac("cc:00:00:00:00:01"))}),
				obs(discover.SourceDevices, []discover.Node{managed("b", 4, "ubuntu", host("ubuntu"), mac("cc:00:00:00:00:02"))}),
			},
			check: func(t *testing.T) {
				if got := e.count(machines); got != 2 {
					t.Fatalf("machines %d, want 2", got)
				}
				if n := e.node(e.aliasNode("hostname", "ubuntu")); n.Key != "device:4" {
					t.Fatalf("host name on %s, want device:4", n.Key)
				}
			},
		},
		{
			name: "a shared IP between machines with MACs moves; an IP-only placeholder joins",
			obs: []discover.Observation{
				obs(discover.SourceDevices, []discover.Node{managed("a", 5, "a", ip("10.0.0.9"), mac("dd:00:00:00:00:01"))}),
				obs(discover.SourceDevices, []discover.Node{managed("b", 6, "b", ip("10.0.0.9"), mac("dd:00:00:00:00:02"))}),
				obs(discover.SourceEdge, []discover.Node{weakHost("p", ip("10.0.0.20"))}),
				obs(discover.SourceDevices, []discover.Node{managed("c", 7, "c", ip("10.0.0.20"), mac("dd:00:00:00:00:03"))}),
			},
			check: func(t *testing.T) {
				if got := e.count(machines); got != 3 {
					t.Fatalf("machines %d, want 3", got)
				}
				if n := e.node(e.aliasNode("ip", "10.0.0.9")); n.Key != "device:6" {
					t.Fatalf("10.0.0.9 on %s, want device:6", n.Key)
				}
				if n := e.node(e.aliasNode("ip", "10.0.0.20")); n.Key != "device:7" {
					t.Fatalf("10.0.0.20 on %s, want device:7", n.Key)
				}
			},
		},
		{
			name: "an unmanaged machine seen again at its IP with another MAC is still one machine",
			obs: []discover.Observation{
				obs(discover.SourceEdge, []discover.Node{weakHost("p", ip("10.3.3.3"), mac("ee:00:00:00:00:01"))}),
				obs(discover.SourceEdge, []discover.Node{weakHost("p", ip("10.3.3.3"), mac("ee:00:00:00:00:02"))}),
			},
			check: func(t *testing.T) {
				if got := e.count(machines); got != 1 {
					t.Fatalf("machines %d, want 1", got)
				}
			},
		},
		{
			name: "a non-weak observation takes over a discovered machine",
			obs: []discover.Observation{
				obs(discover.SourceEdge, []discover.Node{weakHost("p", ip("10.2.2.2"))}),
				obs(discover.SourceSNMP, []discover.Node{snmpDevice("s", "sw1", ip("10.2.2.2"), mac("22:00:00:00:00:01"))}),
			},
			check: func(t *testing.T) {
				n := e.node(e.aliasNode("ip", "10.2.2.2"))
				if n.Kind != "network_device" || n.Name != "sw1" || n.Discovered || e.count(machines) != 1 {
					t.Fatalf("node %+v", n)
				}
			},
		},
		{
			name: "the machine running an Edge survives a merge even when it is newer",
			obs: []discover.Observation{
				obs(discover.SourceSNMP, []discover.Node{snmpDevice("s", "linux-box", mac("55:00:00:00:00:01"))}),
				obs(discover.SourceDevices, []discover.Node{managed("h", 14, "edge-box", mac("44:00:00:00:00:01"))}),
				obs(discover.SourceEdge, []discover.Node{weakHost("w", mac("44:00:00:00:00:01"), mac("55:00:00:00:00:01"))}),
			},
			check: func(t *testing.T) {
				n := e.node(e.aliasNode("mac", "55:00:00:00:00:01"))
				if got := e.count(machines); got != 1 || n.Key != "device:14" || n.Name != "edge-box" {
					t.Fatalf("machines %d, node %+v", got, n)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e.exec(`DELETE FROM topology_nodes`)
			for _, o := range c.obs {
				e.apply(o)
			}
			c.check(t)
		})
	}
}

// TestMergeMovesEdgesAndOwnedNodes merges two placeholders into one machine: their edges to the
// same peer fold into one keeping the later sighting, and their owned nodes follow, twins becoming one.
func TestMergeMovesEdgesAndOwnedNodes(t *testing.T) {
	e := setup(t)
	reporter := managed("r", 10, "h1", mac("f1:00:00:00:00:01"))
	mw := func(ref, owner, key string) discover.Node {
		return discover.Node{Ref: ref, Kind: discover.KindMiddleware, Owner: owner, Key: key, Name: key}
	}
	e.apply(obs(discover.SourceEdge, []discover.Node{reporter, weakHost("a", ip("10.1.1.1")), mw("m", "a", "tcp/3306")},
		edge("r", "a", discover.Connects), edge("m", "a", discover.RunsOn)))
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '1 hour'`)
	e.apply(obs(discover.SourceEdge, []discover.Node{reporter, weakHost("b", host("pb")), mw("m1", "b", "tcp/3306"), mw("m2", "b", "tcp/6379")},
		edge("r", "b", discover.Connects), edge("m1", "b", discover.RunsOn)))

	e.apply(obs(discover.SourceDevices, []discover.Node{managed("h", 11, "pb", host("pb"), ip("10.1.1.1"), mac("11:00:00:00:00:01"))}))

	merged := e.aliasNode("ip", "10.1.1.1")
	if n := e.node(merged); n.Key != "device:11" || e.count(machines) != 2 {
		t.Fatalf("merged node %+v, machines %d", n, e.count(machines))
	}
	if got := e.count(`SELECT count(*) FROM topology_edges WHERE to_id = $1 AND relation = 'connects'`, merged); got != 1 {
		t.Fatalf("connects edges %d, want 1", got)
	}
	if got := e.count(`SELECT count(*) FROM topology_edges WHERE to_id = $1 AND relation = 'connects' AND last_seen_at > now() - interval '1 minute'`, merged); got != 1 {
		t.Fatal("merged edge did not keep the later sighting")
	}
	if got := e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1`, merged); got != 2 {
		t.Fatalf("owned nodes %d, want 2 (tcp/3306 once, tcp/6379)", got)
	}
	if got := e.count(`SELECT count(*) FROM topology_edges WHERE to_id = $1 AND relation = 'runs_on'`, merged); got != 1 {
		t.Fatalf("runs_on edges %d, want 1", got)
	}
}

// TestConcurrentApplies: two sources seeing the same new machine at once store it once.
func TestConcurrentApplies(t *testing.T) {
	e := setup(t)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		source := discover.SourceEdge
		if i%2 == 0 {
			source = discover.SourceSNMP
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.mod.store.apply(context.Background(), obs(source, []discover.Node{weakHost("p", ip("10.9.9.9"))}))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := e.count(machines); got != 1 {
		t.Fatalf("machines %d, want 1", got)
	}
}
