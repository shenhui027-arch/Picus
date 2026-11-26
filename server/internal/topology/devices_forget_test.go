package topology

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// reported is what the Edge of device id on machine hadoop102 reports: a Redis it runs.
func reported(id int64) discover.Observation {
	return discover.FromHost(discover.ManagedHost{DeviceID: id, Name: "hadoop102"}, edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 9, Process: "redis-server"}},
	}, nil)
}

func (e *env) forgetDevice(id int64) {
	e.t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error { return e.mod.ForgetDevice(ctx, tx, "admin", id) }); err != nil {
		e.t.Fatalf("forget device %d: %v", id, err)
	}
}

// A device removed takes along what only its Edge reported, on the presence timeline and in the
// audit log by the person who removed it: the machine installed again with a new device is one host
// with one Redis, not a disconnected copy beside the new one.
func TestRemovedDeviceLeavesOneHostAfterReinstall(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.apply(reported(1))
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	host := e.keyNode(discover.DeviceKey(1))
	e.forgetDevice(1)
	if n := e.count(`SELECT count(*) FROM topology_nodes`); n != 0 {
		t.Fatalf("nodes left = %d, want none", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_presence_changes WHERE object = $1 AND to_state = 'removed' AND actor = 'admin'`, nodeObject(host)); n != 1 {
		t.Errorf("host removed on the presence timeline %d times, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.device_node_removed' AND actor = 'admin'`); n < 2 {
		t.Errorf("removal audit rows = %d, want the host and the Redis at least", n)
	}

	e.apply(reported(2))
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host'`); n != 1 {
		t.Errorf("hosts = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'middleware' AND key = 'redis'`); n != 1 {
		t.Errorf("Redis instances = %d, want 1", n)
	}
}

// A device removed leaves what other sources know or a person related: the machine the traces
// source also knows stays, no longer the device's, and so does the Redis a person drew a relation
// to. Installed again, the machine is that same node.
func TestRemovedDeviceKeepsWhatOthersKnow(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.apply(reported(1))
	host := e.keyNode(discover.DeviceKey(1))
	e.telemetry.services = []telemetry.ServiceState{{Name: "web", Source: "traces"}}
	e.telemetry.hosts = []telemetry.ServiceHost{{Service: "web", Host: "hadoop102"}}
	e.mod.runTraces(ctx)
	if n := e.count(`SELECT count(*) FROM topology_node_sources WHERE node_id = $1 AND source = 'traces'`, host); n != 1 {
		t.Fatalf("the traces source does not know the device's host")
	}
	var web, redis int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM topology_nodes WHERE kind = 'service' AND name = 'web'`).Scan(&web); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT id FROM topology_nodes WHERE kind = 'middleware' AND key = 'redis'`).Scan(&redis); err != nil {
		t.Fatal(err)
	}
	if status := e.do("POST", "/api/v1/topology/edges", "operator",
		map[string]any{"from": web, "to": redis, "relation": "depends_on"}, nil); status != http.StatusCreated {
		t.Fatalf("create relation: %d", status)
	}

	e.forgetDevice(1)
	n := e.node(host)
	if n.Kind != "host" || !n.Discovered || len(n.Key) < 5 || n.Key[:5] != "auto:" {
		t.Fatalf("kept host %+v, want an automatic one", n)
	}
	if c := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1 AND attrs ? 'device_id'`, host); c != 0 {
		t.Error("the kept host still names the removed device")
	}
	if c := e.count(`SELECT count(*) FROM topology_node_sources WHERE node_id = ANY($1) AND source IN ('edge', 'devices')`, []int64{host, redis}); c != 0 {
		t.Errorf("sources of the removed device left = %d", c)
	}
	if c := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, redis); c != 1 {
		t.Error("the Redis a person related went")
	}
	if c := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.device_host_detached' AND target = $1`, fmt.Sprintf("topology_node/%d", host)); c != 1 {
		t.Errorf("detach audit rows = %d, want 1", c)
	}

	e.apply(reported(2))
	if c := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host'`); c != 1 {
		t.Fatalf("hosts = %d, want 1", c)
	}
	if got := e.keyNode(discover.DeviceKey(2)); got != host {
		t.Errorf("the new device's host is node %d, want the kept one %d", got, host)
	}
	if c := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'middleware' AND key = 'redis'`); c != 1 {
		t.Errorf("Redis instances = %d, want 1", c)
	}
	if c := e.count(`SELECT count(*) FROM topology_edges WHERE source = 'manual' AND from_id = $1`, web); c != 1 {
		t.Error("the person's relation went")
	}
}

func TestMergeDeviceKeepsManualTopology(t *testing.T) {
	for _, intoExists := range []bool{false, true} {
		t.Run(fmt.Sprintf("survivor_exists_%t", intoExists), func(t *testing.T) {
			e := setup(t)
			ctx := context.Background()
			e.apply(reported(1))
			from := e.keyNode(discover.DeviceKey(1))
			var child, service, into int64
			if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, owner_id, name, manual)
				VALUES ('process', 'child', $1, 'child', true) RETURNING id`, from).Scan(&child); err != nil {
				t.Fatal(err)
			}
			if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, manual)
				VALUES ('service', 'service', 'service', true) RETURNING id`).Scan(&service); err != nil {
				t.Fatal(err)
			}
			if _, err := e.pool.Exec(ctx, `INSERT INTO topology_edges (from_id, to_id, relation, source)
				VALUES ($1, $2, 'runs_on', 'manual')`, service, from); err != nil {
				t.Fatal(err)
			}
			if intoExists {
				if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name)
					VALUES ('host', $1, 'survivor') RETURNING id`, discover.DeviceKey(2)).Scan(&into); err != nil {
					t.Fatal(err)
				}
			} else {
				into = from
			}
			if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
				return e.mod.MergeDevice(ctx, tx, "admin", 1, 2)
			}); err != nil {
				t.Fatal(err)
			}
			if got := e.keyNode(discover.DeviceKey(2)); got != into {
				t.Errorf("survivor node ID = %d, want %d", got, into)
			}
			if n := e.count("SELECT count(*) FROM topology_nodes WHERE kind = 'host'"); n != 1 {
				t.Errorf("hosts = %d, want 1", n)
			}
			if n := e.count("SELECT count(*) FROM topology_nodes WHERE id = $1 AND owner_id = $2", child, into); n != 1 {
				t.Error("manual child did not follow the survivor")
			}
			if n := e.count(`SELECT count(*) FROM topology_edges
				WHERE from_id = $1 AND to_id = $2 AND relation = 'runs_on' AND source = 'manual'`, service, into); n != 1 {
				t.Error("manual relationship did not follow the survivor")
			}
			if !intoExists {
				if n := e.count("SELECT count(*) FROM topology_nodes WHERE id = $1 AND attrs->>'device_id' = '2'", from); n != 1 {
					t.Error("reused host still has its old device ID")
				}
			}
		})
	}
}
