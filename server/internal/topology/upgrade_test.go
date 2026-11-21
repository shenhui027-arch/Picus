package topology

import (
	"context"
	"fmt"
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

// A broker keeps its node when its main port changes. The full listener list also drives
// audited merges and cleanup of short-lived instances on ephemeral ports.
func TestUpgradeLeftoverInstances(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.mod.store.interval = time.Minute
	observe := func(ls ...edgeproto.Listener) applied {
		t.Helper()
		return e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "mq-01"}, edgeproto.HostObservation{Listeners: ls}, nil))
	}
	broker := func(port uint16) edgeproto.Listener {
		return edgeproto.Listener{Protocol: "tcp", Address: "0.0.0.0", Port: port, PID: 1, Process: "kafka.Kafka"}
	}
	brokerID := observe(broker(9092)).ids["mw:kafka"]
	host := e.keyNode("device:7")
	old := func(subtype string, port int, age time.Duration) int64 {
		t.Helper()
		key := fmt.Sprintf("%s/tcp/%d", subtype, port)
		attrs := map[string]any{
			discover.AttrSubtype: subtype, discover.AttrIdentity: subtype, discover.AttrProtocol: "tcp",
			discover.AttrPort: port, discover.AttrScope: discover.ScopeHost, discover.AttrListenPorts: []int{port},
			discover.AttrContainerID: "", discover.AttrContainerPorts: []int{},
		}
		var id int64
		if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, attrs, owner_id, created_at)
			VALUES ('middleware', $1, $1, $2, $3, now() - $4::double precision * interval '1 second') RETURNING id`,
			key, attrs, host, age.Seconds()).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at) VALUES ($1, 'edge', false, now() - interval '1 minute')`, id)
		return id
	}
	perPort := old("kafka", 9093, 48*time.Hour)
	jmx := old("kafka", 34864, 48*time.Hour)
	once := old("zookeeper", 40001, time.Minute)
	lasting := old("zookeeper", 41000, 2*time.Hour)

	current := observe(broker(9093),
		edgeproto.Listener{Protocol: "tcp", Address: "::", Port: 34969, PID: 2, Process: "kafka.admin.BrokerApiVersionsCommand"})

	if got := current.ids["mw:kafka"]; brokerID == 0 || got != brokerID {
		t.Fatalf("broker id after port change = %d, want %d", got, brokerID)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1 AND attrs->>'port' = '9093'`, brokerID); n != 1 {
		t.Fatal("the broker node did not record the new main port")
	}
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
	gone := old("zookeeper", 40002, time.Minute)
	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "mq-01"}, edgeproto.HostObservation{}, nil))
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, gone); n != 1 {
		t.Error("nothing is cleaned up from a round that could not read the listeners")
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
