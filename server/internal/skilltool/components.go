package skilltool

import (
	"maps"
	"slices"
)

// Protocols shared by components and their native Edge drivers.
const (
	ProtocolRedis     = "redis"
	ProtocolMySQL     = "mysql"
	ProtocolPostgres  = "postgres"
	ProtocolKafka     = "kafka"
	ProtocolZooKeeper = "zookeeper"
	ProtocolHTTP      = "http"
)

const (
	ClientConfigKafka = "kafka-properties"
	ClientConfigMySQL = "mysql-defaults"

	HTTPAuthNone        = "none"
	HTTPAuthCredentials = "credentials"
)

// ComponentInfo describes a registered component. An empty DefaultAddress requires registration.
type ComponentInfo struct {
	Name           string
	Protocol       string
	DefaultAddress string
	TLS            bool
	ClientConfig   string
	SQL            *SQLDialect
	HTTP           *HTTPSpec
}

// SQLDialect supplies the grammar family and the component-specific system schemas and SHOW forms.
type SQLDialect struct {
	Family            string
	SystemSchemas     []string
	Show              []string
	DiagnosticShow    []string
	DiagnosticSchemas []string
	SystemTables      map[string][]string
}

type HTTPSpec struct {
	Auth         string
	Routes       []HTTPRoute
	ProbePath    string
	VersionPath  string
	VersionField string
	Prefixes     []string
	DenyPrefixes []string
	QueryValue   string
}

// HTTPRoute permits literal and whole-segment placeholders, with anchored value patterns.
type HTTPRoute struct {
	Path     string
	Segments map[string]string
	Query    map[string]string
}

