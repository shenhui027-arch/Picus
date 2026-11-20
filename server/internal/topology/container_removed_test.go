package topology

import (
	"testing"

	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

// A container the runtime no longer lists (its full list holds stopped containers too) is gone:
// its node and the instance keyed by it go at once, with an audit row; a cut list removes nothing.
func TestDeletedContainerLeavesTheTopology(t *testing.T) {
	e := setup(t)
	const id = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	observe := func(seen edgeproto.HostObservation) {
		t.Helper()
		e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 5, Name: "box"}, seen, nil))
	}
	running := edgeproto.HostObservation{
		Listeners:  []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 7, Process: "redis-server", Container: id}},
		Containers: []edgeproto.Container{{ID: id, Name: "cache", Image: "redis:7", State: "running", Ports: []edgeproto.ContainerPort{}}},
	}
	observe(running)
	host := e.keyNode("device:5")
	if e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'container'`, host) != 1 ||
		e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'middleware' AND attrs->>'container_id' = $2`, host, id) != 1 {
		t.Fatal("the container and its instance are there")
	}
	// A cut list says nothing about what is missing from it.
	observe(edgeproto.HostObservation{Listeners: []edgeproto.Listener{}, Containers: []edgeproto.Container{}, Truncated: map[string]int{"containers": 3}})
	if e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'container'`, host) != 1 {
		t.Fatal("a truncated list removed a container")
	}
	observe(edgeproto.HostObservation{Listeners: []edgeproto.Listener{}, Containers: []edgeproto.Container{}})
	if e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind IN ('container', 'middleware')`, host) != 0 {
		t.Fatal("the deleted container and its instance stay")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.container_removed'`); n != 2 {
		t.Errorf("audits %d, want 2", n)
	}
}
