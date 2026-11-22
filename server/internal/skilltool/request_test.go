package skilltool

import (
	"slices"
	"testing"
)

func TestCheckSQLRequests(t *testing.T) {
	tests := []struct{ component, statement, rule string }{
		{"mysql", "SELECT * FROM information_schema.processlist", ""},
		{"mysql", "SELECT p.id FROM information_schema.processlist p JOIN performance_schema.threads t ON p.id = t.processlist_id", ""},
		{"mysql", "SELECT (SELECT count(*) FROM information_schema.tables WHERE table_schema = 'shop') AS n", ""},
		{"mysql", "WITH a AS (SELECT id FROM information_schema.processlist), b AS (SELECT id FROM a) SELECT id FROM b", ""},
		{"mysql", "EXPLAIN SELECT * FROM performance_schema.threads", ""},
		{"mysql", "SELECT 1 UNION SELECT id FROM information_schema.processlist", ""},
		{"mysql", "SHOW REPLICA STATUS", ""},
		{"mysql", "SHOW SLAVE STATUS", ""},
		{"mysql", "SHOW REPLICA STATUS FOR CHANNEL 'replica-1'", ""},
		{"mysql", "SHOW GLOBAL STATUS LIKE 'Threads%'", ""},
		{"mysql", "SELECT VERSION()", ""},
		{"mysql", "SELECT @@version", ""},
		{"mysql", "SELECT * FROM mysql.innodb_table_stats", ""},
		{"mysql", "SELECT * FROM shop.orders", "sql.source"},
		{"mysql", "SELECT * FROM orders", "sql.source"},
		{"mysql", "SELECT * FROM mysql.user", "sql.source"},
		{"mysql", "SELECT * FROM mysql.slave_master_info", "sql.source"},
		{"mysql", "WITH a AS (SELECT * FROM a) SELECT * FROM a", "sql.source"},
		{"mysql", "SELECT 1 FROM (WITH hidden AS (SELECT 1) SELECT * FROM hidden) x JOIN hidden ON 1=1", "sql.source"},
		{"mysql", "DELETE FROM information_schema.x", "sql.kind"},
		{"mysql", "SELECT 1; DROP TABLE x", "sql.syntax"},
		{"mysql", "SELECT sleep(10)", "sql.function"},
		{"mysql", "SELECT other.safe()", "sql.function"},
		{"mysql", "SELECT unregistered_function()", "sql.function"},
		{"mysql", "SELECT * FROM information_schema.tables INTO OUTFILE '/tmp/x'", "sql.kind"},
		{"mysql", "EXPLAIN ANALYZE SELECT 1", "sql.kind"},
		{"mysql", "SELECT /*+ x */ 1", "sql.syntax"},
		{"mysql", "SELECT @a := 1", "sql.syntax"},
		{"mysql", "SELECT * FROM information_schema.processlist FOR UPDATE", "sql.kind"},
		{"tidb", "SELECT * FROM metrics_schema.tidb_query_duration", ""},
		{"tidb", "SELECT * FROM mysql.stats_meta", ""},
		{"tidb", "SELECT * FROM mysql.tidb_mdl_view LIMIT 5", "sql.source"},
		{"tidb", "SELECT job_id, db_name, table_name, session_id, txnstart FROM mysql.tidb_mdl_view LIMIT 5", "sql.source"},
		{"tidb", "SELECT * FROM mysql.tidb LIMIT 5", "sql.source"},
		{"tidb", "SHOW STATS_HEALTHY", ""},
		{"tidb", "SELECT NEXT VALUE FOR mysql.stats_meta", "sql.function"},
		{"starrocks", "SELECT * FROM information_schema.tables LIMIT 20", ""},
		{"starrocks", "SHOW COMPUTE NODES", ""},
		{"starrocks", "SHOW RUNNING QUERIES", ""},
		{"starrocks", "SELECT * FROM performance_schema.threads", "sql.source"},
		{"doris", "SHOW PROC '/statistic'", ""},
		{"doris", "SHOW RESOURCES", ""},
		{"doris", "SHOW RUNNING QUERIES", "sql.kind"},
		{"doris", "SELECT * FROM mysql.stats_meta", "sql.source"},
		{"postgres", "SELECT pid FROM pg_catalog.pg_stat_activity WHERE pid <> pg_backend_pid()", ""},
		{"postgres", "SELECT name FROM pg_catalog.pg_file_settings", ""},
		{"postgres", "SELECT * FROM information_schema.columns WHERE table_schema = 'public'", ""},
		{"postgres", "SELECT * FROM pg_stat_new_diagnostic", ""},
		{"postgres", "WITH s AS (SELECT pid FROM pg_stat_activity) SELECT s.pid FROM s JOIN pg_locks p ON s.pid = p.pid", ""},
		{"postgres", "SELECT * FROM (SELECT pid FROM pg_stat_activity) AS s", ""},
		{"postgres", "SELECT CASE WHEN true THEN pg_catalog.version() ELSE 'unknown' END", ""},
		{"postgres", "EXPLAIN (VERBOSE, COSTS OFF) SELECT * FROM pg_locks", ""},
		{"postgres", "EXPLAIN VERBOSE SELECT 1", ""},
		{"postgres", "SHOW ALL", ""},
		{"postgres", "SHOW server_version", ""},
		{"postgres", "SHOW unregistered_setting", "sql.kind"},
		{"postgres", "SELECT query FROM pg_stat_statements LIMIT 20", ""},
		{"postgres", "SELECT * FROM accounts", "sql.source"},
		{"postgres", "SELECT * FROM app.pg_stat_activity", "sql.source"},
		{"postgres", "SELECT * FROM pg_catalog.pg_authid", "sql.source"},
		{"postgres", "SELECT * FROM pg_catalog.pg_statistic", "sql.source"},
		{"postgres", "SELECT * FROM pg_catalog.pg_stat_activity a, accounts b", "sql.source"},
		{"postgres", "SELECT * FROM pg_stat_activity JOIN (SELECT * FROM app.orders) s ON TRUE", "sql.source"},
		{"postgres", "SELECT 1 WHERE EXISTS (SELECT 1 FROM app.orders)", "sql.source"},
		{"postgres", "SELECT * FROM pg_stat_activity, pg_stat_get_activity(1)", "sql.source"},
		{"postgres", "SELECT public.version()", "sql.function"},
		{"postgres", "SELECT pg_read_file('pg_hba.conf')", "sql.function"},
		{"postgres", "SELECT 1::app.custom_type", "sql.function"},
		{"postgres", "EXPLAIN (ANALYZE FALSE) SELECT 1", "sql.kind"},
		{"postgres", "WITH a AS (DELETE FROM pg_locks) SELECT 1", "sql.kind"},
		{"postgres", "SELECT * INTO tmp FROM pg_locks", "sql.kind"},
		{"postgres", "SELECT * FROM pg_locks FOR NO KEY UPDATE", "sql.kind"},
		{"postgres", "SELECT * FROM pg_locks FOR SHARE", "sql.kind"},
		{"postgres", "SET work_mem = '1MB'", "sql.kind"},
		{"postgres", "SELECT $$value$$", "sql.syntax"},
	}
	for _, tt := range tests {
		t.Run(tt.component+"/"+tt.statement, func(t *testing.T) {
			assertRequestRule(t, tt.component, Request{SQL: &SQLRequest{Statement: tt.statement}}, tt.rule)
		})
	}
}

