package discover

import (
	"testing"

	"picus/internal/edgeproto"
)

func TestRecognizeComponentProcesses(t *testing.T) {
	for _, tc := range []struct {
		process string
		port    int
		want    string
	}{
		{"com.starrocks.StarRocksFE", 40000, "starrocks_fe"},
		{"/opt/starrocks/STARROCKS_BE", 8040, "starrocks_be"},
		{"starrocks_be", 9070, "starrocks_cn"},
		{"org.apache.doris.DorisFE", 40000, "doris_fe"},
		{"doris_be", 40000, "doris_be"},
		{"org.apache.doris.broker.hdfs.BrokerBootstrap", 40000, "doris_broker"},
		{"org.apache.dolphinscheduler.server.master.MasterServer", 40000, "dolphinscheduler_master"},
		{"org.apache.dolphinscheduler.server.worker.WorkerServer", 40000, "dolphinscheduler_worker"},
		{"org.apache.dolphinscheduler.api.ApiApplicationServer", 40000, "dolphinscheduler_api"},
		{"org.apache.dolphinscheduler.alert.AlertServer", 40000, "dolphinscheduler_alert"},
		{"org.apache.dolphinscheduler.StandaloneServer", 40000, "dolphinscheduler_standalone"},
		{"org.apache.dolphinscheduler.server.StandaloneServer", 40000, "dolphinscheduler_standalone"},
		{"clickhouse-server", 40000, "clickhouse_server"},
		{"clickhouse-serv", 40000, "clickhouse_server"},
		{"clickhouse-keeper", 40000, "clickhouse_keeper"},
		{"clickhouse-keep", 40000, "clickhouse_keeper"},
		{"org.apache.hadoop.hdfs.server.namenode.NameNode", 40000, "hdfs_namenode"},
		{"org.apache.hadoop.hdfs.server.namenode.SecondaryNameNode", 40000, "hdfs_secondarynamenode"},
		{"org.apache.hadoop.hdfs.server.datanode.DataNode", 40000, "hdfs_datanode"},
		{"org.apache.hadoop.hdfs.qjournal.server.JournalNode", 40000, "hdfs_journalnode"},
		{"org.apache.hadoop.yarn.server.resourcemanager.ResourceManager", 40000, "yarn_resourcemanager"},
		{"org.apache.hadoop.yarn.server.nodemanager.NodeManager", 40000, "yarn_nodemanager"},
		{"org.apache.hadoop.hbase.master.HMaster", 40000, "hbase_hmaster"},
		{"org.apache.hadoop.hbase.regionserver.HRegionServer", 40000, "hbase_regionserver"},
		{"org.apache.spark.deploy.master.Master", 40000, "spark_master"},
		{"org.apache.spark.deploy.worker.Worker", 40000, "spark_worker"},
		{"org.apache.spark.deploy.history.HistoryServer", 40000, "spark_historyserver"},
		{"org.apache.flink.runtime.entrypoint.StandaloneSessionClusterEntrypoint", 40000, "flink_jobmanager"},
		{"org.apache.flink.container.entrypoint.StandaloneApplicationClusterEntryPoint", 40000, "flink_jobmanager"},
		{"org.apache.flink.kubernetes.entrypoint.KubernetesSessionClusterEntrypoint", 40000, "flink_jobmanager"},
		{"org.apache.flink.kubernetes.entrypoint.KubernetesApplicationClusterEntrypoint", 40000, "flink_jobmanager"},
		{"org.apache.flink.yarn.entrypoint.YarnSessionClusterEntrypoint", 40000, "flink_jobmanager"},
		{"org.apache.flink.yarn.entrypoint.YarnApplicationClusterEntryPoint", 40000, "flink_jobmanager"},
		{"org.apache.flink.runtime.taskexecutor.TaskManagerRunner", 40000, "flink_taskmanager"},
		{"org.apache.flink.kubernetes.taskmanager.KubernetesTaskExecutorRunner", 40000, "flink_taskmanager"},
		{"org.apache.flink.yarn.YarnTaskExecutorRunner", 40000, "flink_taskmanager"},
		{"org.apache.flink.runtime.webmonitor.history.HistoryServer", 40000, "flink_historyserver"},
		{"org.apache.rocketmq.namesrv.NamesrvStartup", 40000, "rocketmq_nameserver"},
		{"org.apache.rocketmq.broker.BrokerStartup", 40000, "rocketmq_broker"},
		{"org.apache.rocketmq.controller.ControllerStartup", 40000, "rocketmq_controller"},
		{"org.apache.rocketmq.proxy.ProxyStartup", 40000, "rocketmq_proxy"},
		{"org.apache.pulsar.PulsarBrokerStarter", 40000, "pulsar_broker"},
		{"org.apache.bookkeeper.server.Main", 40000, "pulsar_bookie"},
		{"org.apache.pulsar.proxy.server.ProxyServiceStarter", 40000, "pulsar_proxy"},
		{"org.apache.pulsar.PulsarStandaloneStarter", 40000, "pulsar_standalone"},
		{"mongod", 27017, "mongodb_mongod"},
		{"mongod", 27019, "mongodb_configsvr"},
		{"mongod", 27018, "mongodb_shardsvr"},
		{"mongos", 27017, "mongodb_mongos"},
	} {
		got := RecognizeListener(ListenerSignals{Process: tc.process, Port: tc.port})
		if got.Role != RoleMiddleware || got.Subtype != tc.want {
			t.Errorf("process %q on %d: %+v, want middleware %q", tc.process, tc.port, got, tc.want)
		}
	}
}

