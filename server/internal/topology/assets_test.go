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
	a := newAssets(build(f.snap, staleAfter, true, false), nil, telemetry.PortChecker(sockets, nil), statusData{})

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
	if nodes := a.IncidentNodes(incidents.Incident{Service: "checkout", Labels: map[string]string{"instance": "db-01:9100"}}); !reflect.DeepEqual(nodes, map[int64]bool{1: false, 5: false}) {
		t.Errorf("incident names %v, want the host and the service", nodes)
	}
}

// Two independent placements of one service are evidence. Two unrelated listeners sharing
// a display name are not. Build both readings to exercise a rename across the snapshot TTL.
func TestAssetIncidentIdentity(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "host-a", 0)
	f.node(2, "host", "host-b", 0)
	f.snap.nodes[0].Attrs["device_id"] = float64(731)
	f.snap.nodes[1].Attrs["device_id"] = float64(732)
	f.node(3, "middleware", "cache", 1)
	f.node(4, "middleware", "cache", 2)
	f.snap.nodes[2].Attrs["port"] = 6379
	f.snap.nodes[3].Attrs["port"] = 6380
	f.node(5, "service", "checkout", 0)
	f.edge(11, 3, 1, "runs_on", nil, 0)
	f.edge(12, 4, 2, "runs_on", nil, 0)
	f.edge(13, 5, 1, "runs_on", nil, 0)
	f.edge(14, 5, 2, "runs_on", nil, 0)
	read := func() *Assets {
		return newAssets(build(f.snap, staleAfter, true, false), []aliasRow{{NodeID: 1, Value: "10.0.0.1"}, {NodeID: 2, Value: "2001:db8::2"}}, nil, statusData{})
	}
	a := read()
	check := func(service string, labels map[string]string, want map[int64]bool) {
		t.Helper()
		if got := a.IncidentNodes(incidents.Incident{Service: service, Labels: labels}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s %v got %v, want %v", service, labels, got, want)
		}
	}
	check("CACHE", map[string]string{"device": "731"}, map[int64]bool{1: false, 3: false})
	check("cache", map[string]string{"instance": "10.0.0.1:6379"}, map[int64]bool{1: false, 3: false})
	check("cache", nil, map[int64]bool{3: true, 4: true})
	check("cache", map[string]string{"device": "99999"}, map[int64]bool{3: true, 4: true})
	check("", map[string]string{"instance": "cache:6379"}, map[int64]bool{3: false})
	check("cache", map[string]string{"instance": "[2001:db8::2]:6380"}, map[int64]bool{2: false, 4: false})
	check("checkout", map[string]string{"device": "731"}, map[int64]bool{1: false, 5: false})
	check("checkout", nil, map[int64]bool{5: false})
	scope := a.IncidentScope(map[int64]string{2: "direct", 4: "runs_on", 5: "runs_on"})
	if !reflect.DeepEqual(scope.Names, []string{"2001:db8::2", "cache", "checkout", "host-b"}) || !reflect.DeepEqual(scope.Devices, []string{"732"}) {
		t.Fatalf("host B neighbourhood = %+v", scope)
	}
	detail, ok := a.ServiceByID(5)
	if !ok || len(detail.Hosts) != 2 {
		t.Fatalf("lost real service placements: %+v", detail.Hosts)
	}
	f.snap.nodes[3].Name = "renamed"
	a = read()
	check("cache", nil, map[int64]bool{3: false})
	check("cache", map[string]string{"device": "732"}, map[int64]bool{2: false})
}

