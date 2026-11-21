package topology

import (
	"testing"

	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

func rekeyListener(port uint16, pid int32, process string) edgeproto.Listener {
	return edgeproto.Listener{Protocol: "tcp", Address: "0.0.0.0", Port: port, PID: pid, Process: process}
}

func TestSingleMySQLPortChangeKeepsInstance(t *testing.T) {
	e := setup(t)
	h := discover.ManagedHost{DeviceID: 7, Name: "db"}
	observe := func(port uint16) int64 {
		seen := edgeproto.HostObservation{Listeners: []edgeproto.Listener{rekeyListener(port, 1, "mysqld")}}
		return e.apply(discover.FromHost(h, seen, nil)).ids["mw:mysql"]
	}
	id := observe(3306)
	if id == 0 || e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1 AND attrs->'port_uses'->>'3306' = 'sql'`, id) != 1 {
		t.Fatal("missing initial MySQL or default port use")
	}
	if got := observe(3307); got != id {
		t.Fatalf("MySQL id = %d, want %d", got, id)
	}
	if n := e.node(id); n.Key != "mysql" || n.Name != "mysql@db:3307" {
		t.Errorf("MySQL after changing port: %+v", n)
	}
	if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1
		AND attrs->>'port' = '3307' AND attrs->'port_uses' = '{}'::jsonb`, id) != 1 {
		t.Fatal("new port attrs retained the old port's purpose")
	}
}

func TestMultipleRedisPortChanges(t *testing.T) {
	for _, tc := range []struct {
		name          string
		ports         [2]uint16
		keys          [2]string
		wantRekeys    int
		wantFirstOld  bool
		wantSecondOld bool
	}{
		{"one changed", [2]uint16{6379, 6381}, [2]string{"redis/tcp/6379", "redis/tcp/6381"}, 1, true, true},
		{"both changed without overlap", [2]uint16{6382, 6383}, [2]string{"redis/tcp/6382", "redis/tcp/6383"}, 0, false, false},
		{"occupied keys", [2]uint16{6380, 6379}, [2]string{"redis/tcp/6379", "redis/tcp/6380"}, 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t)
			h := discover.ManagedHost{DeviceID: 7, Name: "cache"}
			observe := func(first, second uint16) applied {
				seen := edgeproto.HostObservation{Listeners: []edgeproto.Listener{
					rekeyListener(first, 1, "redis-server"), rekeyListener(second, 2, "redis-server"),
				}}
				return e.apply(discover.FromHost(h, seen, nil))
			}
			before := observe(6379, 6380)
			first, second := before.ids["mw:redis/tcp/6379"], before.ids["mw:redis/tcp/6380"]
			if first == 0 || second == 0 || first == second {
				t.Fatalf("initial Redis instances: %+v", before.ids)
			}
			after := observe(tc.ports[0], tc.ports[1])
			gotFirst, gotSecond := after.ids["mw:"+tc.keys[0]], after.ids["mw:"+tc.keys[1]]
			if gotFirst == 0 || gotSecond == 0 || gotFirst == gotSecond ||
				(gotFirst == first) != tc.wantFirstOld || (gotSecond == second) != tc.wantSecondOld ||
				gotFirst == second || gotSecond == first {
				t.Errorf("Redis ids before = %v; after = %v", before.ids, after.ids)
			}
			if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.rekey'
				AND detail->>'reason' = 'sole_candidate'`); n != tc.wantRekeys {
				t.Errorf("sole-candidate rekeys = %d, want %d", n, tc.wantRekeys)
			}
			if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.rekey'`); n != tc.wantRekeys {
				t.Errorf("total rekeys = %d, want %d", n, tc.wantRekeys)
			}
		})
	}
}

func TestRecreatedContainerKeepsMiddlewareInstance(t *testing.T) {
	e := setup(t)
	h := discover.ManagedHost{DeviceID: 7, Name: "cache"}
	observe := func(container string, published uint16) int64 {
		l := rekeyListener(6379, 1, "redis-server")
		l.Container = container
		seen := edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{l},
			Containers: []edgeproto.Container{{ID: container, Name: "cart", Ports: []edgeproto.ContainerPort{
				{Protocol: "tcp", HostPort: published, ContainerPort: 6379},
			}}},
		}
		return e.apply(discover.FromHost(h, seen, nil)).ids["mw:redis/ct/cart"]
	}
	id := observe("runtime-1", 16379)
	if got := observe("runtime-2", 26379); id == 0 || got != id {
		t.Fatalf("recreated container's middleware id = %d, want %d", got, id)
	}
	if n := e.node(id); n.Key != "redis/ct/cart" || n.Name != "redis@cart:6379" {
		t.Errorf("recreated instance: %+v", n)
	}
	if e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1 AND attrs->>'container_id' = 'runtime-2'
		AND attrs->'listen_ports' = '[26379]'::jsonb AND attrs->'container_ports' = '[6379]'::jsonb
		AND attrs->>'scope' = 'host'`, id) != 1 {
		t.Fatal("runtime id or published port was not refreshed")
	}
	if e.count(`SELECT count(*) FROM topology_edges e JOIN topology_nodes c ON c.id = e.to_id
		WHERE e.from_id = $1 AND e.relation = 'runs_on' AND c.kind = 'container' AND c.key = 'runtime-2'`, id) != 1 {
		t.Fatal("middleware does not run on the replacement container")
	}
}

func TestMiddlewareRoleRefinementKeepsInstance(t *testing.T) {
	e := setup(t)
	h := discover.ManagedHost{DeviceID: 7, Name: "warehouse"}
	seen := edgeproto.HostObservation{Listeners: []edgeproto.Listener{rekeyListener(8030, 1, "starrocks")}}
	id := e.apply(discover.FromHost(h, seen, nil)).ids["mw:starrocks"]
	seen.Listeners[0].Process = "com.starrocks.StarRocksFE"
	res := e.apply(discover.FromHost(h, seen, nil))
	if id == 0 || res.ids["mw:starrocks_fe"] != id || e.node(id).Key != "starrocks_fe" {
		t.Fatalf("role refinement changed the instance: initial id %d, refs %v", id, res.ids)
	}
}