func TestCheckOtherRequests(t *testing.T) {
	for _, args := range [][]string{
		{"info"}, {"INFO", "Replication"}, {"CONFIG", "GET", "maxmemory"}, {"LATENCY", "HISTOGRAM", "set", "mget"},
		{"ACL", "LOG", "32"}, {"COMMANDLOG", "GET", "32", "large-request"}, {"CLUSTER", "LINKS"},
		{"SLOWLOG", "GET", "128"}, {"SLOWLOG", "GET"}, {"LATENCY", "HISTORY", "command"}, {"ACL", "CAT", "read"}, {"MEMORY", "MALLOC-STATS"},
	} {
		assertRequestRule(t, "redis", Request{Redis: args}, "")
	}
	for _, args := range [][]string{{"GET", "secret"}, {"memory", "usage", "key"}, {"OBJECT", "idletime", "key"}} {
		assertRequestRule(t, "redis", Request{Redis: args}, "redis.business_key")
	}
	for _, args := range [][]string{{"CONFIG", "SET", "x", "1"}, {"CONFIG", "GET", "*"}, {"CONFIG", "GET", "requirepass"}, {"ACL", "LIST"}, {"COMMANDLOG", "GET", "1", "other"}, {"ACL", "GETUSER", "x"}, {"FLUSHALL"}} {
		assertRequestRule(t, "redis", Request{Redis: args}, "redis.command")
	}
	for _, args := range [][]string{
		{"KEYS", "*"}, {"SCAN", "0"}, {"HSCAN", "data", "0"}, {"SSCAN", "data", "0"}, {"ZSCAN", "data", "0"},
		{"MONITOR"}, {"DEBUG", "OBJECT", "data"}, {"SUBSCRIBE", "data"}, {"PSUBSCRIBE", "*"}, {"SSUBSCRIBE", "data"},
		{"SYNC"}, {"PSYNC", "?", "-1"}, {"SLOWLOG", "GET", "129"}, {"ACL", "LOG", "33"},
	} {
		assertRequestRule(t, "redis", Request{Redis: args}, "redis.expensive")
	}
	for _, tt := range []struct {
		kind   string
		params map[string]string
		rule   string
	}{
		{"group_lag", map[string]string{"group": "a-1"}, ""},
		{"describe_group", nil, "kafka.param"},
		{"log_dirs", map[string]string{"broker": "25", "topic": "_topic"}, ""},
		{"broker_configs", map[string]string{"broker": "-1"}, "kafka.param"},
		{"broker_metadata", map[string]string{"topic": "a"}, "kafka.param"},
		{"describe_quorum", map[string]string{"view": "replication"}, ""},
		{"list_topics", map[string]string{"internal": "1"}, "kafka.param"},
		{"delete_topic", nil, "kafka.type"},
		{"fetch", nil, "kafka.type"}, {"read_messages", nil, "kafka.type"},
	} {
		assertRequestRule(t, "kafka", Request{Kafka: &KafkaRequest{Type: tt.kind, Params: tt.params}}, tt.rule)
	}
	assertRequestRule(t, "zookeeper", Request{FourLetter: "mntr"}, "")
	assertRequestRule(t, "zookeeper", Request{FourLetter: "srst"}, "zookeeper.word")
	assertRequestRule(t, "zookeeper", Request{FourLetter: "mntr", Redis: []string{"PING"}}, "request.protocol")
	assertRequestRule(t, "mysql", Request{Redis: []string{"PING"}}, "request.protocol")
	assertRequestRule(t, "tidb-pd", Request{HTTP: &HTTPRequest{Path: "/pd/api/v1/store/12"}}, "")
	assertRequestRule(t, "tidb-pd", Request{HTTP: &HTTPRequest{Path: "/pd/api/v1/custom"}}, "http.path")
	assertRequestRule(t, "tidb-pd", Request{HTTP: &HTTPRequest{Path: "/pd/api/v1/store/12", Query: map[string]string{"q": "a-b:1"}}}, "http.path")
	for _, path := range []string{"/health", "/pd/api/v1/admin/foo", "/pd/api/v1/debug", "/pd/api/v1/./admin", "/pd/api/v1/a/../debug", "/pd/api/v1/%64ebug", "/pd/api/v1//regions", "/pd/api/v1/stores?q=1"} {
		assertRequestRule(t, "tidb-pd", Request{HTTP: &HTTPRequest{Path: path}}, "http.path")
	}
	assertRequestRule(t, "tidb-pd", Request{HTTP: &HTTPRequest{Path: "/pd/api/v1/stores", Query: map[string]string{"q": "x&y"}}}, "http.path")
}