// The endpoint belongs to the machine named in instance. Its port can resolve two listeners
// on that machine, but it says nothing about an independently named application service.
func TestAssetIncidentHostAndPortEvidence(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "host-a", 0)
	f.node(2, "host", "host-b", 0)
	f.snap.nodes[0].Attrs["device_id"] = float64(731)
	f.node(3, "middleware", "cache", 1)
	f.snap.nodes[2].Attrs["port"] = 6379
	f.node(4, "service", "checkout", 0)
	f.edge(10, 3, 1, "runs_on", nil, 0)
	f.edge(11, 4, 1, "runs_on", nil, 0)
	read := func() *Assets {
		return newAssets(build(f.snap, staleAfter, true, false), []aliasRow{{NodeID: 1, Value: "10.0.0.1"}, {NodeID: 2, Value: "/dev/sda"}}, nil, statusData{})
	}
	a := read()
	check := func(service string, labels map[string]string, want map[int64]bool) {
		t.Helper()
		got := a.IncidentNodes(incidents.Incident{Service: service, Labels: labels})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s %v got %v, want %v", service, labels, got, want)
		}
	}
	check("", map[string]string{"host": "host-a", "instance": "host-b:9100"}, map[int64]bool{1: true, 2: true})
	check("", map[string]string{"host": "host-a", "instance": "10.0.0.1:9100"}, map[int64]bool{1: false})
	check("", map[string]string{"device": "731", "instance": "cache:6399"}, map[int64]bool{1: false, 3: true})
	check("checkout", map[string]string{"instance": "host-a:9100"}, map[int64]bool{1: false, 4: false})

	// An explicit out-of-range ID is still device evidence. Never bind ParseInt's saturated
	// result to a real host, or silently turn the host hint into a confirmed match.
	check("cache", map[string]string{"device": "9223372036854775807", "host": "host-a"}, map[int64]bool{1: true, 3: true})
	a.incidentIndex.devices[9223372036854775807] = 2
	check("", map[string]string{"device": "9223372036854775807"}, map[int64]bool{2: false})
	check("cache", map[string]string{"device": "9223372036854775808", "host": "host-a"}, map[int64]bool{1: true, 3: true})
	check("", map[string]string{"device": "/dev/sda"}, map[int64]bool{2: false})

	f.node(5, "middleware", "cache", 1)
	f.snap.nodes[4].Attrs["port"] = 6380
	f.edge(12, 5, 1, "runs_on", nil, 0)
	a = read()
	check("cache", map[string]string{"instance": "host-a:6379"}, map[int64]bool{1: false, 3: false})
	check("cache", map[string]string{"instance": "10.0.0.1:6380"}, map[int64]bool{1: false, 5: false})
	check("cache", map[string]string{"instance": "host-a:9100"}, map[int64]bool{1: false, 3: true, 5: true})
	check("cache", map[string]string{"device": "731", "instance": "host-b:6380"}, map[int64]bool{1: false, 3: true, 5: true})
}

func TestAssetIncidentServiceScope(t *testing.T) {
	f := newFixture()
	for i, attrs := range []map[string]any{
		{"namespace": "store", "environment": "prod"},
		{"namespace": "store", "environment": "stage"},
		{"namespace": "sales", "environment": "prod"},
	} {
		f.node(int64(i+1), "service", "checkout", 0)
		f.snap.nodes[i].Attrs = attrs
	}
	a := newAssets(build(f.snap, staleAfter, true, false), nil, nil, statusData{})
	for _, tc := range []struct {
		labels map[string]string
		want   map[int64]bool
	}{
		{map[string]string{"service_namespace": "store", "namespace": "sales", "deployment_environment": "prod"}, map[int64]bool{1: false}},
		{map[string]string{"namespace": "STORE", "deployment_environment": " STAGE "}, map[int64]bool{2: false}},
		{map[string]string{"deployment_environment": "prod"}, map[int64]bool{1: true, 3: true}},
		{map[string]string{"service_namespace": "other"}, map[int64]bool{}},
		{nil, map[int64]bool{1: true, 2: true, 3: true}},
	} {
		if got := a.IncidentNodes(incidents.Incident{Service: "checkout", Labels: tc.labels}); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("scope %v got %v, want %v", tc.labels, got, tc.want)
		}
	}
}
