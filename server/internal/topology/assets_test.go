package topology

import (
	"reflect"
	"testing"

	"picus/internal/incidents"
	"picus/internal/telemetry"
)

// A middleware instance found by its listener is alive while the Edge still sees the port, down once
// it is gone, and one known only from traces has no machine to ask: unknown, never "up".
func TestMiddlewareInstances(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "db-01", 0)
	f.snap.nodes[0].Attrs["device_id"] = float64(5)
	f.node(2, "middleware", "mysql@db-01:3306", 1)
	f.snap.nodes[1].Key = "mysql"
	f.snap.nodes[1].Attrs = map[string]any{"scope": "host", "protocol": "tcp", "port": 3306}
	f.node(3, "middleware", "redis@db-01:6379", 1)
	f.snap.nodes[2].Key = "redis"
	f.snap.nodes[2].Attrs = map[string]any{"scope": "host", "protocol": "tcp", "listen_ports": []int{6379}}
	f.node(4, "middleware", "orders-db", 0)
	f.node(5, "service", "checkout", 0)
	f.edge(10, 2, 1, "runs_on", map[string]any{"via": "listen", "process": "mysqld"}, 0)
	f.edge(11, 3, 1, "runs_on", map[string]any{"via": "listen", "process": "redis-server"}, 0)
	f.edge(12, 5, 4, "depends_on", map[string]any{"via": "trace"}, 0)
	f.edge(13, 5, 1, "runs_on", map[string]any{"via": "trace"}, 0)

	sockets := []telemetry.HostSockets{{DeviceID: 5, Host: "db-01", Names: []string{"db-01"}, Fresh: true,
		Listeners: []telemetry.Socket{{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, Process: "mysqld"}}}}
	a := &Assets{g: build(f.snap, staleAfter, true, false), check: telemetry.PortChecker(sockets, nil)}

	got := map[string]string{}
	for _, m := range a.Middleware() {
		got[m.Name] = m.Liveness + "/" + m.LivenessReason + "/" + m.Process
		if m.Name == "orders-db" && (m.Host != nil || len(m.Dependents) != 1 || m.Dependents[0].Name != "checkout") {
			t.Errorf("orders-db: host %v, dependents %v", m.Host, m.Dependents)
		}
	}
	want := map[string]string{"mysql@db-01:3306": "up//mysqld", "redis@db-01:6379": "down//redis-server", "orders-db": "unknown/no_host/"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("liveness = %v, want %v", got, want)
	}
	if host, ok := a.HostNode(5); !ok || host.ID != 1 {
		t.Errorf("HostNode(5) = %+v, %v", host, ok)
	}
	if nodes := a.IncidentNodes(incidents.Incident{Service: "checkout", Labels: map[string]string{"instance": "db-01:9100"}}); !reflect.DeepEqual(nodes, []int64{1, 5}) {
		t.Errorf("incident names %v, want the host and the service", nodes)
	}
}
