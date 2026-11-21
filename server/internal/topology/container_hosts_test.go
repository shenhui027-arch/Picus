package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// A service in a Docker container reports the container's id as host.name. Once an Edge has
// listed that container, the traces source makes no machine of it, by the short id or the full
// one, and a machine an earlier run made of it (before the container was known) goes; one that
// another source also knows stays.
func TestTracedContainerIDsAreNoMachines(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	e.telemetry.services = []telemetry.ServiceState{{Name: "web", Source: "traces"}, {Name: "api", Source: "traces"}, {Name: "db", Source: "traces"}}
	e.telemetry.hosts = []telemetry.ServiceHost{{Service: "web", Host: id[:12]}, {Service: "db", Host: "db-01"}}
	e.mod.runTraces(ctx)
	hostNamed := func(name string) int {
		return e.count(`SELECT count(*) FROM topology_nodes n JOIN topology_aliases a ON a.node_id = n.id
		                 WHERE n.kind = 'host' AND a.type = 'hostname' AND a.value = $1`, name)
	}
	if hostNamed(id[:12]) != 1 || hostNamed("db-01") != 1 {
		t.Fatal("before the container is known, its id is taken for a machine like any host name")
	}
	// The SNMP source also knows a machine by the name of another container's id.
	other := id[:12] + "ff"
	e.apply(discover.Observation{Source: discover.SourceSNMP, Reporter: "core", Nodes: []discover.Node{{Ref: "x", Kind: discover.KindHost,
		Name: other, Aliases: []discover.Alias{{Type: discover.AliasHostname, Value: other}}}}})

	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "docker-01"}, edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{},
		Containers: []edgeproto.Container{{ID: id, Name: "web", Runtime: "docker", State: "running"}, {ID: other + "00", Name: "x", State: "running"},
			{ID: strings.Repeat("c", 64), Name: "cart", State: "running", Hostname: "cart-1"}},
	}, nil))
	e.telemetry.hosts = append(e.telemetry.hosts, telemetry.ServiceHost{Service: "api", Host: id}, telemetry.ServiceHost{Service: "db", Host: other},
		telemetry.ServiceHost{Service: "api", Host: "Cart-1"})
	e.mod.runTraces(ctx)
	if hostNamed(id[:12]) != 0 || hostNamed(id) != 0 || hostNamed("cart-1") != 0 {
		t.Error("a known container's id is still a machine")
	}
	if hostNamed("db-01") != 1 || hostNamed(other) != 1 {
		t.Error("a machine that is no known container, or that another source knows, went")
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'service'`); n != 3 {
		t.Errorf("services = %d, want 3", n)
	}
}

// A machine the traces source made of a container's id goes in the first run after an Edge lists
// the container, though the service has sent no span since: the cleanup reads the machines it made,
// not this run's span window. It is audited and on the presence timeline. One that another source
// also knows, one a person decided to keep, and one whose name is no known container's stay; so
// does one a person drew a relation to, with the relation, and it waits for a person instead
// among the disconnected once its spans are old.
func TestTracedContainerHostGoesWithoutNewSpans(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	const id = "89abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567"
	const shared, kept, pinned = "fedcba987654", "aaaabbbbcccc", "ddddeeeeffff" // short ids of three other containers
	e.telemetry.services = []telemetry.ServiceState{{Name: "web", Source: "traces"}, {Name: "db", Source: "traces"},
		{Name: "mq", Source: "traces"}, {Name: "api", Source: "traces"}, {Name: "job", Source: "traces"}}
	e.telemetry.hosts = []telemetry.ServiceHost{{Service: "web", Host: id[:12]}, {Service: "db", Host: "db-01"},
		{Service: "mq", Host: shared}, {Service: "api", Host: kept}, {Service: "job", Host: pinned}}
	e.mod.runTraces(ctx)
	hostNamed := func(name string) int {
		return e.count(`SELECT count(*) FROM topology_nodes n JOIN topology_aliases a ON a.node_id = n.id
		                 WHERE n.kind = 'host' AND a.type = 'hostname' AND a.value = $1`, name)
	}
	for _, name := range []string{id[:12], "db-01", shared, kept, pinned} {
		if hostNamed(name) != 1 {
			t.Fatalf("before the containers are known, %s is taken for a machine", name)
		}
	}
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	gone := e.aliasNode("hostname", id[:12])
	// The SNMP source also knows one machine; a person decided to keep another.
	e.apply(discover.Observation{Source: discover.SourceSNMP, Reporter: "core", Nodes: []discover.Node{{Ref: "x", Kind: discover.KindHost,
		Name: shared, Aliases: []discover.Alias{{Type: discover.AliasHostname, Value: shared}}}}})
	ack := e.aliasNode("hostname", kept)
	e.exec(`INSERT INTO topology_offline_acks (object, node_id) VALUES ($1, $2)`, nodeObject(ack), ack)
	// A person drew a relation from a third to db-01.
	pin := e.aliasNode("hostname", pinned)
	if status := e.do("POST", "/api/v1/topology/edges", "operator",
		map[string]any{"from": pin, "to": e.aliasNode("hostname", "db-01"), "relation": "depends_on"}, nil); status != http.StatusCreated {
		t.Fatalf("create relation: %d", status)
	}

	e.telemetry.hosts = nil // no span in the last five minutes
	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "docker-01"}, edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{},
		Containers: []edgeproto.Container{{ID: id, Name: "web", Runtime: "docker", State: "running"},
			{ID: shared + strings.Repeat("0", 52), Name: "mq", State: "running"}, {ID: kept + strings.Repeat("0", 52), Name: "api", State: "running"},
			{ID: pinned + strings.Repeat("0", 52), Name: "job", State: "running"}},
	}, nil))
	e.mod.runTraces(ctx)
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	if hostNamed(id[:12]) != 0 {
		t.Fatal("a machine made of a known container's id stays while its service sends no span")
	}
	if hostNamed("db-01") != 1 || hostNamed(shared) != 1 || hostNamed(kept) != 1 {
		t.Error("a machine that is no known container, that another source knows, or that a person kept, went")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.traced_host_removed' AND actor = 'system' AND target = $1`,
		fmt.Sprintf("topology_node/%d", gone)); n != 1 {
		t.Errorf("audit rows for the machine = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.traced_host_removed'`); n != 1 {
		t.Errorf("removal audit rows = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_presence_changes WHERE object = $1 AND to_state = 'removed'`, nodeObject(gone)); n != 1 {
		t.Errorf("removed on the presence timeline = %d, want 1", n)
	}

	if hostNamed(pinned) != 1 {
		t.Fatal("a machine a person drew a relation to went with the relation")
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE source = 'manual' AND from_id = $1`, pin); n != 1 {
		t.Errorf("the person's relations = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_presence_changes WHERE object = $1 AND to_state = 'removed'`, nodeObject(pin)); n != 0 {
		t.Errorf("the kept machine is removed on the presence timeline %d times", n)
	}
	// Without spans it goes disconnected and waits for a person to remove or keep it.
	e.age(pin, "traces", time.Hour)
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	var waiting offlineList
	e.do("GET", "/api/v1/topology/offline", "viewer", nil, &waiting)
	if !slices.ContainsFunc(waiting.Items, func(item offlineItem) bool { return item.Object == nodeObject(pin) }) {
		t.Errorf("the kept machine does not wait for a person: %+v", waiting.Items)
	}
}

// Pruning what no source has seen for a week takes no relation a person drew: a node one touches
// stays, with the relation, at either end; an unrelated one unseen as long goes.
func TestPruneKeepsWhatAPersonRelated(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.telemetry.services = []telemetry.ServiceState{{Name: "web", Source: "traces"}, {Name: "job", Source: "traces"}}
	e.telemetry.hosts = []telemetry.ServiceHost{{Service: "web", Host: "app-01"}, {Service: "job", Host: "batch-01"}}
	e.mod.runTraces(ctx)
	related, unrelated := e.aliasNode("hostname", "app-01"), e.aliasNode("hostname", "batch-01")
	var web int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM topology_nodes WHERE kind = 'service' AND name = 'web'`).Scan(&web); err != nil {
		t.Fatal(err)
	}
	if status := e.do("POST", "/api/v1/topology/edges", "operator",
		map[string]any{"from": web, "to": related, "relation": "depends_on"}, nil); status != http.StatusCreated {
		t.Fatalf("create relation: %d", status)
	}
	e.exec(`UPDATE topology_node_sources SET last_seen_at = now() - interval '8 days'`)
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '8 days' WHERE source <> 'manual'`)
	if _, _, err := e.mod.store.prune(ctx, pruneAfter, 4*pruneAfter, pruneAfter); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = ANY($1)`, []int64{related, web}); n != 2 {
		t.Errorf("ends of the person's relation left = %d, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE source = 'manual' AND from_id = $1 AND to_id = $2`, web, related); n != 1 {
		t.Error("pruning took the person's relation")
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, unrelated); n != 0 {
		t.Error("a machine no source saw for a week and nobody related stays")
	}
}

