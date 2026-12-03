package topology

import (
	"context"
	"encoding/json"
	"testing"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

// One round: the replica's connection to the primary becomes an instance link, and the links do
// not make the host observations forget what they found.
func TestRoundLinksInstancesAcrossEdges(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 1, Name: "db-a", Status: "online"}, {ID: 2, Name: "db-b", Status: "online"}}
	e.devices.list[0].Facts.Interfaces = []edgeproto.Interface{{Name: "eth0", MAC: "52:54:00:00:00:01", Addrs: []string{"10.0.0.1/24"}, Up: true}}
	e.devices.list[1].Facts.Interfaces = []edgeproto.Interface{{Name: "eth0", MAC: "52:54:00:00:00:02", Addrs: []string{"10.0.0.2/24"}, Up: true}}
	e.devices.call = func(_ context.Context, id int64, _ string, _ any) (json.RawMessage, error) {
		seen := edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 10, Process: "mysqld"},
				{Protocol: "tcp", Address: "0.0.0.0", Port: 9104, PID: 11, Process: "mysqld_exporter"}},
			Connections: []edgeproto.Connection{}, ARP: []edgeproto.ARPEntry{}, LLDP: []edgeproto.LLDPNeighbor{},
		}
		if id == 2 {
			seen.Connections = []edgeproto.Connection{{RemoteAddr: "10.0.0.1", RemotePort: 3306, PID: 10, Process: "mysqld", Count: 1}}
		}
		return json.Marshal(seen)
	}
	for range 2 {
		e.mod.round(context.Background(), true, false, false)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges x JOIN topology_nodes a ON a.id = x.from_id JOIN topology_nodes b ON b.id = x.to_id
		WHERE x.relation = 'talks_to' AND a.name = 'mysql@db-b:3306' AND b.name = 'mysql@db-a:3306' AND x.last_traffic_at IS NOT NULL`); n != 1 {
		rows, _ := e.pool.Query(context.Background(), `SELECT a.name || ' -' || x.relation || '-> ' || b.name FROM topology_edges x JOIN topology_nodes a ON a.id = x.from_id JOIN topology_nodes b ON b.id = x.to_id`)
		var all []string
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			all = append(all, s)
		}
		rows.Close()
		t.Fatalf("replica -> primary links = %d, want 1: %v", n, all)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'middleware'`); n != 2 {
		t.Fatalf("middleware nodes = %d, want both instances kept", n)
	}
	var g presenceGraph
	if code := e.do("GET", "/api/v1/topology/graph?containers=1", "viewer", nil, &g); code != 200 {
		t.Fatalf("graph: %d", code)
	}
	online := 0
	for _, edge := range g.Edges {
		if edge.Presence.State == presenceOnline {
			online++
		}
	}
	if online == 0 {
		t.Fatalf("no online edge in %+v", g.Edges)
	}
}

func TestStoredCandidateDoesNotOverwriteTrafficEvidence(t *testing.T) {
	e := setup(t)
	nodes := []discover.Node{svcNode("service", "service"), {Ref: "blue", Kind: discover.KindWorkload, Key: "blue", Name: "blue"}}
	candidate := edge("service", "blue", discover.TalksTo)
	candidate.Detail = map[string]any{discover.EdgeCandidate: true, "count": 0}
	e.apply(obs(discover.SourceEdge, nodes, candidate))
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE last_traffic_at IS NULL AND detail->>'candidate' = 'true'`); n != 1 {
		t.Fatalf("stored candidates without traffic = %d, want 1", n)
	}
	actual := edge("service", "blue", discover.TalksTo)
	actual.Traffic, actual.Detail = true, map[string]any{"via": "tcp", "count": 2}
	e.apply(obs(discover.SourceEdge, nodes, actual))
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '1 hour'`)
	e.apply(obs(discover.SourceEdge, nodes, candidate))
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE last_traffic_at IS NOT NULL AND NOT (detail ? 'candidate')
		AND detail->>'count' = '2' AND last_seen_at < now() - interval '59 minutes'`); n != 1 {
		t.Fatalf("stored observed edge after a candidate sighting = %d, want 1", n)
	}
}

func TestEdgeLLDPBackfillsDiscoveredNeighborDescription(t *testing.T) {
	e := setup(t)
	host := discover.ManagedHost{DeviceID: 1, Name: "reporter"}
	const mac = "00:e0:fc:00:02:00"
	const description = "Huawei Versatile Routing Platform Software"
	seen := edgeproto.HostObservation{LLDP: []edgeproto.LLDPNeighbor{{
		LocalInterface: "eth0", ChassisID: mac, ChassisIDType: "mac", SystemName: "neighbor",
	}}}

	e.apply(discover.FromHost(host, seen, nil))
	id := e.aliasNode("mac", mac)
	before := e.node(id)
	if !before.Discovered || before.Kind != string(discover.KindNetworkDevice) ||
		e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1 AND attrs ? 'description'`, id) != 0 {
		t.Fatalf("expected a discovered neighbor without a description, got %+v", before)
	}

	seen.LLDP[0].SystemDescription = description
	e.apply(discover.FromHost(host, seen, nil))
	const withDescription = `SELECT count(*) FROM topology_nodes WHERE id = $1
		AND attrs->>'description' = $2 AND attrs->>'snmp_profile' = 'huawei'`
	if e.count(withDescription, id, description) != 1 {
		t.Fatal("the existing neighbor is missing its LLDP description or profile")
	}

	seen.LLDP[0].SystemDescription = "Linux neighbor 5.15.0-91-generic"
	seen.LLDP[0].SystemName = "renamed-neighbor"
	e.apply(discover.FromHost(host, seen, nil))
	if got := e.node(e.aliasNode("mac", mac)); got != before {
		t.Errorf("weak LLDP observation changed the node from %+v to %+v", before, got)
	}
	if e.count(withDescription, id, description) != 1 {
		t.Error("the weak LLDP observation overwrote the stored description or profile")
	}
}

