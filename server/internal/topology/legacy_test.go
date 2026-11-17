package topology

import (
	"context"
	"testing"

	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

// Instances written before instances were grouped by process are taken care of once the host's
// listeners are read in full: a host port joins the host instance that owns it (not a container's
// instance with the same inside port), and what today's rules no longer call that middleware is
// removed. A port of a program that still runs as that middleware stays for a person: nothing tells
// an extra port of it from an independent instance that stopped. Each change is audited.
func TestLegacyInstancesAfterUpgrade(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	const cid = "c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00c0ffee00"
	nginx := func(port uint16, address string) edgeproto.Listener {
		return edgeproto.Listener{Protocol: "tcp", Address: address, Port: port, PID: 1, Process: "nginx"}
	}
	zk := func(port uint16) edgeproto.Listener {
		return edgeproto.Listener{Protocol: "tcp", Address: "::", Port: port, PID: 2, Process: "org.apache.zookeeper.server.quorum.QuorumPeerMain"}
	}
	observe := func() {
		t.Helper()
		e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 9, Name: "web-01"}, edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{
				nginx(80, "0.0.0.0"), nginx(8081, "127.0.0.1"), zk(2181), zk(3888),
				// A container's own nginx on the same port, not published: an instance keyed by the container.
				{Protocol: "tcp", Address: "0.0.0.0", Port: 8081, PID: 3, Process: "nginx", Container: cid},
				{Protocol: "tcp", Address: "::", Port: 9308, PID: 4, Process: "kafka_exporter"},
			},
			Containers: []edgeproto.Container{{ID: cid, Name: "images", Image: "nginx:1.27", State: "running", Ports: []edgeproto.ContainerPort{}},
				{ID: "dd" + cid[2:], Name: "flags-ui", Image: "flags-ui:2.0", State: "running", Ports: []edgeproto.ContainerPort{}}},
		}, nil))
	}
	observe()
	host := e.keyNode("device:9")
	legacy := func(key, subtype, process string, port int, container string) int64 {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, attrs, owner_id, created_at)
			VALUES ('middleware', $1, $1, jsonb_build_object('subtype', $2::text, 'address', '[::]:1'), $3, now() - interval '2 days') RETURNING id`,
			key, subtype, host).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at) VALUES ($1, 'edge', false, now() - interval '1 hour')`, id)
		detail := map[string]any{"via": "listen", "port": port, "process": process}
		if container != "" {
			detail["container"] = container
		}
		e.exec(`INSERT INTO topology_edges (from_id, to_id, relation, source, detail, last_seen_at) VALUES ($1, $2, 'runs_on', 'edge', $3, now() - interval '1 hour')`, id, host, detail)
		return id
	}
	hostPort := legacy("tcp/8081", "nginx", "nginx", 8081, "")
	election := legacy("tcp/2888", "zookeeper", "org.apache.zookeeper.server.quorum.QuorumPeerMain", 2888, "")
	ui := legacy("tcp/4000/dd"+cid[2:], "rabbitmq", "beam.smp", 4000, "dd"+cid[2:])
	exporter := legacy("tcp/9308", "kafka", "kafka_exporter", 9308, "")

	observe()
	if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, election) != 1 {
		t.Error("a port of a program still running as that middleware stays for a person to confirm")
	}
	for name, id := range map[string]int64{"host port": hostPort, "web ui": ui, "exporter": exporter} {
		if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, id) != 0 {
			t.Errorf("%s node %d is still there", name, id)
		}
	}
	var into int64
	if err := e.pool.QueryRow(ctx, `SELECT (detail->>'into')::bigint FROM audit_log WHERE action = 'topology.supersede' AND target = 'topology_node/' || $1::bigint`, hostPort).Scan(&into); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := e.pool.QueryRow(ctx, `SELECT key FROM topology_nodes WHERE id = $1`, into).Scan(&key); err != nil || key != "tcp/80" {
		t.Fatalf("the host port joined %q (%v), want the host's nginx", key, err)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.supersede'`); n != 1 {
		t.Errorf("supersede audits %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.reclassified'`); n != 2 {
		t.Errorf("reclassified audits %d, want 2", n)
	}
}
