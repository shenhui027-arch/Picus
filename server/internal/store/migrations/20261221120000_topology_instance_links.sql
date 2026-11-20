-- +goose Up
-- Instance links from the Edges' connections: talks_to (a process connects to another's listener)
-- and monitors (a collector scrapes or probes it), and the process nodes seen only through them.
ALTER TABLE topology_edges DROP CONSTRAINT topology_edges_relation_check;
ALTER TABLE topology_edges ADD CONSTRAINT topology_edges_relation_check
    CHECK (relation IN ('runs_on', 'belongs_to', 'connects', 'calls', 'depends_on', 'talks_to', 'monitors'));
ALTER TABLE topology_nodes DROP CONSTRAINT topology_nodes_kind_check;
ALTER TABLE topology_nodes ADD CONSTRAINT topology_nodes_kind_check
    CHECK (kind IN ('application', 'service', 'middleware', 'external', 'host', 'container', 'network_device', 'interface', 'cluster', 'workload', 'process'));

-- +goose Down
DELETE FROM topology_edges WHERE relation IN ('talks_to', 'monitors');
DELETE FROM topology_nodes WHERE kind = 'process';
ALTER TABLE topology_edges DROP CONSTRAINT topology_edges_relation_check;
ALTER TABLE topology_edges ADD CONSTRAINT topology_edges_relation_check
    CHECK (relation IN ('runs_on', 'belongs_to', 'connects', 'calls', 'depends_on'));
ALTER TABLE topology_nodes DROP CONSTRAINT topology_nodes_kind_check;
ALTER TABLE topology_nodes ADD CONSTRAINT topology_nodes_kind_check
    CHECK (kind IN ('application', 'service', 'middleware', 'external', 'host', 'container', 'network_device', 'interface', 'cluster', 'workload'));
