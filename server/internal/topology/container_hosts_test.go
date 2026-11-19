package topology

import (
	"context"
	"encoding/json"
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
