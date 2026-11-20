package topology

import (
	"context"
	"encoding/json"
	"testing"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// One round: the replica's connection to the primary becomes an instance link, and the links do
// not make the host observations forget what they found.
func TestRoundLinksInstancesAcrossEdges(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 1, Name: "db-a", Status: "online"}, {ID: 2, Name: "db-b", Status: "online"}}
	e.devices.list[0].Facts.Interfaces = []edgeproto.Interface{{Name: "eth0", MAC: "52:54:00:00:00:01", Addrs: []string{"10.0.0.1/24"}, Up: true}}
	e.devices.list[1].Facts.Interfaces = []edgeproto.Interface{{Name: "eth0", MAC: "52:54:00:00:00:02", Addrs: []string{"10.0.0.2/24"}, Up: true}}
	e.devices.call = func(_ context.Context, id int64, _ string, _ any) (json.RawMessage, error) {
		seen := edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 10, Process: "mysqld"},
				{Protocol: "tcp", Address: "0.0.0.0", Port: 9104, PID: 11, Process: "mysqld_exporter"}},
			Connections: []edgeproto.Connection{}, ARP: []edgeproto.ARPEntry{}, LLDP: []edgeproto.LLDPNeighbor{},
		}
		if id == 2 {
			seen.Connections = []edgeproto.Connection{{RemoteAddr: "10.0.0.1", RemotePort: 3306, PID: 10, Process: "mysqld", Count: 1}}
		}
		return json.Marshal(seen)
	}
	for range 2 {
		e.mod.round(context.Background(), true, false, false)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges x JOIN topology_nodes a ON a.id = x.from_id JOIN topology_nodes b ON b.id = x.to_id
		WHERE x.relation = 'talks_to' AND a.name = 'mysql@db-b:3306' AND b.name = 'mysql@db-a:3306' AND x.last_traffic_at IS NOT NULL`); n != 1 {
		rows, _ := e.pool.Query(context.Background(), `SELECT a.name || ' -' || x.relation || '-> ' || b.name FROM topology_edges x JOIN topology_nodes a ON a.id = x.from_id JOIN topology_nodes b ON b.id = x.to_id`)
		var all []string
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			all = append(all, s)
		}
		rows.Close()
		t.Fatalf("replica -> primary links = %d, want 1: %v", n, all)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'middleware'`); n != 2 {
		t.Fatalf("middleware nodes = %d, want both instances kept", n)
	}
	var g presenceGraph
	if code := e.do("GET", "/api/v1/topology/graph?containers=1", "viewer", nil, &g); code != 200 {
		t.Fatalf("graph: %d", code)
	}
	online := 0
	for _, edge := range g.Edges {
		if edge.Presence.State == presenceOnline {
			online++
		}
	}
	if online == 0 {
		t.Fatalf("no online edge in %+v", g.Edges)
	}
}