func TestRecognizeComponentImages(t *testing.T) {
	for _, tc := range []struct {
		image string
		port  int
		want  string
	}{
		{"starrocks/fe-ubuntu:3.3", 8030, "starrocks_fe"},
		{"starrocks/be-ubuntu:3.3", 8040, "starrocks_be"},
		{"starrocks/cn-ubuntu:3.3", 8040, "starrocks_cn"},
		{"registry.example.com:5000/apache/doris:fe-3.0@sha256:abcd", 8030, "doris_fe"},
		{"apache/doris:be-3.0", 8040, "doris_be"},
		{"apache/doris:broker-3.0", 8000, "doris_broker"},
		{"apache/doris:broker-3.0", 18000, "doris_broker"},
		{"apache/doris:latest", 8030, "doris"},
		{"apache/dolphinscheduler-master:3.2", 5678, "dolphinscheduler_master"},
		{"apache/dolphinscheduler-worker:3.2", 1234, "dolphinscheduler_worker"},
		{"apache/dolphinscheduler-api:3.2", 12345, "dolphinscheduler_api"},
		{"apache/dolphinscheduler-alert-server:3.2", 50052, "dolphinscheduler_alert"},
		{"apache/dolphinscheduler-standalone-server:3.2", 12345, "dolphinscheduler_standalone"},
		{"clickhouse/clickhouse-server:latest", 9000, "clickhouse_server"},
		{"clickhouse/clickhouse-keeper:latest", 9181, "clickhouse_keeper"},
		{"registry.example.com/mirror/clickhouse-keeper:latest", 9181, "clickhouse_keeper"},
		{"docker.io/library/mongo:8", 27017, "mongodb_mongod"},
	} {
		got := RecognizeListener(ListenerSignals{Process: "entrypoint", Image: tc.image, Port: tc.port})
		if got.Role != RoleMiddleware || got.Subtype != tc.want {
			t.Errorf("image %q on %d: %+v, want middleware %q", tc.image, tc.port, got, tc.want)
		}
	}
	for _, family := range []string{"starrocks", "doris", "clickhouse", "hbase", "kafka", "pulsar", "rocketmq", "mongodb", "dolphinscheduler", "hdfs", "yarn", "spark", "flink"} {
		if got := RecognizeListener(ListenerSignals{Image: family}); got.Subtype != family {
			t.Errorf("image %q: %+v, want family %q", family, got, family)
		}
	}
	if got := RecognizeListener(ListenerSignals{Image: "registry.example.com:5000/other:fe-3.0", Port: 8030}); got.Role != "" {
		t.Errorf("unrelated image and tag identified as %+v", got)
	}
	if got := RecognizeListener(ListenerSignals{Image: "starrocks/be-exporter:latest", Port: 8040}); got.Role != RoleCollector || got.Monitors != "starrocks" {
		t.Errorf("role image exporter identified as %+v", got)
	}
}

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

func TestFromHostComponentPortEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, process, image string
		ports                []uint16
		want                 string
	}{
		{"generic image with two matching ports", "java", "starrocks/allin1-ubuntu:3.3", []uint16{8030, 9030}, "starrocks_fe"},
		{"generic image with custom ports", "java", "starrocks/allin1-ubuntu:3.3", []uint16{18030, 19030}, "starrocks"},
		{"unique most defaults", "hdfs", "", []uint16{9868, 9866, 9864}, "hdfs_datanode"},
		{"single dedicated default", "hdfs", "", []uint16{9868}, "hdfs_secondarynamenode"},
		{"tie counts duplicate binds once", "starrocks", "", []uint16{8030, 8030, 8040}, "starrocks"},
		{"shared 8030", "starrocks", "", []uint16{8030}, "starrocks"},
		{"shared 8080", "spark", "", []uint16{8080}, "spark"},
		{"only custom ports", "starrocks", "", []uint16{18030, 19030}, "starrocks"},
		{"ports cannot name a family", "java", "", []uint16{8030, 9030}, ""},
		{"image outranks ports", "doris", "apache/doris:be-3.0", []uint16{8030, 9030}, "doris_be"},
		{"class outranks image and ports", "org.apache.doris.DorisFE", "apache/doris:be-3.0", []uint16{8040, 9060}, "doris_fe"},
		{"BE requires starlet evidence to become CN", "starrocks_be", "starrocks/cn-ubuntu:3.3", []uint16{8040, 9060}, "starrocks_be"},
		{"config port on the same process", "mongod", "mongo:8", []uint16{27017, 27019}, "mongodb_configsvr"},
		{"shard port on the same process", "mongod", "", []uint16{27017, 27018}, "mongodb_shardsvr"},
		{"conflicting MongoDB role ports", "mongod", "", []uint16{27017, 27018, 27019}, "mongodb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := edgeproto.HostObservation{}
			container := ""
			if tc.image != "" {
				container = ctID('a')
				seen.Containers = []edgeproto.Container{{ID: container, Name: "component", Image: tc.image, State: "running"}}
			}
			for _, port := range tc.ports {
				l := listen(port, 10, tc.process)
				l.Container = container
				seen.Listeners = append(seen.Listeners, l)
			}
			o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
			nodes := nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })
			if tc.want == "" {
				if len(nodes) != 0 {
					t.Fatalf("unexpected middleware: %+v", nodes)
				}
				return
			}
			if len(nodes) != 1 || nodes[0].Attrs[AttrSubtype] != tc.want {
				t.Fatalf("middleware %+v, want one %s instance", nodes, tc.want)
			}
		})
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