var componentRegistry = map[string]ComponentInfo{
	ComponentKafka:     {Name: ComponentKafka, Protocol: ProtocolKafka, DefaultAddress: "127.0.0.1:9092", TLS: true, ClientConfig: ClientConfigKafka},
	ComponentZooKeeper: {Name: ComponentZooKeeper, Protocol: ProtocolZooKeeper, DefaultAddress: "127.0.0.1:2181"},
	ComponentRedis:     {Name: ComponentRedis, Protocol: ProtocolRedis, DefaultAddress: "127.0.0.1:6379", TLS: true},
	ComponentMySQL: {Name: ComponentMySQL, Protocol: ProtocolMySQL, DefaultAddress: "127.0.0.1:3306", TLS: true, ClientConfig: ClientConfigMySQL, SQL: &SQLDialect{
		Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA", "SYS"}, Show: mysqlShow,
		DiagnosticSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA", "SYS", "MYSQL"},
		SystemTables: map[string][]string{"MYSQL": {"INNODB_TABLE_STATS", "INNODB_INDEX_STATS", "GTID_EXECUTED"}},
		DiagnosticShow: append(slices.Clone(mysqlShow), "ENGINE INNODB MUTEX", "BINARY LOGS", "MASTER LOGS", "PLUGINS", "ENGINES", "GRANTS", "OPEN TABLES", "REPLICA STATUS FOR CHANNEL '", "SLAVE STATUS FOR CHANNEL '", "GLOBAL VARIABLES", "VARIABLES", "SESSION STATUS LIKE '", "ALL REPLICAS STATUS", "ALL SLAVES STATUS", "BINARY LOG STATUS"),
	}},
	ComponentPostgres: {Name: ComponentPostgres, Protocol: ProtocolPostgres, DefaultAddress: "127.0.0.1:5432", TLS: true, SQL: &SQLDialect{Family: ProtocolPostgres}},
	"tidb": {Name: "tidb", Protocol: ProtocolMySQL, TLS: true, ClientConfig: ClientConfigMySQL, SQL: &SQLDialect{
		Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA"},
		Show: []string{"PROCESSLIST", "FULL PROCESSLIST", "STATUS", "GLOBAL STATUS", "STATUS LIKE '", "GLOBAL STATUS LIKE '", "VARIABLES LIKE '", "GLOBAL VARIABLES LIKE '", "CONFIG"},
		DiagnosticSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA", "METRICS_SCHEMA", "MYSQL"},
		SystemTables: map[string][]string{"MYSQL": {"TIDB", "STATS_META"}},
		DiagnosticShow: []string{"PLACEMENT", "GRANTS", "PLUGINS", "ENGINES", "STATS_HEALTHY"},
	}},
	"starrocks": {Name: "starrocks", Protocol: ProtocolMySQL, TLS: true, ClientConfig: ClientConfigMySQL, SQL: &SQLDialect{
		Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA"},
		Show: []string{"BACKENDS", "FRONTENDS", "COMPUTE NODES", "BROKER", "PROCESSLIST", "FULL PROCESSLIST", "VARIABLES LIKE '", "GLOBAL VARIABLES LIKE '", "PROC '"},
		DiagnosticSchemas: []string{"INFORMATION_SCHEMA"},
		DiagnosticShow: []string{"RUNNING QUERIES", "RESOURCE GROUPS ALL", "GRANTS"},
	}},
	"doris": {Name: "doris", Protocol: ProtocolMySQL, TLS: true, ClientConfig: ClientConfigMySQL, SQL: &SQLDialect{
		Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA"},
		Show: []string{"BACKENDS", "FRONTENDS", "BROKER", "PROCESSLIST", "FULL PROCESSLIST", "VARIABLES LIKE '", "GLOBAL VARIABLES LIKE '", "PROC '"},
		DiagnosticSchemas: []string{"INFORMATION_SCHEMA"},
		DiagnosticShow: []string{"GRANTS", "RESOURCES"},
	}},
	"tidb-pd": {Name: "tidb-pd", Protocol: ProtocolHTTP, TLS: true, HTTP: &HTTPSpec{
		Auth: HTTPAuthCredentials, ProbePath: "/pd/api/v1/version",
		VersionPath: "/pd/api/v1/version", VersionField: "version",
		Prefixes: []string{"/pd/api/v1/"},
		DenyPrefixes: []string{"/pd/api/v1/admin", "/pd/api/v1/debug"},
		Routes: []HTTPRoute{
			{Path: "/pd/api/v1/version"},
			{Path: "/pd/api/v1/health"},
			{Path: "/pd/api/v1/members"},
			{Path: "/pd/api/v1/leader"},
			{Path: "/pd/api/v1/stores"},
			{Path: "/pd/api/v1/cluster/status"},
			{Path: "/pd/api/v1/config/schedule"},
			{Path: "/pd/api/v1/config/replicate"},
			{Path: "/pd/api/v1/schedulers"},
			{Path: "/pd/api/v1/operators"},
			{Path: "/pd/api/v1/hotspot/stores"},
			{Path: "/pd/api/v1/store/{id}", Segments: map[string]string{"id": "^[0-9]{1,20}$"}},
			{Path: "/pd/api/v1/hotspot/regions/{kind}", Segments: map[string]string{"kind": "^(read|write)$"}},
			{Path: "/pd/api/v1/regions/check/{state}", Segments: map[string]string{"state": "^(miss-peer|extra-peer|down-peer|pending-peer|offline-peer|empty-region|learner-peer|oversized-region|undersized-region)$"}},
		},
	}},
}

func init() {
	for _, info := range componentRegistry {
		if info.Protocol == ProtocolMySQL && info.Name != ComponentMySQL {
			info.SQL.DiagnosticShow = append(slices.Clone(info.SQL.Show), info.SQL.DiagnosticShow...)
		}
	}
}

// Components lists registered names in lexical order.
var Components = slices.Sorted(maps.Keys(componentRegistry))

// LookupComponent returns registry data, whose nested fields must be treated as read-only.
func LookupComponent(name string) (ComponentInfo, bool) {
	info, ok := componentRegistry[name]
	return info, ok
}
