package discover

import (
	"path"
	"strings"
)

// middlewareProcess maps a listening process to the middleware it is.
type middlewareProcess struct {
	process string // lower case
	prefix  bool   // match names that start with process (Linux truncates comm to 15 bytes)
	subtype string
	label   string // how the console names the subtype
}

// middlewareTable is matched against the process that owns a listening socket. Exact names are
// tried first, then prefixes, longest first.
//
// The match is by process name only, never by port. A JVM's process is always "java": the Edge
// names it after the main class or jar its command line runs ("kafka.Kafka"), and the well-known
// middleware classes are listed below; any other Java service stays unrecognized.
// Guessing from the port (9092, 2181, 9200) would label any Java service that happens to use one
// as that middleware, and a wrong node in the topology is worse than a missing one: missing is
// visible as missing, wrong is believed.
var middlewareTable = []middlewareProcess{
	{process: "mysqld", subtype: "mysql", label: "MySQL"},
	{process: "mariadbd", subtype: "mariadb", label: "MariaDB"},
	{process: "postgres", subtype: "postgresql", label: "PostgreSQL"},
	{process: "postmaster", subtype: "postgresql", label: "PostgreSQL"},
	{process: "pgbouncer", subtype: "pgbouncer", label: "PgBouncer"},
	{process: "sqlservr", subtype: "sqlserver", label: "SQL Server"},
	{process: "tnslsnr", subtype: "oracle", label: "Oracle"},
	{process: "redis-server", prefix: true, subtype: "redis", label: "Redis"},
	{process: "redis-sentinel", prefix: true, subtype: "redis-sentinel", label: "Redis Sentinel"},
	{process: "valkey-server", prefix: true, subtype: "valkey", label: "Valkey"},
	{process: "keydb-server", prefix: true, subtype: "keydb", label: "KeyDB"},
	{process: "memcached", subtype: "memcached", label: "Memcached"},
	{process: "mongod", subtype: "mongodb", label: "MongoDB"},
	{process: "mongos", subtype: "mongodb", label: "MongoDB"},
	{process: "kafka", prefix: true, subtype: "kafka", label: "Kafka"},
	{process: "zookeeper", prefix: true, subtype: "zookeeper", label: "ZooKeeper"},
	{process: "rabbitmq-server", prefix: true, subtype: "rabbitmq", label: "RabbitMQ"},
	{process: "beam.smp", subtype: "rabbitmq", label: "RabbitMQ"},
	{process: "nats-server", prefix: true, subtype: "nats", label: "NATS"},
	{process: "etcd", subtype: "etcd", label: "etcd"},
	{process: "elasticsearch", prefix: true, subtype: "elasticsearch", label: "Elasticsearch"},
	{process: "opensearch", prefix: true, subtype: "opensearch", label: "OpenSearch"},
	{process: "clickhouse-server", subtype: "clickhouse", label: "ClickHouse"},
	{process: "clickhouse", prefix: true, subtype: "clickhouse", label: "ClickHouse"},
	{process: "influxd", subtype: "influxdb", label: "InfluxDB"},
	{process: "tidb-server", subtype: "tidb", label: "TiDB"},
	{process: "minio", subtype: "minio", label: "MinIO"},
	{process: "nginx", subtype: "nginx", label: "Nginx"},
	{process: "haproxy", subtype: "haproxy", label: "HAProxy"},
	{process: "envoy", subtype: "envoy", label: "Envoy"},
	{process: "traefik", subtype: "traefik", label: "Traefik"},
	{process: "httpd", subtype: "apache", label: "Apache HTTP Server"},
	{process: "apache2", subtype: "apache", label: "Apache HTTP Server"},
	{process: "starrocks_be", subtype: "starrocks", label: "StarRocks"},
	{process: "doris_be", subtype: "doris", label: "Apache Doris"},
	{process: "pulsar", prefix: true, subtype: "pulsar", label: "Apache Pulsar"},
	// A JVM goes by the main class (or jar) it runs; see edgeproto.Listener.
	{process: "kafka.kafka", subtype: "kafka", label: "Kafka"},
	{process: "org.apache.zookeeper.server.quorum.quorumpeermain", subtype: "zookeeper", label: "ZooKeeper"},
	{process: "org.apache.zookeeper.server.zookeeperservermain", subtype: "zookeeper", label: "ZooKeeper"},
	{process: "org.elasticsearch.bootstrap.elasticsearch", subtype: "elasticsearch", label: "Elasticsearch"},
	{process: "org.opensearch.bootstrap.opensearch", subtype: "opensearch", label: "OpenSearch"},
	{process: "org.apache.cassandra.service.cassandradaemon", subtype: "cassandra", label: "Cassandra"},
	{process: "com.starrocks.starrocksfe", subtype: "starrocks", label: "StarRocks"},
	{process: "org.apache.doris.dorisfe", subtype: "doris", label: "Apache Doris"},
	{process: "org.apache.hadoop.hbase.master.hmaster", subtype: "hbase", label: "HBase"},
	{process: "org.apache.hadoop.hbase.regionserver.hregionserver", subtype: "hbase", label: "HBase"},
	{process: "org.apache.rocketmq.namesrv.namesrvstartup", subtype: "rocketmq", label: "RocketMQ"},
	{process: "org.apache.rocketmq.broker.brokerstartup", subtype: "rocketmq", label: "RocketMQ"},
	{process: "org.apache.pulsar.pulsarstandalonestarter", subtype: "pulsar", label: "Apache Pulsar"},
	{process: "org.apache.pulsar.pulsarbrokerstarter", subtype: "pulsar", label: "Apache Pulsar"},
	{process: "activemq.jar", subtype: "activemq", label: "ActiveMQ"},
	{process: "nacos-server.jar", subtype: "nacos", label: "Nacos"},
}

// MiddlewareForProcess says which middleware a process is, by its name (case does not matter; a
// path and a ".exe" suffix are ignored). ok is false for a process it does not recognize.
func MiddlewareForProcess(process string) (subtype, label string, ok bool) {
	p := strings.ToLower(strings.TrimSpace(process))
	p = path.Base(strings.ReplaceAll(p, `\`, "/"))
	p = strings.TrimSuffix(p, ".exe")
	if p == "" || p == "." || p == "/" {
		return "", "", false
	}
	for _, m := range middlewareTable {
		if !m.prefix && p == m.process {
			return m.subtype, m.label, true
		}
	}
	best := -1
	for i, m := range middlewareTable {
		if m.prefix && strings.HasPrefix(p, m.process) && (best < 0 || len(m.process) > len(middlewareTable[best].process)) {
			best = i
		}
	}
	if best < 0 {
		return "", "", false
	}
	return middlewareTable[best].subtype, middlewareTable[best].label, true
}

// MiddlewareLabel is the display name of a middleware subtype ("mysql" -> "MySQL"), or the
// subtype itself when the table does not know it.
func MiddlewareLabel(subtype string) string {
	for _, m := range middlewareTable {
		if m.subtype == subtype {
			return m.label
		}
	}
	return subtype
}