func assertRequestRule(t *testing.T, component string, r Request, rule string) {
	t.Helper()
	got := CheckRequest(component, r)
	if rule == "" && got == nil || rule != "" && got != nil && got.Rule == rule && RuleHint(rule) != "" {
		return
	}
	t.Fatalf("%s request %+v: violation %+v, want rule %q", component, r, got, rule)
}

func TestSQLRequestLimits(t *testing.T) {
	for _, tc := range []struct {
		component, statement string
		catalog, blocked     bool
	}{
		{"mysql", "SELECT * FROM information_schema.tables", false, true},
		{"mysql", "SELECT * FROM information_schema.tables WHERE table_schema = 'shop'", false, false},
		{"mysql", "SELECT * FROM information_schema.partitions LIMIT 100", false, false},
		{"mysql", "SELECT * FROM information_schema.files", false, true},
		{"mysql", "SELECT * FROM information_schema.processlist", false, false},
		{"mysql", "SELECT VERSION()", true, false},
		{"mysql", "SELECT * FROM performance_schema.global_status", true, false},
		{"mysql", "SELECT * FROM information_schema.processlist", true, true},
		{"mysql", "SELECT * FROM (SELECT * FROM information_schema.processlist LIMIT 5) p", true, true},
		{"mysql", "SELECT * FROM information_schema.processlist LIMIT 20", true, false},
		{"tidb", "SELECT * FROM information_schema.cluster_info", true, false},
		{"tidb", "SELECT job_id, db_name, table_name, session_id, txnstart FROM mysql.tidb_mdl_view LIMIT 5", true, false},
		{"starrocks", "SELECT * FROM information_schema.tables", true, true},
		{"doris", "SELECT * FROM information_schema.tables LIMIT 20", true, false},
		{"postgres", "SELECT * FROM information_schema.tables", false, true},
		{"postgres", "SELECT * FROM information_schema.tables WHERE table_schema = 'public'", false, false},
		{"postgres", "SELECT * FROM information_schema.columns LIMIT ALL", false, true},
		{"postgres", "SELECT * FROM pg_catalog.pg_class LIMIT 20", false, false},
		{"postgres", "SELECT * FROM pg_attribute OFFSET 0", false, true},
		{"postgres", "SELECT * FROM (SELECT * FROM pg_class) c WHERE c.relname = 'x'", false, true},
		{"postgres", "SELECT * FROM pg_settings", true, false},
		{"postgres", "SELECT * FROM pg_stat_activity WHERE pid = 123", true, true},
		{"postgres", "SELECT * FROM pg_stat_activity LIMIT NULL", true, true},
		{"postgres", "SELECT * FROM pg_stat_activity LIMIT 1 OFFSET 0", true, false},
	} {
		t.Run(tc.component+"/"+tc.statement, func(t *testing.T) {
			r := Request{SQL: &SQLRequest{Statement: tc.statement}}
			check := CheckRequest
			if tc.catalog {
				check = CheckOperationRequest
			}
			got := check(tc.component, r)
			if tc.blocked && (got == nil || got.Rule != "sql.limit") || !tc.blocked && got != nil {
				t.Fatalf("catalog=%v, want blocked=%v, got %v", tc.catalog, tc.blocked, got)
			}
		})
	}
}

