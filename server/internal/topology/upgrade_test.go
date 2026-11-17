package topology

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

// The devices list only registers a managed host: with its Edge offline and nothing else looking,
// the host is unknown, not online; the freshness window is the source's own, with no global floor.
func TestManagedHostFollowsItsDevice(t *testing.T) {
	e, host, _ := presenceEnv(t)
	e.exec(`INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at) VALUES ($1, 'devices', false, now())`, host)
	if n, _, _ := e.presence(host); n.State != presenceOnline {
		t.Fatalf("online device: %+v", n)
	}
	e.devices.mu.Lock()
	e.devices.list = []devices.Device{{ID: 7, Name: "db-01", Status: "offline"}}
	e.devices.mu.Unlock()
	if n, _, _ := e.presence(host); n.State != presenceUnknown || n.Reason != unknownEdgeOffline {
		t.Fatalf("offline device: %+v", n)
	}
	if w := e.mod.staleAfterFor("edge"); w != 3*time.Minute {
		t.Fatalf("edge window %s, want three runs", w)
	}
}

// Old per-port instances of one process merge into its instance; a one-off command on an
// ephemeral port is no instance; a short-lived ephemeral instance that went away is removed. Each
// change is audited.
func TestUpgradeLeftoverInstances(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.mod.store.interval = time.Minute
	observe := func(ls ...edgeproto.Listener) {
		t.Helper()
		e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "mq-01"}, edgeproto.HostObservation{Listeners: ls}, nil))
	}
	broker := func(port uint16) edgeproto.Listener {
		return edgeproto.Listener{Protocol: "tcp", Address: "0.0.0.0", Port: port, PID: 1, Process: "kafka.Kafka"}
	}
	observe(broker(9092))
	host := e.keyNode("device:7")
	old := func(key, subtype string, age time.Duration) int64 {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, attrs, owner_id, created_at)
			VALUES ('middleware', $1, $1, jsonb_build_object('subtype', $2::text), $3, now() - $4::double precision * interval '1 second') RETURNING id`,
			key, subtype, host, age.Seconds()).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at) VALUES ($1, 'edge', false, now() - interval '1 minute')`, id)
		return id
	}
	perPort := old("tcp/9093", "kafka", 48*time.Hour)
	jmx := old("tcp/34864", "kafka", 48*time.Hour)
	once := old("tcp/40001", "zookeeper", 0)
	lasting := old("tcp/41000", "zookeeper", 2*time.Hour)

	observe(broker(9092), broker(9093), broker(34864),
		edgeproto.Listener{Protocol: "tcp", Address: "::", Port: 34969, PID: 2, Process: "kafka.admin.BrokerApiVersionsCommand"})

	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'middleware' AND owner_id = $1 AND attrs->>'subtype' = 'kafka'`, host); n != 1 {
		t.Fatalf("kafka instances %d, want the broker only", n)
	}
	for _, id := range []int64{perPort, jmx, once} {
		if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, id); n != 0 {
			t.Errorf("node %d is still there", id)
		}
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, lasting); n != 1 {
		t.Error("an instance that lasted is kept for a person to confirm")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.supersede'`); n != 2 {
		t.Errorf("supersede audits %d, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.transient'`); n != 1 {
		t.Errorf("transient audits %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes n, jsonb_array_elements(n.attrs->'listeners') l
		WHERE n.id = $1 AND (l->>'port')::int = 34969 AND l->>'role' = 'tool' AND l->>'monitors' = 'kafka'`, host); n != 1 {
		t.Error("the one-off command's socket is marked as a tool of kafka")
	}

	// A round without the listener list says nothing about what is missing.
	gone := old("tcp/40002", "zookeeper", 0)
	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "mq-01"}, edgeproto.HostObservation{}, nil))
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, gone); n != 1 {
		t.Error("nothing is cleaned up from a round that could not read the listeners")
	}
}

// containerHostsMigration is the Up part of the follow-up cleanup of container ids taken for machines.
func containerHostsMigration(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../store/migrations/20261219090100_topology_container_hosts.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	return up
}

// Machines named only by others with a container id are removed (or merged into the one container
// they are); a machine that reported itself stays; running it again changes nothing.
func TestMigrationRemovesContainerIDHosts(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	machine := func(name string, weak bool) int64 {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name) VALUES ('host', 'auto:' || $1, $1) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO topology_aliases (type, value, node_id) VALUES ('hostname', $1, $2)`, name, id)
		e.exec(`INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at) VALUES ($1, 'traces', $2, now() - interval '2 hours')`, id, weak)
		return id
	}
	named := machine("3cdfdd4deb21", true)
	reported := machine("49004814f8b8", false)
	// Still mentioned by traces: it may be a real machine with such a name.
	current := machine("d586c01c2b91", true)
	e.exec(`UPDATE topology_node_sources SET last_seen_at = now() WHERE node_id = $1`, current)
	var managed, container int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, attrs) VALUES ('host', 'device:9', 'node-9', '{"device_id": 9}') RETURNING id`).Scan(&managed); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, owner_id) VALUES ('container', 'aabbccddeeff00112233', 'web', $1) RETURNING id`, managed).Scan(&container); err != nil {
		t.Fatal(err)
	}
	inContainer := machine("aabbccddeeff", true)
	var svc int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name) VALUES ('service', 'shop/prod/web', 'web') RETURNING id`).Scan(&svc); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO topology_edges (from_id, to_id, relation, source) VALUES ($1, $2, 'runs_on', 'traces')`, svc, inContainer)
	e.exec(`INSERT INTO topology_presence (object, node_id, state, since) VALUES ('node:' || $1::bigint, $1, 'disconnected', now())`, named)

	for range 2 {
		e.exec(containerHostsMigration(t))
	}
	if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, named) != 0 || e.count(`SELECT count(*) FROM topology_presence WHERE object = 'node:' || $1::bigint`, named) != 0 {
		t.Error("a container id only others named is removed with its presence")
	}
	if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, current) != 1 {
		t.Error("a name traces still mention stays")
	}
	if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, reported) != 1 {
		t.Error("a machine that reported itself stays")
	}
	if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, inContainer) != 0 ||
		e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2 AND relation = 'runs_on'`, svc, container) != 1 {
		t.Error("the one matching container takes the machine's relations")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action IN ('topology.migrate.remove', 'topology.migrate.merge')`); n != 2 {
		t.Errorf("audits %d, want 2 (and none from the second run)", n)
	}
}

// A second instance of the same program on a high port is an instance, not a tool.
func TestHighPortSecondInstanceStays(t *testing.T) {
	e := setup(t)
	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 8, Name: "cache-01"}, edgeproto.HostObservation{Listeners: []edgeproto.Listener{
		{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 1, Process: "redis-server"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 40000, PID: 2, Process: "redis-server"},
	}}, nil))
	host := e.keyNode("device:8")
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'middleware' AND owner_id = $1 AND attrs->>'subtype' = 'redis'`, host); n != 2 {
		t.Fatalf("redis instances %d, want 2", n)
	}
}
