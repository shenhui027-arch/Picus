package discover

import (
	"testing"

	"picus/internal/edgeproto"
)

func TestComponentRoleLabels(t *testing.T) {
	for subtype, want := range map[string]string{
		"starrocks":               "StarRocks",
		"starrocks_fe":            "StarRocks FE",
		"hdfs_namenode":           "HDFS NameNode",
		"dolphinscheduler_worker": "DolphinScheduler worker",
		"kafka":                   "Kafka",
	} {
		if got := MiddlewareLabel(subtype); got != want {
			t.Errorf("MiddlewareLabel(%q) = %q, want %q", subtype, got, want)
		}
	}
}

func TestComponentRolesBeforePortPublication(t *testing.T) {
	cn, be := ctID('a'), ctID('b')
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			nsListen(cn, "netns:1", 8040, 10, "starrocks_be"),
			nsListen(cn, "netns:1", 9070, 10, "starrocks_be"),
			nsListen(be, "netns:2", 8040, 10, "starrocks_be"),
		},
		Containers: []edgeproto.Container{
			{ID: cn, Name: "compute", State: "running", Ports: []edgeproto.ContainerPort{{Protocol: "tcp", HostPort: 18040, ContainerPort: 8040}}},
			{ID: be, Name: "backend", State: "running"},
		},
	}
	o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
	for _, tc := range []struct{ key, subtype, name string }{
		{"tcp/18040", "starrocks_cn", "starrocks CN@DB-Host-07:18040"},
		{"tcp/8040/" + be, "starrocks_be", "starrocks BE@backend:8040"},
	} {
		got := byKey(t, o, KindMiddleware, tc.key)
		if got.Attrs[AttrSubtype] != tc.subtype || got.Name != tc.name {
			t.Errorf("key %s: %+v, want %s %q", tc.key, got, tc.subtype, tc.name)
		}
	}
}

func TestComponentMainPortKeepsExistingKeys(t *testing.T) {
	for _, tc := range []struct {
		process string
		ports   []uint16
		key     string
	}{
		{"com.starrocks.StarRocksFE", []uint16{9010, 9030, 8030}, "tcp/8030"},
		{"com.starrocks.StarRocksFE", []uint16{9010, 9030}, "tcp/9030"},
		{"starrocks_be", []uint16{8060, 8040, 9070}, "tcp/8040"},
		{"org.apache.doris.DorisFE", []uint16{8070, 8030, 9030}, "tcp/8030"},
		{"doris_be", []uint16{8060, 9040, 8040}, "tcp/8040"},
		{"org.apache.hadoop.hbase.master.HMaster", []uint16{15000, 16010, 16000}, "tcp/16000"},
		{"org.apache.hadoop.hbase.regionserver.HRegionServer", []uint16{15000, 16030, 16020}, "tcp/16020"},
		{"org.apache.rocketmq.namesrv.NamesrvStartup", []uint16{9000, 9876}, "tcp/9876"},
		{"org.apache.rocketmq.broker.BrokerStartup", []uint16{10909, 10912, 10911}, "tcp/10911"},
		{"org.apache.pulsar.PulsarBrokerStarter", []uint16{8080, 6650}, "tcp/6650"},
		{"clickhouse-server", []uint16{9009, 9000, 8123}, "tcp/8123"},
		{"mongod", []uint16{27017, 27019}, "tcp/27017"},
		{"mongod", []uint16{27018, 27016}, "tcp/27018"},
		{"mongos", []uint16{27018, 27017}, "tcp/27017"},
	} {
		seen := edgeproto.HostObservation{}
		for _, port := range tc.ports {
			seen.Listeners = append(seen.Listeners, listen(port, 10, tc.process))
		}
		nodes := nodesWhere(FromHost(dbHost, seen, nil), func(n Node) bool { return n.Kind == KindMiddleware })
		if len(nodes) != 1 || nodes[0].Key != tc.key {
			t.Errorf("%s on %v: %+v, want one instance with key %s", tc.process, tc.ports, nodes, tc.key)
		}
	}
}

func TestNewComponentMainPortPriority(t *testing.T) {
	const dataNode = "org.apache.hadoop.hdfs.server.datanode.DataNode"
	for _, tc := range []struct {
		ports []uint16
		want  string
	}{
		{[]uint16{9864, 9865, 9866, 7000}, "tcp/9866"},
		{[]uint16{9865, 9864, 7000}, "tcp/9864"},
		{[]uint16{7001, 7000}, "tcp/7000"},
	} {
		seen := edgeproto.HostObservation{}
		for _, port := range tc.ports {
			seen.Listeners = append(seen.Listeners, listen(port, 10, dataNode))
		}
		nodes := nodesWhere(FromHost(dbHost, seen, nil), func(n Node) bool { return n.Kind == KindMiddleware })
		if len(nodes) != 1 || nodes[0].Key != tc.want {
			t.Errorf("DataNode on %v: %+v, want one instance with key %s", tc.ports, nodes, tc.want)
		}
	}
}

func TestSubtypeFamilyComponentRoles(t *testing.T) {
	for family, subtypes := range map[string][]string{
		"starrocks":        {"starrocks_fe", "starrocks_be", "starrocks_cn"},
		"doris":            {"doris_fe", "doris_be", "doris_broker"},
		"dolphinscheduler": {"dolphinscheduler_master", "dolphinscheduler_worker", "dolphinscheduler_api", "dolphinscheduler_alert", "dolphinscheduler_standalone"},
		"clickhouse":       {"clickhouse_server", "clickhouse_keeper"},
		"hdfs":             {"hdfs_namenode", "hdfs_secondarynamenode", "hdfs_datanode", "hdfs_journalnode"},
		"yarn":             {"yarn_resourcemanager", "yarn_nodemanager"},
		"hbase":            {"hbase_hmaster", "hbase_regionserver"},
		"spark":            {"spark_master", "spark_worker", "spark_historyserver"},
		"flink":            {"flink_jobmanager", "flink_taskmanager", "flink_historyserver"},
		"rocketmq":         {"rocketmq_nameserver", "rocketmq_broker", "rocketmq_controller", "rocketmq_proxy"},
		"pulsar":           {"pulsar_broker", "pulsar_bookie", "pulsar_proxy", "pulsar_standalone"},
		"mongodb":          {"mongodb_mongod", "mongodb_configsvr", "mongodb_shardsvr", "mongodb_mongos"},
		"redis":            {"redis", "valkey", "keydb"},
		"redis-sentinel":   {"redis-sentinel"},
	} {
		for _, subtype := range subtypes {
			if got := SubtypeFamily(subtype); got != family {
				t.Errorf("SubtypeFamily(%q) = %q, want %q", subtype, got, family)
			}
		}
	}
}