func TestPostgresExtensionSources(t *testing.T) {
	for _, tc := range []struct {
		statement string
		sources   []string
	}{
		{"SELECT queryid FROM extensions.pg_stat_statements LIMIT 20", []string{"extensions.pg_stat_statements"}},
		{"SELECT stats_reset FROM PUBLIC.pg_stat_statements_info", []string{"public.pg_stat_statements_info"}},
		{"SELECT queryid FROM pg_stat_statements", []string{"pg_catalog.pg_stat_statements"}},
		{"WITH pg_stat_statements AS (SELECT 1 AS queryid) SELECT queryid FROM pg_stat_statements", nil},
	} {
		got, violation := PostgresExtensionSources(tc.statement)
		if violation != nil || !slices.Equal(got, tc.sources) {
			t.Errorf("%s: sources=%v, violation=%v", tc.statement, got, violation)
		}
	}
	for _, statement := range []string{
		"SELECT * FROM sales.pg_stat_activity",
		"SELECT * FROM sales.pg_stat_statements_shadow",
		"SELECT * FROM sales.pg_authid",
	} {
		if v := CheckRequest("postgres", Request{SQL: &SQLRequest{Statement: statement}}); v == nil || v.Rule != "sql.source" {
			t.Errorf("%s: got %v, want sql.source", statement, v)
		}
	}
}

func TestCatalogShowColumns(t *testing.T) {
	r := Request{SQL: &SQLRequest{Statement: "SHOW REPLICA STATUS", Columns: "Replica_IO_Running,Last_IO_Errno"}}
	if v := CheckOperationRequest("mysql", r); v != nil {
		t.Fatal(v)
	}
	if v := CheckRequest("mysql", r); v == nil {
		t.Fatal("diagnostic accepted catalog SHOW columns")
	}
	r.SQL.Columns = "*"
	if v := CheckOperationRequest("mysql", r); v == nil {
		t.Fatal("catalog SHOW accepted an invalid column pattern")
	}
	r.SQL.Columns = "readonly_flag"
	r.SQL.Statement = "SELECT 1 AS readonly_flag"
	if v := CheckOperationRequest("mysql", r); v == nil {
		t.Fatal("catalog SELECT accepted SHOW columns")
	}
}

