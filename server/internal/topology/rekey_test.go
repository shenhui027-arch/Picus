package topology

import (
	"context"
	"slices"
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

func TestLegacyMiddlewareRekeysInPlace(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	h := discover.ManagedHost{DeviceID: 7, Name: "db"}
	owner := e.apply(discover.FromHost(h, edgeproto.HostObservation{}, nil)).ids["self"]
	old := func(key, name string, attrs map[string]any) int64 {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, owner_id, attrs)
			VALUES ('middleware', $1, $2, $3, $4) RETURNING id`, key, name, owner, attrs).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.exec(`INSERT INTO topology_node_sources (node_id, source, weak) VALUES ($1, 'edge', false)`, id)
		return id
	}
	mysql := old("tcp/3306", "mysql@db:3306", map[string]any{discover.AttrSubtype: "mysql", discover.AttrListenPorts: []int{3306}})
	redis := old("tcp/6379/cache-id", "redis@cart:6379", map[string]any{
		discover.AttrSubtype: "redis", discover.AttrContainerID: "cache-id", discover.AttrContainerPorts: []int{6379},
	})
	proc := e.apply(obs(discover.SourceEdge, []discover.Node{
		managed("host", h.DeviceID, h.Name),
		{Ref: "probe", Kind: discover.KindProcess, Owner: "host", Key: "proc/probe", Name: "probe"},
	})).ids["probe"]
	e.exec(`INSERT INTO topology_edges (from_id, to_id, relation, source) VALUES ($1, $2, 'monitors', 'edge')`, proc, mysql)
	e.exec(`INSERT INTO topology_edges (from_id, to_id, relation, source) VALUES ($1, $2, 'talks_to', 'edge')`, mysql, redis)
	e.exec(`INSERT INTO topology_offline_acks (object, node_id) VALUES ($1, $2)`, nodeObject(mysql), mysql)
	e.exec(`INSERT INTO topology_removals (kind, key, name, removed_by) VALUES ('middleware', $1, 'mysql@db:3306', 'admin')`,
		removalKey("middleware", owner, "tcp/3306"))

	l := rekeyListener(6379, 2, "redis-server")
	l.Container = "cache-id"
	next := e.apply(discover.FromHost(h, edgeproto.HostObservation{
		Listeners:  []edgeproto.Listener{rekeyListener(3306, 1, "mysqld"), l},
		Containers: []edgeproto.Container{{ID: "cache-id", Name: "cart"}},
	}, nil))
	if next.ids["mw:mysql"] != mysql || next.ids["mw:redis/ct/cart"] != redis {
		t.Fatalf("legacy ids %d and %d, refreshed refs = %v", mysql, redis, next.ids)
	}
	if e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2 AND relation = 'talks_to'`, mysql, redis) != 1 ||
		e.count(`SELECT count(*) FROM topology_offline_acks WHERE node_id = $1`, mysql) != 1 {
		t.Fatal("rekey lost an existing edge or acknowledgement")
	}
	if e.count(`SELECT count(*) FROM topology_removals WHERE key = $1`, removalKey("middleware", owner, "mysql")) != 1 {
		t.Error("a removal recorded under the old key was not carried to the new key")
	}
	for _, pair := range [][2]string{{"tcp/3306", "mysql"}, {"tcp/6379/cache-id", "redis/ct/cart"}} {
		if e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.rekey' AND actor = 'system'
			AND detail->>'old_key' = $1 AND detail->>'new_key' = $2 AND detail->>'reason' = 'port_overlap'`, pair[0], pair[1]) != 1 {
			t.Errorf("missing audit for %q to %q", pair[0], pair[1])
		}
	}
	hosts, err := e.mod.store.metricsHosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 1 || !slices.Equal(hosts[0].Watches["probe"], []string{"mysql"}) ||
		!slices.ContainsFunc(hosts[0].Instances, func(n discover.MetricsInstance) bool { return n.Key == "mysql" }) {
		t.Errorf("metrics snapshot after rekey: %+v", hosts)
	}

	// A metrics snapshot taken just before the rekey must not reinsert the old identity.
	stale := obs(discover.SourceMetrics, []discover.Node{
		managed("host", h.DeviceID, h.Name),
		{Ref: "old", Kind: discover.KindMiddleware, Owner: "host", Key: "tcp/3306", Weak: true},
	}, edge("old", "host", discover.Monitors))
	e.apply(stale)
	if e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'middleware'`, owner) != 2 {
		t.Error("a stale metrics observation reinserted the old key")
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

func TestUnobservedLegacyMiddlewareSocketReads(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	h := discover.ManagedHost{DeviceID: 7, Name: "db"}
	owner := e.apply(discover.FromHost(h, edgeproto.HostObservation{}, nil)).ids["self"]
	e.exec(`INSERT INTO topology_nodes (kind, key, owner_id, name, attrs) VALUES
		('middleware', 'tcp/3306', $1, 'mysql@db:3306', '{"subtype":"mysql", "listen_ports":[3306]}'),
		('middleware', 'tcp/6379/cache-id', $1, 'redis@cart:6379', '{"subtype":"redis", "container_id":"cache-id"}')`, owner)
	e.apply(discover.FromHost(h, edgeproto.HostObservation{Listeners: []edgeproto.Listener{}}, nil))

	sockets, err := e.mod.store.hostSockets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sockets) != 1 || len(sockets[0].Middleware) != 1 || !slices.Equal(sockets[0].Middleware[0].Ports, []int{3306}) {
		t.Errorf("host sockets for old nodes = %+v", sockets)
	}
	metrics, err := e.mod.store.metricsHosts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(metrics) != 1 || len(metrics[0].Instances) != 2 {
		t.Fatalf("metrics hosts for old nodes = %+v", metrics)
	}
	mysql, redis := metrics[0].Instances[0], metrics[0].Instances[1]
	if mysql.Inside || !slices.Equal(mysql.Ports, []int{3306}) ||
		!redis.Inside || redis.ContainerID != "cache-id" || !slices.Equal(redis.Ports, []int{6379}) {
		t.Errorf("old instance endpoints = %+v", metrics[0].Instances)
	}
}
