package skilltool

import (
	"maps"
	"slices"
)

// Protocols shared by components and their native Edge drivers.
const (
	ProtocolRedis      = "redis"
	ProtocolMySQL      = "mysql"
	ProtocolPostgres   = "postgres"
	ProtocolKafka      = "kafka"
	ProtocolZooKeeper  = "zookeeper"
	ProtocolHTTP       = "http"
	ProtocolClickHouse = "clickhouse"
	ProtocolKeepalived = "keepalived"
	ProtocolSQLServer  = "sqlserver"
	ProtocolOracle     = "oracle"
	ProtocolMongoDB    = "mongodb"
	ProtocolEtcd       = "etcd"
	ProtocolRocketMQ   = "rocketmq"
)

const (
	ClientConfigKafka = "kafka-properties"
	ClientConfigMySQL = "mysql-defaults"

	HTTPAuthNone        = "none"
	HTTPAuthCredentials = "credentials"
	HTTPAuthBasic       = "basic"
	HTTPAuthAccessToken = "access-token"
	HTTPAuthToken       = "token"

	DockerSocket = "/var/run/docker.sock"
)

// ComponentInfo describes a registered component. Network components without a default address require registration.
type ComponentInfo struct {
	Name           string
	Protocol       string
	DefaultAddress string
	Local          bool // runs on the Edge host without a connection entry
	TLS            bool
	ClientConfig   string
	SQL            *SQLDialect
	HTTP           *HTTPSpec
	Traits         map[string][]string
	TraitAliases   map[string]map[string]string // trait key -> detected value -> compatible value
}

// SQLDialect supplies the grammar family and the component-specific system schemas and SHOW forms.
type SQLDialect struct {
	Family            string
	SystemSchemas     []string
	Show              []string
	DiagnosticShow    []string
	DiagnosticSchemas []string
	SystemTables      map[string][]string
	SystemVariables   []string // nil retains the dialect default, otherwise an explicit allowlist
	SideEffectTables  []string // uppercase qualified names or glob patterns
	SmallViews        []string // qualified, uppercase names of bounded diagnostic views
}

type HTTPSpec struct {
	Auth           string
	Routes         []HTTPRoute
	ProbePath      string
	ProbeFallbacks []string
	VersionPath    string
	VersionField   string // dot-separated JSON keys
	VersionPattern string // text response with one version capture
	VersionHeader  string // use this header as input to VersionPattern

	checkPath  func(string) bool
	checkQuery func(string, map[string]string) *Violation
}

// HTTPRoute permits literal and whole-segment placeholders, with anchored value patterns.
type HTTPRoute struct {
	Path     string
	Segments map[string]string
	Query    map[string]string
	Required []string
}