func TestRedisDiagnosticSideEffects(t *testing.T) {
	for _, args := range [][]string{
		{"SLOWLOG", "RESET"}, {"LATENCY", "RESET"}, {"CONFIG", "RESETSTAT"},
		{"ACL", "LOG", "RESET"}, {"MEMORY", "PURGE"}, {"CLIENT", "KILL", "12"},
		{"HOTKEYS", "START"}, {"HOTKEYS", "STOP"}, {"HOTKEYS", "RESET"},
	} {
		assertRequestRule(t, "redis", Request{Redis: args}, "request.side_effect")
	}
	for _, args := range [][]string{
		{"CLIENT", "LIST", "TYPE", "normal"}, {"CLIENT", "LIST", "TYPE", "master"},
		{"CLIENT", "LIST", "TYPE", "replica"}, {"CLIENT", "LIST", "TYPE", "pubsub"}, {"CLIENT", "LIST", "TYPE", "primary"},
		{"INFO", "errorstats"}, {"INFO", "keysizes"}, {"INFO", "threads"}, {"INFO", "latencystats"},
	} {
		assertRequestRule(t, "redis", Request{Redis: args}, "")
	}
	for _, args := range [][]string{
		{"LATENCY", "HISTOGRAM"}, {"INFO", "everything"}, {"INFO", "modules"}, {"CLIENT", "LIST", "TYPE", "other"},
	} {
		assertRequestRule(t, "redis", Request{Redis: args}, "redis.command")
	}
	assertRequestRule(t, "zookeeper", Request{FourLetter: "crst"}, "zookeeper.word")
	assertRequestRule(t, "postgres", Request{SQL: &SQLRequest{Statement: "SELECT pg_stat_reset()"}}, "sql.function")
}

func TestProxySQLDialect(t *testing.T) {
	for _, statement := range []string{
		"SELECT hostgroup, srv_host, srv_port, status, ConnUsed, ConnFree, ConnOK, ConnERR, MaxConnUsed, Queries, Latency_us FROM stats.stats_mysql_connection_pool ORDER BY hostgroup, srv_host LIMIT 200",
		"SELECT hostgroup, schemaname, username, digest, substr(digest_text, 1, 200) AS digest_text, count_star, sum_time, max_time, sum_rows_sent FROM stats.stats_mysql_query_digest ORDER BY sum_time DESC LIMIT 30",
		"SELECT variable_name, variable_value FROM stats.stats_mysql_global WHERE variable_name IN ('ProxySQL_Uptime','Questions','Slow_queries','Client_Connections_connected','Server_Connections_connected','ConnPool_get_conn_success','ConnPool_get_conn_failure')",
		"SELECT command, total_time_us, total_cnt, cnt_100ms, cnt_500ms, cnt_1s, cnt_5s, cnt_10s, cnt_infs FROM stats.stats_mysql_commands_counters ORDER BY total_time_us DESC LIMIT 50",
		"SELECT hostgroup FROM stats_mysql_connection_pool LIMIT 20",
	} {
		if v := CheckOperationRequest("proxysql", Request{SQL: &SQLRequest{Statement: statement}}); v != nil {
			t.Errorf("refused %q: %v", statement, v)
		}
	}
	for _, table := range []string{"main.mysql_users", "runtime_mysql_users", "global_variables", "stats.stats_mysql_processlist", "stats_mysql_connection_pool"} {
		assertRequestRule(t, "proxysql", Request{SQL: &SQLRequest{Statement: "SELECT * FROM " + table}}, "sql.source")
	}
	for table, rule := range map[string]string{"stats_mysql_processlist": "sql.source", "stats_mysql_query_digest_reset": "request.side_effect"} {
		if v := CheckOperationRequest("proxysql", Request{SQL: &SQLRequest{Statement: "SELECT * FROM " + table + " LIMIT 1"}}); v == nil || v.Rule != rule {
			t.Errorf("%s: expected %s, got %v", table, rule, v)
		}
	}
	for _, table := range []string{"stats.stats_mysql_query_digest_reset", "stats.stats_mysql_connection_pool_reset", "stats_mysql_query_digest_reset", "stats.stats_mysql_errors_reset"} {
		assertRequestRule(t, "proxysql", Request{SQL: &SQLRequest{Statement: "SELECT * FROM " + table}}, "request.side_effect")
	}
}
