package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

// An Edge connection from the same round cannot recreate a device deleted after its report.
func TestDeletedDeviceIsNotRecreatedByEdgeLinks(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{
		{ID: 1, Name: "hadoop102", Status: "online"},
		{ID: 2, Name: "hadoop103", Status: "online"},
	}
	e.devices.list[0].Facts.Interfaces = []edgeproto.Interface{{Name: "eth0", Addrs: []string{"10.0.0.1/24"}, Up: true}}
	e.devices.list[1].Facts.Interfaces = []edgeproto.Interface{{Name: "eth0", Addrs: []string{"10.0.0.2/24"}, Up: true}}
	links := []discover.HostLinks{
		{Host: managedHost(e.devices.list[0]), Seen: edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 9, Process: "redis-server"}},
		}},
		{Host: managedHost(e.devices.list[1]), Seen: edgeproto.HostObservation{
			Connections: []edgeproto.Connection{{RemoteAddr: "10.0.0.1", RemotePort: 6379, PID: 10, Process: "redis-cli", Count: 1}},
		}},
	}
	for i := range links {
		link := &links[i]
		link.Conns = discover.ConnsOf(link.Seen)
		e.apply(discover.FromHost(link.Host, link.Seen, nil))
	}
	key := discover.DeviceKey(1)
	if !slices.ContainsFunc(discover.FromConnections(links).Nodes, func(n discover.Node) bool {
		return n.Key == key && n.Weak && len(n.Aliases) == 0
	}) {
		t.Fatal("the connection fixture does not reference device 1 by key alone")
	}
	hostID := e.keyNode(key)
	e.apply(obs(discover.SourceTraces, []discover.Node{weakHost("traced", host("hadoop102"))}))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	e.mod.observeTimeout = 10 * time.Second
	release := make(chan struct{})
	e.devices.call = func(ctx context.Context, id int64, _ string, _ any) (json.RawMessage, error) {
		if id == 2 {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return json.Marshal(links[id-1].Seen)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.mod.runEdges(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	if err := waitDeletedDeviceCondition(ctx, e, `SELECT EXISTS (
		SELECT 1 FROM topology_runs WHERE source = 'edge' AND scope = '1' AND finished_at IS NOT NULL AND ok
	)`); err != nil {
		t.Fatalf("wait for device 1's report: %v", err)
	}
	e.removeDevice(1)
	detached := e.node(hostID).Key
	if !strings.HasPrefix(detached, "auto:") {
		t.Fatalf("host key after deletion = %q, want auto:", detached)
	}
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if n := e.count(`SELECT count(*) FROM topology_runs WHERE source = 'edge' AND scope = '2' AND ok`); n != 1 {
		t.Fatal("device 2's report did not finish successfully")
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'process' AND key = 'proc/redis-cli'`,
		e.keyNode(discover.DeviceKey(2))); n != 1 {
		t.Fatal("the connection observation did not store device 2's process")
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE key = $1`, key); n != 0 {
		t.Errorf("nodes with deleted device key = %d, want 0", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host' AND name = 'hadoop102'`); n != 1 {
		t.Errorf("hadoop102 hosts = %d, want 1", n)
	}
	if got := e.node(hostID).Key; got != detached {
		t.Errorf("host key after links = %q, want %q", got, detached)
	}
}

// A late strong report leaves the detached host and its sources unchanged.
func TestDeletedDeviceStrongReportIsDropped(t *testing.T) {
	e := setup(t)
	report := reported(1)
	hostID := e.apply(report).ids["self"]
	e.apply(obs(discover.SourceTraces, []discover.Node{weakHost("traced", host("hadoop102"))}))
	e.removeDevice(1)
	detached := e.node(hostID).Key
	if !strings.HasPrefix(detached, "auto:") {
		t.Fatalf("host key after deletion = %q, want auto:", detached)
	}
	before := e.count(`SELECT count(*) FROM topology_nodes`)

	e.apply(report)
	if n := e.count(`SELECT count(*) FROM topology_nodes`); n != before {
		t.Errorf("nodes after late report = %d, want %d", n, before)
	}
	if got := e.node(hostID).Key; got != detached {
		t.Errorf("host key after late report = %q, want %q", got, detached)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE key = $1`, discover.DeviceKey(1)); n != 0 {
		t.Errorf("nodes with deleted device key = %d, want 0", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_node_sources WHERE node_id = $1 AND source = 'edge'`, hostID); n != 0 {
		t.Errorf("edge sources on detached host = %d, want 0", n)
	}
}

// A weak stale reference may link to an existing host by alias and cannot create a host.
func TestDeletedDeviceWeakReportUsesExistingAlias(t *testing.T) {
	e := setup(t)
	known := managed("host", 2, "hadoop103", ip("10.0.0.2"))
	hostID := e.apply(obs(discover.SourceDevices, []discover.Node{known})).ids[known.Ref]
	service := svcNode("web", "web")
	stale := weakHost("stale", ip("10.0.0.2"))
	unknown := weakHost("unknown", ip("10.0.0.99"))
	stale.Key, unknown.Key = discover.DeviceKey(1), discover.DeviceKey(1)
	e.removeDevice(1)

	got := e.apply(obs(discover.SourceTraces, []discover.Node{service, stale, unknown},
		edge(service.Ref, stale.Ref, discover.RunsOn), edge(service.Ref, unknown.Ref, discover.RunsOn)))
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host'`); n != 1 {
		t.Errorf("hosts = %d, want 1", n)
	}
	if got.ids[stale.Ref] != hostID || got.ids[unknown.Ref] != 0 {
		t.Errorf("resolved references = %v, want stale on host %d and no unknown host", got.ids, hostID)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2 AND relation = 'runs_on'`,
		got.ids[service.Ref], hostID); n != 1 {
		t.Errorf("edges to the existing host = %d, want 1", n)
	}
	if key := e.node(hostID).Key; key != known.Key {
		t.Errorf("matched host key = %q, want %q", key, known.Key)
	}
}

// Prune removes a fresh orphan and its children with the normal audit and presence entries.
func TestPruneRemovesOrphanedDeviceTopology(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	hostID := e.apply(reported(5)).ids["self"]
	children := e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'middleware'`, hostID)
	if children == 0 {
		t.Fatal("device 5 has no middleware in the fixture")
	}
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	e.exec(`DELETE FROM devices WHERE id = 5`)

	nodes, _, err := e.mod.store.prune(ctx, pruneAfter, 4*pruneAfter, pruneAfter)
	if err != nil {
		t.Fatal(err)
	}
	if nodes != int64(1+children) {
		t.Errorf("prune removed %d nodes, want %d", nodes, 1+children)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1 OR owner_id = $1 OR key = 'device:5'`, hostID); n != 0 {
		t.Errorf("orphaned host or children left = %d, want 0", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE actor = 'system' AND action = 'topology.device_node_removed' AND target = $1`,
		fmt.Sprintf("topology_node/%d", hostID)); n != 1 {
		t.Errorf("host removal audit rows = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_presence_changes WHERE object = $1 AND to_state = 'removed' AND actor = 'system'`,
		nodeObject(hostID)); n != 1 {
		t.Errorf("host removal timeline rows = %d, want 1", n)
	}
}

// Prune detaches an orphaned host when a manual relation still points to it.
func TestPruneKeepsOrphanedDeviceWithManualRelation(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	hostID := e.apply(reported(5)).ids["self"]
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	serviceID, err := e.mod.store.createNode(ctx, "admin", "service", "web", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	link, err := e.mod.store.createEdge(ctx, "admin", serviceID, hostID, string(discover.RunsOn))
	if err != nil {
		t.Fatal(err)
	}
	e.exec(`DELETE FROM devices WHERE id = 5`)

	if _, _, err := e.mod.store.prune(ctx, pruneAfter, 4*pruneAfter, pruneAfter); err != nil {
		t.Fatal(err)
	}
	if key := e.node(hostID).Key; !strings.HasPrefix(key, "auto:") {
		t.Errorf("retained host key = %q, want auto:", key)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE id = $1 AND source = 'manual'`, link.ID); n != 1 {
		t.Errorf("manual relations left = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE actor = 'system' AND action = 'topology.device_host_detached' AND target = $1`,
		fmt.Sprintf("topology_node/%d", hostID)); n != 1 {
		t.Errorf("detach audit rows = %d, want 1", n)
	}
}

// A weak observation can create a host for a device that still exists.
func TestWeakReportCreatesHostForExistingDevice(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	service := svcNode("web", "web")
	machine := weakHost("managed")
	machine.Key = discover.DeviceKey(2)
	applied := e.apply(obs(discover.SourceTraces, []discover.Node{service, machine},
		edge(service.Ref, machine.Ref, discover.RunsOn)))
	if id := e.keyNode(machine.Key); id != applied.ids[machine.Ref] || applied.edges != 1 {
		t.Fatalf("weak observation resolved to %+v, want host %d with one edge", applied, id)
	}

	if _, _, err := e.mod.store.prune(ctx, pruneAfter, 4*pruneAfter, pruneAfter); err != nil {
		t.Fatal(err)
	}
	if id := e.keyNode(machine.Key); id != applied.ids[machine.Ref] {
		t.Errorf("host after prune = %d, want %d", id, applied.ids[machine.Ref])
	}
}

// An apply already waiting for the delete transaction sees the committed deletion.
func TestApplyWaitingForDeviceDeletionDropsStaleHost(t *testing.T) {
	e := setup(t)
	e.apply(reported(1))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `DELETE FROM devices WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.ForgetDevice(ctx, tx, "admin", 1); err != nil {
		t.Fatal(err)
	}

	stale := weakHost("stale")
	stale.Key = discover.DeviceKey(1)
	done := make(chan struct{})
	var applyErr error
	go func() {
		defer close(done)
		_, applyErr = e.mod.store.apply(ctx, obs(discover.SourceEdge, []discover.Node{stale}))
	}()
	defer func() {
		cancel()
		<-done
	}()
	if err := waitDeletedDeviceCondition(ctx, e, `SELECT EXISTS (
		SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND $1::integer = ANY(pg_blocking_pids(pid))
	)`, int32(tx.Conn().PgConn().PID())); err != nil {
		t.Fatalf("wait for apply to block on the deletion lock: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		if applyErr != nil {
			t.Fatal(applyErr)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE key = $1`, stale.Key); n != 0 {
		t.Errorf("nodes with deleted device key = %d, want 0", n)
	}
}

func waitDeletedDeviceCondition(ctx context.Context, e *env, query string, args ...any) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var ready bool
		if err := e.pool.QueryRow(ctx, query, args...).Scan(&ready); err != nil || ready {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
