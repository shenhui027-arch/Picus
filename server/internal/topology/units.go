package topology

// Logical units (docs/设计/拓扑三视图重设计.md §1.4 B3): instances of one middleware family that
// form one thing to an operator — a Redis primary with its replicas and sentinels, a Kafka cluster,
// a ZooKeeper ensemble. Two unrelated PostgreSQL servers stay two units.
//
// Only hard evidence joins instances, and only the kinds the family declares in catalog Cluster:
//   - replication: a replication/primary-of relation between the instances (metrics or Edge);
//   - membership:  both belong to the same cluster node (e.g. the Kafka cluster from its metadata);
//   - peer_port:   a TCP connection between them on the family's peer port (Port use "peer");
//   - vip:         they share a VIP (keepalived) — later, B12.
// A unit is a connected component of those joins. No name or host-name guessing.
// The unit's key is "unit:<smallest instance node id>" so it stays stable while instances come and go.

// unit is one logical unit.
type unit struct {
	Key      string
	Family   string
	Members  []int64 // instance node ids, sorted
	Topology string  // single | primary_replica | cluster | split
}

// buildUnits groups the graph's middleware instances (keep limits them; nil = all) into units.
// Instances whose family declares no Cluster evidence, or with no joining evidence, are single units.
func buildUnits(g *graph, keep keepSet) []unit {
	return nil // TODO(codex)
}
