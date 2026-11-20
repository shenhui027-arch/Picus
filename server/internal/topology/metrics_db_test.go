package topology

import (
	"context"
	"testing"

	"picus/internal/edgeproto"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// The metrics source reads the hosts and instances the Edges found and stores what the exporters report.
func TestMetricsSourceStoresReplication(t *testing.T) {
	e := setup(t)
	seen := edgeproto.HostObservation{Listeners: []edgeproto.Listener{
		{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 10, Process: "mysqld"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 9104, PID: 11, Process: "mysqld_exporter"},
	}}
	for _, h := range []discover.ManagedHost{
		{DeviceID: 1, Name: "db-a", Interfaces: []edgeproto.Interface{{Name: "eth0", MAC: "52:54:00:00:00:01", Addrs: []string{"10.0.0.1/24"}, Up: true}}},
		{DeviceID: 2, Name: "db-b", Interfaces: []edgeproto.Interface{{Name: "eth0", MAC: "52:54:00:00:00:02", Addrs: []string{"10.0.0.2/24"}, Up: true}}},
	} {
		e.apply(discover.FromHost(h, seen, nil))
	}
	e.telemetry.relations = []telemetry.ExporterRelation{{Rule: "mysql_replica", Job: "mysql", Instance: "10.0.0.2:9104", PeerHost: "10.0.0.1", PeerPort: 3306}}
	e.mod.runMetrics(context.Background())
	if n := e.count(`SELECT count(*) FROM topology_edges x JOIN topology_nodes a ON a.id = x.from_id JOIN topology_nodes b ON b.id = x.to_id
		WHERE x.relation = 'depends_on' AND x.source = 'metrics' AND a.name = 'mysql@db-b:3306' AND b.name = 'mysql@db-a:3306'
		AND x.last_traffic_at IS NULL AND x.detail->>'via' = 'replication'`); n != 1 {
		t.Fatalf("replication edges = %d, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_runs WHERE source = 'metrics' AND ok`); n != 1 {
		t.Fatalf("metrics runs = %d", n)
	}
}