func TestRunEdgesRefreshesNamePlacementAndRemovesLegacyDaemons(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.devices.list = []devices.Device{{ID: 1, Name: "host-a", Status: "online"}}
	e.devices.call = func(context.Context, int64, string, any) (json.RawMessage, error) {
		return json.Marshal(edgeproto.HostObservation{
			Containers: []edgeproto.Container{{ID: "image-ct", Name: "image-provider", State: "exited"}},
			Listeners: []edgeproto.Listener{
				{Protocol: "tcp", Port: 2375, Process: "dockerd", Service: &edgeproto.ServiceIdentity{Name: "dockerd"}},
			},
		})
	}

	svc := svcNode("image", "image-provider")
	e.apply(obs(discover.SourceTraces, []discover.Node{svc}))
	daemon := svcNode("daemon", "dockerd")
	application := svcNode("app", "web")
	host := managed("host", 1, "host-a")
	daemonPlacement := edge("daemon", "host", discover.RunsOn)
	daemonPlacement.Detail = map[string]any{"via": "otel", "process": "dockerd"}
	appPlacement := edge("app", "host", discover.RunsOn)
	appPlacement.Detail = map[string]any{"via": "otel", "process": "web"}
	acknowledged := svcNode("ack", "k3s-agent")
	manualFrom, manualTo := svcNode("from", "kubelite"), svcNode("to", "sshd")
	placement := func(ref, process string) discover.Edge {
		e := edge(ref, "host", discover.RunsOn)
		e.Detail = map[string]any{"via": "otel", "process": process}
		return e
	}
	legacy := e.apply(obs(discover.SourceEdge, []discover.Node{daemon, application, host, acknowledged, manualFrom, manualTo},
		daemonPlacement, appPlacement, placement("ack", "k3s-agent"), placement("from", "kubelite"), placement("to", "sshd")))
	ackID := legacy.ids["ack"]
	e.exec(`INSERT INTO topology_offline_acks (object, node_id) VALUES ($1, $2)`, nodeObject(ackID), ackID)
	e.exec(`INSERT INTO topology_edges (from_id, to_id, relation, source) VALUES
		($1, $3, 'calls', 'manual'), ($3, $2, 'calls', 'manual')`, legacy.ids["from"], legacy.ids["to"], legacy.ids["app"])

	e.mod.runEdges(ctx)
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE source = 'edge' AND detail->>'reporter' = 'placement'
		AND relation = 'runs_on' AND detail->>'via' IN ('container_name', 'container')`); n != 2 {
		t.Fatalf("fallback edges = %d, want the container and host", n)
	}
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '1 day' WHERE detail->>'reporter' = 'placement'`)
	e.mod.runEdges(ctx)
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE detail->>'reporter' = 'placement'
		AND last_seen_at > now() - interval '1 minute'`); n != 2 {
		t.Fatalf("refreshed fallback edges = %d, want 2", n)
	}
	offline := managed("offline", 2, "host-b")
	duplicate := discover.Node{Ref: "duplicate", Kind: discover.KindContainer, Key: "image-ct", Owner: offline.Ref,
		Name: "offline-image", Attrs: map[string]any{discover.AttrNetworks: []map[string]any{
			{"aliases": []string{"image-provider"}},
		}}}
	e.apply(obs(discover.SourceEdge, []discover.Node{offline, duplicate}))
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '1 day' WHERE detail->>'reporter' = 'placement'`)
	e.mod.runEdges(ctx)
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE detail->>'reporter' = 'placement'
		AND last_seen_at < now() - interval '23 hours'`); n != 2 {
		t.Fatalf("offline duplicate should block refresh and leave the old edges to age, got %d aged edges", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id IN ($1, $2, $3)`, ackID, legacy.ids["from"], legacy.ids["to"]); n != 3 {
		t.Fatalf("protected services = %d, want the acknowledged service and both manual endpoints", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, legacy.ids["daemon"]); n != 0 {
		t.Fatal("legacy infrastructure service is still present")
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, legacy.ids["app"]); n != 1 {
		t.Fatal("application service was removed with the infrastructure service")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE actor = 'system' AND action = 'topology.node.delete'
		AND target = 'topology_node/' || $1::bigint || ' service dockerd'`, legacy.ids["daemon"]); n != 1 {
		t.Fatalf("legacy cleanup audits = %d, want exactly one", n)
	}
}