// Pruning takes no relation a person drew to something an unseen node holds, however deep: the
// holders, up the owner chain, stay with it.
func TestPruneKeepsTheHoldersOfARelation(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.telemetry.services = []telemetry.ServiceState{{Name: "web", Source: "traces"}}
	e.telemetry.hosts = []telemetry.ServiceHost{{Service: "web", Host: "app-02"}}
	e.mod.runTraces(ctx)
	host := e.aliasNode("hostname", "app-02")
	var web, container, redis int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM topology_nodes WHERE kind = 'service' AND name = 'web'`).Scan(&web); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, owner_id, name) VALUES ('container', $1, $2, 'cache') RETURNING id`,
		strings.Repeat("e", 64), host).Scan(&container); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, owner_id, name) VALUES ('middleware', 'redis', $1, 'redis') RETURNING id`,
		container).Scan(&redis); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO topology_node_sources (node_id, source, weak) VALUES ($1, 'traces', false), ($2, 'traces', false)`, container, redis)
	if status := e.do("POST", "/api/v1/topology/edges", "operator",
		map[string]any{"from": web, "to": redis, "relation": "depends_on"}, nil); status != http.StatusCreated {
		t.Fatalf("create relation: %d", status)
	}
	e.exec(`UPDATE topology_node_sources SET last_seen_at = now() - interval '8 days'`)
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '8 days' WHERE source <> 'manual'`)
	if _, _, err := e.mod.store.prune(ctx, pruneAfter, 4*pruneAfter, pruneAfter); err != nil {
		t.Fatal(err)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = ANY($1)`, []int64{web, host, container, redis}); n != 4 {
		t.Errorf("nodes left = %d, want the service, the host, the container and the middleware", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE source = 'manual' AND from_id = $1 AND to_id = $2`, web, redis); n != 1 {
		t.Error("pruning the holders took the person's relation")
	}
}

// In one round the traces source runs after the Edges reported: even the first round after a
// start does not take a container's id for a machine.
func TestRoundReadsContainersBeforeTraces(t *testing.T) {
	e := setup(t)
	const id = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	e.telemetry.services = []telemetry.ServiceState{{Name: "web", Source: "traces"}}
	e.telemetry.hosts = []telemetry.ServiceHost{{Service: "web", Host: id[:12]}}
	e.devices.list = []devices.Device{{ID: 7, Name: "docker-01", Status: "online"}}
	e.devices.call = func(context.Context, int64, string, any) (json.RawMessage, error) {
		time.Sleep(200 * time.Millisecond) // a slow Edge
		return json.Marshal(edgeproto.HostObservation{Listeners: []edgeproto.Listener{},
			Containers: []edgeproto.Container{{ID: id, Name: "web", Runtime: "docker", State: "running"}}})
	}
	e.mod.round(context.Background(), true, false, false)
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host'`); n != 1 {
		t.Fatalf("hosts = %d, want only the Edge's", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges ed JOIN topology_nodes s ON s.id = ed.from_id JOIN topology_nodes c ON c.id = ed.to_id
	                  WHERE s.kind = 'service' AND c.kind = 'container' AND ed.relation = 'runs_on'`); n != 1 {
		t.Fatalf("service -> container edges = %d, want 1", n)
	}
}

// A reverse proxy that only records server spans hands requests on to the next service without a
// client span, so Tempo's service graph has no call between them (drill F-06: nginx in front of the
// application). The traces source adds the call it read from the spans themselves.
func TestTracedProxyCallsWhatItHandsOnTo(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.telemetry.services = []telemetry.ServiceState{{Name: "web-proxy", Source: "traces"}, {Name: "web-app", Source: "traces"}, {Name: "db", Source: "traces"}}
	e.telemetry.edges = []telemetry.GraphEdge{{Client: "web-app", Server: "db", Rate: 1}}
	e.telemetry.handoffs = []telemetry.GraphEdge{{Client: "web-proxy", Server: "web-app"}, {Client: "web-app", Server: "db"}}
	e.mod.runTraces(ctx)
	calls := func(from, to string) int {
		return e.count(`SELECT count(*) FROM topology_edges x JOIN topology_nodes a ON a.id = x.from_id JOIN topology_nodes b ON b.id = x.to_id
		                 WHERE x.relation = 'calls' AND a.name = $1 AND b.name = $2`, from, to)
	}
	if calls("web-proxy", "web-app") != 1 || calls("web-app", "db") != 1 {
		t.Fatalf("calls proxy->app %d, app->db %d", calls("web-proxy", "web-app"), calls("web-app", "db"))
	}
}