var componentRegistry = registerS2BComponents(registerObservabilityComponents(map[string]ComponentInfo{
	"sqlserver":        {Name: "sqlserver", Protocol: ProtocolSQLServer, TLS: true, Traits: map[string][]string{"hadr": {"0", "1"}, "agent": {"yes"}, "engine_edition": {"2", "3", "4", "5", "8"}}},
	"oracle":           {Name: "oracle", Protocol: ProtocolOracle, TLS: true, Traits: map[string][]string{"container": {"root", "pdb"}}},
	"mongodb":          {Name: "mongodb", Protocol: ProtocolMongoDB, TLS: true, Traits: map[string][]string{"mode": {"standalone", "replica", "mongos"}}},
	"etcd":             {Name: "etcd", Protocol: ProtocolEtcd, TLS: true, HTTP: &HTTPSpec{Auth: HTTPAuthToken}},
	"rocketmq":         {Name: "rocketmq", Protocol: ProtocolRocketMQ, TLS: true},
	ComponentKafka:     {Name: ComponentKafka, Protocol: ProtocolKafka, DefaultAddress: "127.0.0.1:9092", TLS: true, ClientConfig: ClientConfigKafka, Traits: map[string][]string{"mode": {"kraft", "zookeeper"}}},
	ComponentZooKeeper: {Name: ComponentZooKeeper, Protocol: ProtocolZooKeeper, DefaultAddress: "127.0.0.1:2181"},
	ComponentRedis: {Name: ComponentRedis, Protocol: ProtocolRedis, DefaultAddress: "127.0.0.1:6379", TLS: true, Traits: map[string][]string{
		"flavor": {"redis", "valkey"}, "role": {"master", "replica"}, "mode": {"standalone", "cluster"},
	}},
	ComponentMySQL: {Name: ComponentMySQL, Protocol: ProtocolMySQL, DefaultAddress: "127.0.0.1:3306", TLS: true, ClientConfig: ClientConfigMySQL,
		Traits:       map[string][]string{"flavor": {"mysql", "mariadb", "percona"}, "cluster": {"none", "galera", "group-replication"}},
		TraitAliases: map[string]map[string]string{"flavor": {"percona": "mysql"}}, SQL: &SQLDialect{
			Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA", "SYS"}, Show: mysqlShow,
			DiagnosticSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA", "SYS", "MYSQL"},
			SystemTables:      map[string][]string{"MYSQL": {"INNODB_TABLE_STATS", "INNODB_INDEX_STATS", "GTID_EXECUTED"}},
			SmallViews: []string{"INFORMATION_SCHEMA.GLOBAL_STATUS", "INFORMATION_SCHEMA.GLOBAL_VARIABLES",
				"PERFORMANCE_SCHEMA.GLOBAL_STATUS", "PERFORMANCE_SCHEMA.GLOBAL_VARIABLES",
				"PERFORMANCE_SCHEMA.REPLICATION_CONNECTION_CONFIGURATION", "PERFORMANCE_SCHEMA.REPLICATION_CONNECTION_STATUS",
				"PERFORMANCE_SCHEMA.REPLICATION_APPLIER_CONFIGURATION", "PERFORMANCE_SCHEMA.REPLICATION_APPLIER_STATUS"},
			DiagnosticShow: append(slices.Clone(mysqlShow), "ENGINE INNODB MUTEX", "BINARY LOGS", "MASTER LOGS", "PLUGINS", "ENGINES", "GRANTS", "OPEN TABLES", "REPLICA STATUS FOR CHANNEL '", "SLAVE STATUS FOR CHANNEL '", "GLOBAL VARIABLES", "VARIABLES", "SESSION STATUS LIKE '", "ALL REPLICAS STATUS", "ALL SLAVES STATUS", "BINARY LOG STATUS"),
		}},
	ComponentPostgres: {Name: ComponentPostgres, Protocol: ProtocolPostgres, DefaultAddress: "127.0.0.1:5432", TLS: true,
		Traits: map[string][]string{"role": {"primary", "standby"}}, SQL: &SQLDialect{
			Family: ProtocolPostgres, DiagnosticSchemas: []string{"INFORMATION_SCHEMA", "PG_CATALOG"},
			DiagnosticShow: []string{"ALL", "SERVER_VERSION", "SERVER_VERSION_NUM", "TRANSACTION_READ_ONLY",
				"DEFAULT_TRANSACTION_READ_ONLY", "SEARCH_PATH", "STATEMENT_TIMEOUT", "LOCK_TIMEOUT",
				"IDLE_IN_TRANSACTION_SESSION_TIMEOUT", "MAX_CONNECTIONS", "SHARED_BUFFERS", "WORK_MEM",
				"MAINTENANCE_WORK_MEM", "MAX_WAL_SIZE", "WAL_LEVEL", "SYNCHRONOUS_COMMIT", "SYNCHRONOUS_STANDBY_NAMES",
				"TIMEZONE", "SERVER_ENCODING", "CLIENT_ENCODING", "DATA_DIRECTORY"},
			SmallViews: []string{"PG_CATALOG.PG_SETTINGS", "PG_CATALOG.PG_STAT_REPLICATION", "PG_CATALOG.PG_STAT_WAL_RECEIVER",
				"PG_CATALOG.PG_STAT_BGWRITER", "PG_CATALOG.PG_STAT_CHECKPOINTER", "PG_CATALOG.PG_STAT_ARCHIVER", "PG_CATALOG.PG_STAT_WAL"},
		}},
	"tidb": {Name: "tidb", Protocol: ProtocolMySQL, TLS: true, ClientConfig: ClientConfigMySQL, SQL: &SQLDialect{
		Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA"},
		Show:              []string{"PROCESSLIST", "FULL PROCESSLIST", "STATUS", "GLOBAL STATUS", "STATUS LIKE '", "GLOBAL STATUS LIKE '", "VARIABLES LIKE '", "GLOBAL VARIABLES LIKE '", "VARIABLES", "GLOBAL VARIABLES", "CONFIG"},
		DiagnosticSchemas: []string{"INFORMATION_SCHEMA", "PERFORMANCE_SCHEMA", "METRICS_SCHEMA", "MYSQL"},
		SystemTables:      map[string][]string{"MYSQL": {"STATS_META", "TIDB_MDL_VIEW"}},
		SmallViews:        []string{"INFORMATION_SCHEMA.CLUSTER_INFO", "INFORMATION_SCHEMA.TIKV_STORE_STATUS"},
		DiagnosticShow:    []string{"PLACEMENT", "GRANTS", "PLUGINS", "ENGINES", "STATS_HEALTHY"},
	}},
	"starrocks": {Name: "starrocks", Protocol: ProtocolMySQL, TLS: true, ClientConfig: ClientConfigMySQL,
		Traits: map[string][]string{"mode": {"shared-nothing", "shared-data"}}, SQL: &SQLDialect{
			Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA"},
			Show:              []string{"BACKENDS", "FRONTENDS", "COMPUTE NODES", "BROKER", "PROCESSLIST", "FULL PROCESSLIST", "VARIABLES LIKE '", "GLOBAL VARIABLES LIKE '", "VARIABLES", "GLOBAL VARIABLES", "PROC '"},
			DiagnosticSchemas: []string{"INFORMATION_SCHEMA"},
			DiagnosticShow:    []string{"RUNNING QUERIES", "RESOURCE GROUPS ALL", "GRANTS"},
		}},
	"doris": {Name: "doris", Protocol: ProtocolMySQL, TLS: true, ClientConfig: ClientConfigMySQL,
		Traits: map[string][]string{"mode": {"shared-nothing", "shared-data"}}, SQL: &SQLDialect{
			Family: ProtocolMySQL, SystemSchemas: []string{"INFORMATION_SCHEMA"},
			Show:              []string{"BACKENDS", "FRONTENDS", "BROKER", "PROCESSLIST", "FULL PROCESSLIST", "VARIABLES LIKE '", "GLOBAL VARIABLES LIKE '", "VARIABLES", "GLOBAL VARIABLES", "PROC '"},
			DiagnosticSchemas: []string{"INFORMATION_SCHEMA"},
			DiagnosticShow:    []string{"GRANTS", "RESOURCES"},
		}},
	"proxysql": {Name: "proxysql", Protocol: ProtocolMySQL, TLS: true, SQL: &SQLDialect{
		Family: ProtocolMySQL, DiagnosticSchemas: []string{"STATS", "MONITOR"}, SystemVariables: []string{"VERSION"},
		SystemTables: map[string][]string{
			"STATS":   {"STATS_MYSQL_CONNECTION_POOL", "STATS_MYSQL_QUERY_DIGEST", "STATS_MYSQL_GLOBAL", "STATS_MYSQL_COMMANDS_COUNTERS"},
			"MONITOR": {},
		},
		SmallViews:       []string{"STATS.STATS_MYSQL_GLOBAL"},
		SideEffectTables: []string{"STATS.*_RESET", "STATS.*_RESET_V2"},
	}},
	"zookeeper-admin": {Name: "zookeeper-admin", Protocol: ProtocolHTTP, TLS: true, HTTP: &HTTPSpec{
		Auth: HTTPAuthNone, ProbePath: "/commands/ruok",
		Routes: []HTTPRoute{
			{Path: "/commands/{name}", Segments: map[string]string{
				"name": "^(monitor|mntr|server_stats|srvr|stats|stat|ruok|connections|cons|watch_summary|wchs|is_read_only|isro|configuration|conf|leader|voting_view|dirs)$",
			}},
		},
	}},
	"tidb-pd": {Name: "tidb-pd", Protocol: ProtocolHTTP, TLS: true, HTTP: &HTTPSpec{
		Auth: HTTPAuthCredentials, ProbePath: "/pd/api/v1/version",
		VersionPath: "/pd/api/v1/version", VersionField: "version",
		Routes: []HTTPRoute{
			{Path: "/pd/api/v1/version"},
			{Path: "/pd/api/v1/health"},
			{Path: "/pd/api/v1/members"},
			{Path: "/pd/api/v1/leader"},
			{Path: "/pd/api/v1/stores"},
			{Path: "/pd/api/v1/cluster/status"},
			{Path: "/pd/api/v1/cluster"},
			{Path: "/pd/api/v1/gc/safepoint"},
			{Path: "/pd/api/v1/region/id/{id}", Segments: map[string]string{"id": "^[0-9]{1,20}$"}},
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
}))

func init() {
	for _, info := range componentRegistry {
		checkHTTPComponent(info)
		if info.Protocol == ProtocolMySQL && info.Name != ComponentMySQL {
			info.SQL.DiagnosticShow = append(slices.Clone(info.SQL.Show), info.SQL.DiagnosticShow...)
		}
	}
}

func checkHTTPComponent(info ComponentInfo) {
	if info.Protocol != ProtocolHTTP {
		return
	}
	for _, path := range append([]string{info.HTTP.ProbePath, info.HTTP.VersionPath}, info.HTTP.ProbeFallbacks...) {
		if path != "" && checkHTTPRequest(info.HTTP, &HTTPRequest{Path: path}) != nil {
			panic("HTTP probe path is not allowed for " + info.Name + ": " + path)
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
