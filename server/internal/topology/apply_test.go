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
	walked := func(ref, name, address string, aliases ...discover.Alias) discover.Node {
		n := snmpDevice(ref, name, aliases...)
		n.Attrs = map[string]any{discover.AttrAddress: address}
		return n
	}
	var notes []discover.Note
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
				obs(discover.SourceSNMP, []discover.Node{snmpDevice("a", "ubuntu", host("ubuntu"), mac("cc:00:00:00:00:01"))}),
				obs(discover.SourceSNMP, []discover.Node{snmpDevice("b", "ubuntu", host("ubuntu"), mac("cc:00:00:00:00:02"))}),
			},
			check: func(t *testing.T) {
				if got := e.count(machines); got != 2 {
					t.Fatalf("machines %d, want 2", got)
				}
				if e.aliasNode("hostname", "ubuntu") != e.aliasNode("mac", "cc:00:00:00:00:02") {
					t.Fatal("the host name did not move to the latest machine")
				}
			},
		},
		{
			name: "a shared IP between machines with MACs moves; an IP-only placeholder joins",
			obs: []discover.Observation{
				obs(discover.SourceSNMP, []discover.Node{snmpDevice("a", "a", ip("10.0.0.9"), mac("dd:00:00:00:00:01"))}),
				obs(discover.SourceSNMP, []discover.Node{snmpDevice("b", "b", ip("10.0.0.9"), mac("dd:00:00:00:00:02"))}),
				obs(discover.SourceEdge, []discover.Node{weakHost("p", ip("10.0.0.20"))}),
				obs(discover.SourceDevices, []discover.Node{managed("c", 7, "c", ip("10.0.0.20"), mac("dd:00:00:00:00:03"))}),
			},
			check: func(t *testing.T) {
				if got := e.count(machines); got != 3 {
					t.Fatalf("machines %d, want 3", got)
				}
				if e.aliasNode("ip", "10.0.0.9") != e.aliasNode("mac", "dd:00:00:00:00:02") {
					t.Fatal("10.0.0.9 did not move to the latest machine")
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
				obs(discover.SourceDevices, []discover.Node{managed("h", 14, "edge-box", mac("44:00:00:00:00:01"), mac("55:00:00:00:00:01"))}),
			},
			check: func(t *testing.T) {
				n := e.node(e.aliasNode("mac", "55:00:00:00:00:01"))
				if got := e.count(machines); got != 1 || n.Key != "device:14" || n.Name != "edge-box" {
					t.Fatalf("machines %d, node %+v", got, n)
				}
			},
		},
		{
			name: "a weak sighting never merges two stored machines",
			obs: []discover.Observation{
				obs(discover.SourceDevices, []discover.Node{managed("a", 15, "a", mac("66:00:00:00:00:01"))}),
				obs(discover.SourceSNMP, []discover.Node{snmpDevice("s", "sw", mac("66:00:00:00:00:02"))}),
				obs(discover.SourceEdge, []discover.Node{weakHost("w", mac("66:00:00:00:00:01"), mac("66:00:00:00:00:02"))}),
			},
			check: func(t *testing.T) {
				if got := e.count(machines); got != 2 {
					t.Fatalf("machines %d, want 2", got)
				}
			},
		},
		{
			name: "two managed machines reporting one MAC stay apart and the MAC stays with the first",
			obs: []discover.Observation{
				obs(discover.SourceDevices, []discover.Node{managed("a", 20, "a", mac("77:00:00:00:00:01"))}),
				obs(discover.SourceDevices, []discover.Node{managed("b", 21, "b", mac("77:00:00:00:00:01"))}),
			},
			check: func(t *testing.T) {
				if got, n := e.count(machines), e.node(e.aliasNode("mac", "77:00:00:00:00:01")); got != 2 || n.Key != "device:20" {
					t.Fatalf("machines %d, MAC on %s, want 2 and device:20", got, n.Key)
				}
				if len(notes) != 1 || notes[0].Code != "identity_conflict" || notes[0].Params["node"] != "b" || notes[0].Params["kept"] != "a" {
					t.Fatalf("notes %+v", notes)
				}
			},
		},
		{
			name: "two directly walked devices at different addresses sharing a MAC are not merged",
			obs: []discover.Observation{
				obs(discover.SourceSNMP, []discover.Node{walked("s", "sw1", "10.5.0.1:161", mac("88:00:00:00:00:01"))}),
				obs(discover.SourceSNMP, []discover.Node{walked("s", "sw2", "10.5.0.2:161", mac("88:00:00:00:00:01"))}),
			},
			check: func(t *testing.T) {
				if got := e.count(machines); got != 2 || len(notes) != 1 {
					t.Fatalf("machines %d, notes %+v, want 2 and one note", got, notes)
				}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e.exec(`DELETE FROM topology_nodes`)
			notes = nil
			for _, o := range c.obs {
				notes = append(notes, e.apply(o).notes...)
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

// TestPruneForgetsOnlyOldAutomaticData: discovered machines nobody has seen for a week and
// automatic edges that old go; managed and manual ones, and anything recent, stay.
func TestPruneForgetsOnlyOldAutomaticData(t *testing.T) {
	e := setup(t)
	e.apply(obs(discover.SourceEdge, []discover.Node{managed("r", 30, "reporter", mac("99:00:00:00:00:01")),
		weakHost("a", ip("10.8.0.1")), weakHost("b", ip("10.8.0.2")), weakHost("c", ip("10.8.0.3"))},
		edge("r", "a", discover.Connects), edge("r", "b", discover.Connects), edge("r", "c", discover.Connects)))
	e.exec(`INSERT INTO topology_nodes (kind, key, name, manual) VALUES ('host', 'manual:1', 'manual', true)`)
	e.exec(`INSERT INTO topology_edges (from_id, to_id, relation, source) SELECT m.id, r.id, 'depends_on', 'manual'
	        FROM topology_nodes m, topology_nodes r WHERE m.key = 'manual:1' AND r.key = 'device:30'`)

	a, b := e.aliasNode("ip", "10.8.0.1"), e.aliasNode("ip", "10.8.0.2")
	old := `now() - interval '8 days'`
	e.exec(`UPDATE topology_node_sources SET last_seen_at = `+old+` WHERE node_id IN (SELECT id FROM topology_nodes WHERE key = 'device:30') OR node_id = $1`, a)
	e.exec(`UPDATE topology_edges SET last_seen_at = `+old+` WHERE to_id IN ($1, $2) OR source = 'manual'`, a, b)

	nodes, edges, err := e.mod.store.prune(context.Background(), pruneAfter)
	if err != nil || nodes != 1 || edges != 2 {
		t.Fatalf("pruned %d nodes, %d edges, %v; want 1 and 2", nodes, edges, err)
	}
	if got := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host' AND id = $1`, a); got != 0 {
		t.Error("an unmanaged machine unseen for 8 days is still stored")
	}
	if got := e.count(`SELECT count(*) FROM topology_nodes`); got != 4 {
		t.Errorf("%d nodes left, want the managed, manual and two recent ones", got)
	}
	if got := e.count(`SELECT count(*) FROM topology_edges`); got != 2 {
		t.Errorf("%d edges left, want the recent one and the manual one", got)
	}
}

// TestKubeNodeJoinsEdgeHost applies a cluster after the device list: the Kubernetes node with the
// same host name and IP as a machine running an Edge becomes that machine, the other node is new.
func TestKubeNodeJoinsEdgeHost(t *testing.T) {
	e := setup(t)
	e.apply(obs(discover.SourceDevices, []discover.Node{managed("h", 30, "k8s-worker-1", host("k8s-worker-1"), ip("10.8.0.11"), mac("a8:00:00:00:00:01"))}))
	cluster := discover.Cluster{ID: 1, Name: "prod",
		Nodes: []discover.ClusterNode{
			{Name: "k8s-worker-1", Hostname: "k8s-worker-1", IPs: []string{"10.8.0.11"}, Ready: true},
			{Name: "k8s-worker-2", Hostname: "k8s-worker-2", IPs: []string{"10.8.0.12"}, Ready: true},
		},
		Workloads: []discover.Workload{{Kind: "Deployment", Namespace: "shop", Name: "web", Status: "healthy", Desired: 2, Ready: 2,
			Pods: []string{"web-1", "web-2"}, Nodes: map[string]int{"k8s-worker-1": 1, "k8s-worker-2": 1}}},
	}
	e.apply(discover.FromCluster(cluster, discover.ServiceHints{}))

	edgeHost := e.aliasNode("ip", "10.8.0.11")
	if n := e.node(edgeHost); n.Key != "device:30" || n.Name != "k8s-worker-1" || e.count(machines) != 2 {
		t.Fatalf("node %+v, machines %d, want the Edge host kept and one new host", n, e.count(machines))
	}
	if got := e.count(`SELECT count(*) FROM topology_node_sources WHERE node_id = $1 AND source IN ('devices', 'kube')`, edgeHost); got != 2 {
		t.Fatalf("sources %d, want devices and kube", got)
	}
	if got := e.count(`SELECT count(*) FROM topology_edges e JOIN topology_nodes w ON w.id = e.from_id
		WHERE w.kind = 'workload' AND e.relation = 'runs_on' AND e.to_id = ANY($1)`, []int64{edgeHost, e.aliasNode("ip", "10.8.0.12")}); got != 2 {
		t.Fatalf("workload runs on %d hosts, want 2", got)
	}

	// A week later the cluster is gone: what only it reported is pruned, the Edge host stays.
	e.exec(`UPDATE topology_node_sources SET last_seen_at = now() - interval '8 days' WHERE source = 'kube'`)
	if nodes, _, err := e.mod.store.prune(context.Background(), pruneAfter); err != nil || nodes != 3 {
		t.Fatalf("pruned %d nodes, %v; want the cluster, the workload and the second worker", nodes, err)
	}
	if got := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, edgeHost); got != 1 {
		t.Fatal("the Edge host was pruned")
	}
}
