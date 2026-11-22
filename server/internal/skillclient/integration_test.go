//go:build linux

package skillclient

// Disposable fixtures configured by tools/skill-clients-it.sh:
// PICUS_IT_REDIS6_ADDR, PICUS_IT_REDIS_ADDR (7), PICUS_IT_REDIS_PASSWORD,
// PICUS_IT_REDIS_TLS_ADDR, PICUS_IT_REDIS_CA (PEM path, SAN redis-tls).
// PICUS_IT_MYSQL57_ADDR, PICUS_IT_MYSQL_ADDR (8.4), PICUS_IT_MYSQL_USER,
// PICUS_IT_MYSQL_PASSWORD, PICUS_IT_MYSQL_CA (8.4 CA PEM path).
// PICUS_IT_POSTGRES13_ADDR, PICUS_IT_POSTGRES_ADDR (16), PICUS_IT_POSTGRES_USER,
// PICUS_IT_POSTGRES_PASSWORD.
// PICUS_IT_KAFKA_ZK_ADDR (3.7), PICUS_IT_KAFKA_ADDR (KRaft 3.9),
// PICUS_IT_KAFKA_SASL_ADDR, PICUS_IT_KAFKA_SASL_USER, PICUS_IT_KAFKA_SASL_PASSWORD.
// PICUS_IT_ZOOKEEPER_ADDR, PICUS_IT_TIDB_ADDR, PICUS_IT_TIDB_USER (no password),
// PICUS_IT_PD_ADDR (TiDB and PD 7.5).
// PICUS_IT_MYSQL_ROOT_PASSWORD, PICUS_IT_POSTGRES_ROOT_USER, PICUS_IT_POSTGRES_ROOT_PASSWORD.
// Redis fixture administration uses PICUS_IT_REDIS_PASSWORD (Redis 7 needs enable-debug-command yes).
// PICUS_IT_REDIS6_CLUSTER_ADDR, PICUS_IT_REDIS7_CLUSTER_ADDR (optional, require the same Redis password).
// PICUS_IT_STARROCKS_ADDR and PICUS_IT_DORIS_ADDR (disposable, root with no password).
// PICUS_IT_RECORD (optional Markdown table rows file).
// Kafka fixtures allow seeding picus-it and committing offsets for picus-it-group.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"

	"picus/internal/skillops"
	"picus/internal/skilltool"
)

func itEnv(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Skipf("%s is not set", name)
	}
	return value
}

func itCA(t *testing.T, name string) []byte {
	t.Helper()
	ca, err := os.ReadFile(itEnv(t, name))
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func itDriver(t *testing.T, component string) Driver {
	t.Helper()
	driver, _, ok := DriverFor(component)
	if !ok {
		t.Fatalf("no driver for %s", component)
	}
	return driver
}

func itProbe(t *testing.T, target *Target, want Kind) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
	defer cancel()
	label, err := itDriver(t, target.Component).Probe(ctx, target)
	if want != "" {
		requireKind(t, err, want)
		return
	}
	raw := target.ProbedVersion()
	_, hasVersion := skilltool.DetectedVersion(target.Component, raw.Raw, raw.Traits)
	if err != nil || label == "" || (!hasVersion && (target.Info.HTTP == nil || target.Info.HTTP.VersionPath != "")) {
		t.Fatalf("%s probe: label=%q, version=%q, error=%v", target.Component, label, raw.Raw, err)
	}
}

func itVersion(t *testing.T, target *Target, series, flavor string) Detected {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
	defer cancel()
	raw, err := itDriver(t, target.Component).Version(ctx, target)
	version, ok := skilltool.DetectedVersion(target.Component, raw.Raw, raw.Traits)
	if err != nil || raw.Raw == "" || !ok || (flavor != "" && !slices.Contains(slices.Collect(maps.Values(version.Traits)), flavor)) {
		t.Fatalf("%s version=%q (want series %q, flavor %q), error=%v", target.Component, raw.Raw, series, flavor, err)
	}
	if series != "" && !version.Matches(">="+series) {
		t.Fatalf("%s version=%q, expected at least %s", target.Component, raw.Raw, series)
	}
	if series != "" && target.Component != "kafka" && !version.Matches("<"+seriesCeiling(series)) {
		t.Fatalf("%s version=%q, expected series %s", target.Component, raw.Raw, series)
	}
	return raw
}

func seriesCeiling(series string) string {
	parts := strings.Split(series, ".")
	last := len(parts) - 1
	value, _ := strconv.Atoi(parts[last])
	parts[last] = strconv.Itoa(value + 1)
	return strings.Join(parts, ".")
}

var itExpectedFields = map[string][]string{
	"doris.load_jobs":                      {"job_id", "state", "progress", "type", "create_time"},
	"starrocks.global_queries":             {"QueryId", "ExecTime", "MemoryUsage"},
	"mysql.replication_workers":            {"channel_name", "worker_id", "service_state", "last_error_number"},
	"mysql.galera_status":                  {"wsrep_cluster_status", "wsrep_ready", "wsrep_local_state_comment", "wsrep_flow_control_paused"},
	"mysql.group_members":                  {"member_state", "member_host", "member_port"},
	"mysql.group_member_stats":             {"count_transactions_in_queue", "count_conflicts_detected"},
	"mysql.replication_connection":         {"channel_name", "last_heartbeat_timestamp", "count_received_heartbeats"},
	"postgres.bgwriter":                    {"buffers_clean", "maxwritten_clean", "buffers_alloc", "stats_reset"},
	"postgres.io":                          {"backend_type", "object", "context", "reads", "fsyncs"},
	"postgres.database_stats":              {"datname", "deadlocks", "temp_bytes", "stats_reset"},
	"postgres.wal_receiver":                {"status", "written_lsn", "flushed_lsn", "last_msg_receipt_time"},
	"postgres.xmin_holders":                {"pid", "backend_xmin", "xmin_age"},
	"postgres.slot_xmin_holders":           {"slot_name", "catalog_xmin", "xmin_age"},
	"postgres.prepared_xacts":              {"transaction", "prepared", "prepared_age"},
	"postgres.statement_digests":           {"queryid", "calls", "total_ms", "mean_ms"},
	"proxysql.connection_pool":             {"hostgroup", "srv_host", "status", "ConnUsed", "ConnERR", "Latency_us"},
	"proxysql.query_digest":                {"hostgroup", "digest", "digest_text", "sum_time", "count_star"},
	"proxysql.global":                      {"variable_name", "variable_value", "ProxySQL_Uptime"},
	"proxysql.commands":                    {"command", "total_time_us", "total_cnt", "cnt_1s"},
	"redis.error_stats":                    {"# Errorstats"},
	"redis.key_sizes":                      {"# Keysizes"},
	"redis.io_threads":                     {"# Threads"},
	"redis.client_list_by_type":            {"id=", "addr=", "cmd="},
	"redis.latency_history":                {},
	"redis.acl_log":                        {},
	"redis.commandlog":                     {},
	"redis.latency_doctor":                 {},
	"redis.memory_doctor":                  {},
	"redis.cluster_shards":                 {"slots", "nodes"},
	"redis.cluster_links":                  {},
	"kafka.group_list":                     {"type=", "state="},
	"kafka.topic_elr":                      {"Partition:", "Leader:", "Replicas:", "Isr:"},
	"kafka.finalized_features":             {},
	"zookeeper.dirs":                       {"datadir_size:", "logdir_size:"},
	"zookeeper-admin.admin_command":        {"\"command\"", "\"error\":null"},
	"zookeeper-admin.dirs":                 {"\"command\"", "\"error\":null", "\"datadir_size\"", "\"logdir_size\""},
	"tidb.mdl_blockers":                    {"job_id", "session_id", "start_time"},
	"tidb.long_transactions":               {"instance", "id", "state", "start_time", "mem_buffer_bytes"},
	"tidb.statements_summary":              {"digest", "exec_count", "sum_latency"},
	"tidb-pd.pd_gc_safepoint":              {"service_gc_safe_points"},
	"starrocks.compactions":                {"StartTime", "FinishTime"},
	"starrocks.be_compactions":             {"be_id", "candidates_num", "candidate_max_score"},
	"starrocks.partition_compaction_score": {"partition_name", "max_cs"},
	"starrocks.tablet_schedules":           {"tablet_id", "schedule_reason", "src_be_id", "dest_be_id"},
	"starrocks.routine_load_jobs":          {"id", "state", "current_task_num"},
	"doris.compute_groups":                 {},
	"doris.routine_load_jobs":              {"job_id", "state", "current_task_num", "lag"},
	"doris.workload_groups":                {"name", "max_concurrency", "max_queue_size", "queue_timeout"},
	"mysql.replica_status":                 {"Replica_IO_Running", "Replica_SQL_Running", "Last_IO_Errno"},
	"mysql.processlist":                    {"id", "command", "elapsed_seconds", "state"},
	"mysql.lock_waits":                     {"waiting_pid", "blocking_pid", "wait_seconds"},
	"mysql.global_status":                  {"variable_name", "Threads_connected", "Threads_running", "Max_used_connections", "Connection_errors_max_connections", "Slow_queries"},
	"mysql.buffer_pool":                    {"Innodb_buffer_pool_read_requests", "Innodb_buffer_pool_reads", "Innodb_buffer_pool_wait_free", "Innodb_buffer_pool_pages_dirty"},
	"mysql.settings":                       {"variable_name", "variable_value", "max_connections", "log_error"},
	"mysql.deadlocks":                      {"metric", "lock_deadlocks", "deadlocks", "status"},
	"mysql.statement_digests":              {"digest", "calls", "total_us", "max_us"},
	"mysql.tablespace_summary":             {"tablespace_count", "file_bytes", "allocated_bytes"},
	"mysql.mariadb_tablespaces":            {"tablespace_count", "file_bytes", "allocated_bytes"},
	"postgres.activity":                    {"pid", "state", "wait_event_type", "xact_age", "query_age"},
	"postgres.lock_waits":                  {"pid", "blocked_by", "wait_event", "query_age"},
	"postgres.replication":                 {"state", "sync_state", "replay_lag_bytes"},
	"postgres.settings":                    {"name", "setting", "unit", "source", "max_connections", "max_wal_size", "autovacuum"},
	"postgres.connections":                 {"connections", "active", "idle_in_transaction", "max_connections"},
	"postgres.statement_extension":         {"installed", "schema_name", "extension_version"},
	"postgres.replication_slots":           {"slot_name", "active", "restart_lsn", "retained_wal_bytes"},
	"postgres.vacuum_stats":                {"schemaname", "relname", "n_dead_tup", "last_autovacuum"},
	"postgres.vacuum_progress":             {"pid", "phase", "heap_blks_total", "heap_blks_scanned"},
	"postgres.checkpoints":                 {"timed", "requested", "write_ms", "sync_ms", "written_buffers"},
	"postgres.wal_archive":                 {"archived_count", "failed_count", "last_failed_time", "stats_reset"},
	"postgres.wal_generation":              {"wal_records", "wal_bytes", "wal_buffers_full", "stats_reset"},
	"redis.info":                           {},
	"redis.slowlog":                        {"duration_us=", "cmd=", "client="},
	"redis.client_list":                    {"id=", "addr=", "idle=", "omem=", "obl=", "oll="},
	"redis.role":                           {"role=", "offset="},
	"redis.latency":                        {"command"},
	"redis.command_latency":                {"latency_percentiles_usec_"},
	"redis.memory_stats":                   {"total.allocated", "overhead.total", "dataset.bytes"},
	"redis.settings":                       {},
	"redis.cluster_mode":                   {"cluster_enabled:"},
	"redis.cluster_health":                 {"cluster_state:", "cluster_slots_assigned:", "cluster_slots_fail:"},
	"redis.cluster_nodes":                  {"myself"},
	"kafka.consumer_group_describe":        {"CURRENT-OFFSET", "LOG-END-OFFSET", "LAG", "CLIENT-ID"},
	"kafka.consumer_group_state":           {"STATE", "#MEMBERS", "COORDINATOR"},
	"kafka.topic_describe":                 {"Partition:", "Leader:", "Replicas:", "Isr:"},
	"kafka.under_replicated_partitions":    {"Partition:", "Isr:"},
	"kafka.offline_partitions":             {"Partition:", "Leader:"},
	"kafka.under_min_isr":                  {"Partition:", "Isr:"},
	"kafka.broker_list":                    {"BROKER", "ADDRESS", "RACK", "CONTROLLER"},
	"kafka.topic_configs":                  {"CONFIG", "SOURCE", "cleanup.policy", "retention.ms", "min.insync.replicas"},
	"kafka.log_dirs":                       {"broker=", "dir=", "error=", "size=", "partitions="},
	"kafka.quorum_status":                  {"LeaderId:", "LeaderEpoch:", "HighWatermark:", "CurrentVoters:"},
	"zookeeper.four_letter":                {},
	"tidb.cluster_info":                    {"type", "instance", "version", "start_time"},
	"tidb.store_status":                    {"store_id", "store_state_name", "available", "leader_count", "region_count", "last_heartbeat_ts"},
	"tidb.processlist":                     {"instance", "id", "elapsed_seconds", "state"},
	"tidb.lock_waits":                      {"trx_id", "current_holding_trx_id", "sql_digest"},
	"tidb.deadlocks":                       {"deadlock_id", "occur_time", "retryable", "try_lock_trx_id", "trx_holding_lock", "instance"},
	"tidb.slow_queries":                    {"instance", "time", "digest", "query_time", "wait_time", "backoff_time", "succ"},
	"tidb.ddl_jobs":                        {"job_id", "job_type", "schema_state", "state", "start_time", "end_time"},
	"tidb.resource_groups":                 {"name", "ru_per_sec", "burstable"},
	"tidb-pd.pd_stores":                    {"\"count\"", "\"stores\""},
	"tidb-pd.pd_members":                   {"\"members\"", "\"leader\""},
	"tidb-pd.pd_health":                    {"\"name\"", "\"health\""},
	"tidb-pd.pd_hotspot":                   {"\"as_peer\"", "\"as_leader\""},
	"tidb-pd.pd_region_check":              {"\"count\""},
	"tidb-pd.pd_schedule":                  {"\"leader-schedule-limit\"", "\"region-schedule-limit\"", "\"replica-schedule-limit\""},
	"tidb-pd.pd_schedulers":                {"balance-region-scheduler"},
	"starrocks.backends":                   {"BackendId", "Alive", "LastHeartbeat", "TabletNum", "MaxDiskUsedPct"},
	"starrocks.frontends":                  {"Role", "ReplayedJournalId", "Alive"},
	"starrocks.tablet_health":              {"TabletNum", "UnhealthyTabletNum", "ReplicaNum"},
	"starrocks.compute_nodes":              {"ComputeNodeId", "Alive", "LastHeartbeat"},
	"starrocks.running_queries":            {"QueryId", "ResourceGroupId", "State"},
	"starrocks.load_jobs":                  {"job_id", "type", "state", "progress", "create_time"},
	"starrocks.processlist":                {"Id", "Command", "Time", "State"},
	"doris.backends":                       {"BackendId", "Alive", "LastHeartbeat", "TabletNum", "MaxDiskUsedPct"},
	"doris.frontends":                      {"Role", "IsMaster", "Alive"},
	"doris.tablet_health":                  {"TabletNum", "UnhealthyTabletNum", "ReplicaNum"},
	"doris.active_queries":                 {"query_id", "query_status", "workload_group_id"},
	"doris.processlist":                    {"Id", "Command", "Time", "State"},
}

var itEnumArguments = map[string]string{
	"zookeeper-admin.admin_command": "name",
	"redis.info":                    "section",
	"redis.settings":                "name",
	"zookeeper.four_letter":         "word",
	"tidb-pd.pd_hotspot":            "kind",
	"tidb-pd.pd_region_check":       "state",
}

var itArgumentFields = map[string][]string{
	"redis.info/server":          {"redis_version"},
	"redis.info/clients":         {"connected_clients", "blocked_clients"},
	"redis.info/memory":          {"used_memory", "used_memory_rss", "maxmemory"},
	"redis.info/persistence":     {"rdb_last_bgsave_status", "aof_enabled", "aof_last_bgrewrite_status", "aof_last_write_status"},
	"redis.info/stats":           {"evicted_keys", "rejected_connections", "latest_fork_usec"},
	"redis.info/replication":     {"role", "connected_slaves"},
	"redis.info/cpu":             {"used_cpu_sys"},
	"redis.info/keyspace":        {"# Keyspace"},
	"redis.info/commandstats":    {"cmdstat_"},
	"zookeeper.four_letter/mntr": {"zk_server_state", "zk_avg_latency", "zk_outstanding_requests", "zk_num_alive_connections", "zk_znode_count", "zk_watch_count", "zk_approximate_data_size"},
	"zookeeper.four_letter/srvr": {"Mode:", "Zxid:"},
	"zookeeper.four_letter/stat": {"Mode:", "Zxid:", "Connections:"},
	"zookeeper.four_letter/ruok": {"imok"},
	"zookeeper.four_letter/cons": {"queued=", "recved=", "sent="},
	"zookeeper.four_letter/wchs": {"connections watching", "watches"},
	"zookeeper.four_letter/conf": {"clientPort=", "tickTime="},
	"zookeeper.four_letter/isro": {"rw"},
}

var itAllowsEmpty = map[string]bool{
	"doris.load_jobs":                      true,
	"starrocks.global_queries":             true,
	"mysql.replication_workers":            true,
	"mysql.replication_connection":         true,
	"postgres.io":                          true,
	"postgres.xmin_holders":                true,
	"postgres.slot_xmin_holders":           true,
	"postgres.prepared_xacts":              true,
	"redis.error_stats":                    true,
	"redis.client_list_by_type":            true,
	"redis.latency_history":                true,
	"redis.acl_log":                        true,
	"redis.commandlog":                     true,
	"redis.cluster_links":                  true,
	"kafka.finalized_features":             true,
	"tidb.mdl_blockers":                    true,
	"tidb.long_transactions":               true,
	"tidb.statements_summary":              true,
	"starrocks.compactions":                true,
	"starrocks.tablet_schedules":           true,
	"starrocks.routine_load_jobs":          true,
	"starrocks.partition_compaction_score": true,
	"doris.compute_groups":                 true,
	"doris.routine_load_jobs":              true,
	"proxysql.query_digest":                true,
	"proxysql.commands":                    true,
	"mysql.replica_status":                 true,
	"mysql.processlist":                    true,
	"mysql.lock_waits":                     true,
	"mysql.statement_digests":              true,
	"mysql.mariadb_tablespaces":            true,
	"postgres.activity":                    true,
	"postgres.lock_waits":                  true,
	"postgres.replication":                 true,
	"postgres.replication_slots":           true,
	"postgres.vacuum_stats":                true,
	"postgres.vacuum_progress":             true,
	"redis.slowlog":                        true,
	"redis.latency":                        true,
	"redis.command_latency":                true,
	"kafka.under_replicated_partitions":    true,
	"kafka.offline_partitions":             true,
	"kafka.under_min_isr":                  true,
	"tidb.store_status":                    true,
	"tidb.processlist":                     true,
	"tidb.lock_waits":                      true,
	"tidb.deadlocks":                       true,
	"tidb.slow_queries":                    true,
	"tidb.ddl_jobs":                        true,
	"starrocks.compute_nodes":              true,
	"starrocks.running_queries":            true,
	"starrocks.load_jobs":                  true,
	"starrocks.processlist":                true,
	"doris.active_queries":                 true,
	"doris.processlist":                    true,
}

func runITOperations(t *testing.T, target func() *Target, raw Detected, overrides map[string]string) {
	t.Helper()
	component := target().Component
	ops := skillops.Ops(component)
	if len(ops) == 0 {
		t.Fatalf("no operations for %s", component)
	}
	for _, op := range ops {
		t.Run(op.Name, func(t *testing.T) {
			tool := op.Tool()
			input := make(map[string]any)
			var enumValues []string
			enumName := itEnumArguments[op.ID]
			for _, param := range tool.Params {
				switch {
				case param.Name == enumName:
					enumValues = param.Values
				case param.Name == "group":
					input[param.Name] = "picus-it-group"
				case param.Name == "topic":
					input[param.Name] = "picus-it"
				case param.Required && param.Type == skilltool.TypeEnum:
					input[param.Name] = param.Values[0]
				}
			}
			want, ok := overrides[op.Name]
			if !ok {
				want = "no_variant"
				if variants := selectVariants(component, raw, op.Variants); len(variants) > 0 {
					want = variantName(op.Variants[variants[0]])
				}
			}
			if enumName == "" {
				runITOperation(t, target, raw, want, op, input, "")
				return
			}
			for _, value := range enumValues {
				t.Run(value, func(t *testing.T) {
					input[enumName] = value
					runITOperation(t, target, raw, want, op, input, value)
				})
			}
		})
	}
}

func runITOperation(t *testing.T, target func() *Target, raw Detected, want string, op skillops.Op, input map[string]any, arg string) {
	t.Helper()
	if os.Getenv("PICUS_IT_WITHOUT_TIKV") == "1" {
		var reason string
		switch op.ID {
		case "tidb.store_status":
			reason = "TiDB 使用内嵌存储，未连接 PD/TiKV"
		case "tidb-pd.pd_stores", "tidb-pd.pd_hotspot", "tidb-pd.pd_region_check", "tidb-pd.pd_schedulers":
			reason = "独立 PD 缺少 TiKV，集群未引导"
		}
		if reason != "" {
			variant := want
			if arg != "" {
				variant += " (" + arg + ")"
			}
			itRecord(t, op.Component, raw.Raw, op.ID, variant, "待实测", reason)
			t.Skip(reason)
		}
	}
	if want == "unavailable" {
		out, selected, attempts, err := itOperation(t, target(), op, raw, input)
		if err != nil || selected != "" || attempts != 0 || !strings.HasPrefix(out, "unavailable: ") ||
			!strings.Contains(out, "Performance Schema 未启用") {
			t.Fatalf("expected unavailable data source: %s, %d attempts, %q, %v", selected, attempts, out, err)
		}
		itRecord(t, op.Component, raw.Raw, op.ID, selected, "通过", "已复现数据源未开启")
		return
	}
	if want == "no_variant" {
		_, selected, attempts, err := itOperation(t, target(), op, raw, input)
		requireKind(t, err, KindNoVariant)
		if selected != "" || attempts != 0 {
			t.Fatalf("unexpected no_variant result: selected=%q attempts=%d", selected, attempts)
		}
		return
	}
	if (op.ID == "redis.cluster_health" || op.ID == "redis.cluster_nodes") && raw.Traits["mode"] != "cluster" {
		version, ok := skilltool.DetectedVersion(op.Component, raw.Raw, raw.Traits)
		if !ok || len(version.Parts) == 0 {
			t.Fatalf("unrecognized Redis version %q", raw.Raw)
		}
		addr := itEnv(t, fmt.Sprintf("PICUS_IT_REDIS%d_CLUSTER_ADDR", version.Parts[0]))
		password := target().Password
		target = func() *Target {
			conn := testTarget("redis", addr)
			conn.Password = password
			return conn
		}
		raw = itVersion(t, target(), strconv.Itoa(version.Parts[0]), "")
	}
	fields, ok := itExpectedFields[op.ID]
	if !ok {
		t.Fatalf("missing expected field list for %s", op.ID)
	}
	if override, ok := itArgumentFields[op.ID+"/"+arg]; ok {
		fields = override
	}
	if op.ID == "mysql.replica_status" && (strings.HasPrefix(want, "<") || raw.Traits["flavor"] == "mariadb") {
		fields = []string{"Slave_IO_Running", "Slave_SQL_Running", "Last_IO_Errno"}
	}
	if op.ID == "tidb.mdl_blockers" && want == ">=6.5 <8.0" {
		fields = []string{"job_id", "session_id", "txnstart"}
	}
	if op.ID == "redis.settings" {
		fields = []string{arg}
		version, _ := skilltool.DetectedVersion(op.Component, raw.Raw, raw.Traits)
		if !version.Matches(">=7.0") && (arg == "maxmemory-clients" || strings.HasPrefix(arg, "latency-tracking")) {
			fields = nil // A missing option is expected on Redis 6.
		}
	}
	if op.ID == "postgres.checkpoints" && want == ">=18" {
		fields = append(slices.Clone(fields), "done", "slru_written")
	}
	if op.ID == "kafka.broker_list" && raw.Traits["mode"] == "kraft" {
		fields = []string{"BROKER", "ADDRESS", "RACK"}
		if strings.HasPrefix(want, ">=4.0") {
			fields = append(fields, "FENCED")
		}
	}
	failure := "故障夹具未就绪，见对应测试输出"
	reproduced := false
	variant := want
	defer func() {
		if t.Skipped() && !t.Failed() {
			return
		}
		result := "通过"
		if t.Failed() {
			result = "失败 " + failure
		}
		mark := "仅验证可执行"
		if !t.Failed() && reproduced {
			mark = "已复现"
		}
		if arg != "" {
			variant += " (" + arg + ")"
		}
		itRecord(t, op.Component, raw.Raw, op.ID, variant, result, mark)
	}()
	check := prepareITOperation(t, target, op, raw, arg)
	var out string
	// An observable fixture can take a few samples to become visible to the read-only account.
	until := time.Now().Add(12 * time.Second)
	for {
		var attempts int
		var err error
		out, variant, attempts, err = itOperation(t, target(), op, raw, input)
		if err != nil || attempts != 1 || variant != want {
			failure = target().Redact(fmt.Sprintf("variant=%q (want %q), attempts=%d, error=%v", variant, want, attempts, err))
			t.Fatal(failure)
		}
		if check == nil || check(out) {
			reproduced = check != nil
			break
		}
		if time.Now().After(until) {
			failure = "operation did not observe the seeded condition"
			if op.ID == "mysql.deadlocks" || op.ID == "mysql.replica_status" {
				failure += fmt.Sprintf(": last sample=%q", target().Redact(out))
			}
			t.Fatal(failure)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(out) > op.MaxOutputKB<<10 {
		failure = "output exceeded the catalog byte limit"
		t.Fatal(failure)
	}
	if strings.TrimSpace(out) == "" && itAllowsEmpty[op.ID] && check == nil {
		if target().Info.SQL != nil && len(fields) > 0 {
			if err := itCheckEmptySQLFields(t, target(), op, raw, input, fields); err != nil {
				failure = target().Redact(err.Error())
				t.Fatal(failure)
			}
		}
		return // Kafka filtered requests have no partition fields when the cluster is healthy.
	}
	for _, field := range fields {
		if !strings.Contains(strings.ToLower(out), strings.ToLower(field)) {
			failure = "missing expected field " + field
			t.Error(failure)
		}
	}
	if secret := target().Password; secret != "" && strings.Contains(out, secret) {
		failure = "operation exposed the fixture credential"
		t.Error(failure)
	}
}

func itOperation(t *testing.T, target *Target, op skillops.Op, raw Detected, input map[string]any) (string, string, int, error) {
	t.Helper()
	tool := op.Tool()
	values, err := skilltool.CheckArgs(tool, input)
	if err != nil {
		return "", "", 0, err
	}
	target.Timeout = time.Duration(tool.TimeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
	defer cancel()
	var out strings.Builder
	variant, attempts, unavailable, err := RunOperation(op.Component, raw, tool.Op, values, func(call Call) error {
		call.MaxRows = tool.MaxRows
		out.Reset()
		return itDriver(t, op.Component).Run(ctx, target, call, &out)
	}, func(call Call) (string, error) {
		var checked strings.Builder
		err := itDriver(t, op.Component).Run(ctx, target, call, &checked)
		return checked.String(), err
	})
	if unavailable != "" {
		return "unavailable: " + unavailable, variant, attempts, err
	}
	return out.String(), variant, attempts, err
}

func itRecord(t *testing.T, columns ...string) {
	t.Helper()
	path := os.Getenv("PICUS_IT_RECORD")
	if path == "" {
		return
	}
	for i, value := range columns {
		columns[i] = strings.NewReplacer("|", "&#124;", "\n", " ", "\r", " ").Replace(value)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Errorf("open verification record: %v", err)
		return
	}
	defer file.Close()
	if _, err := fmt.Fprintln(file, "| "+strings.Join(columns, " | ")+" |"); err != nil {
		t.Errorf("append verification record: %v", err)
	}
}

func itDiagnostic(t *testing.T, target *Target, values map[string]any) (string, error) {
	t.Helper()
	protocol := target.Info.Protocol
	tool := skilltool.Tool{Component: target.Component, Diagnostic: &skilltool.Diagnostic{Protocol: protocol},
		Params: skilltool.DiagnosticParams(protocol)}
	checked, err := skilltool.CheckArgs(tool, values)
	if err != nil {
		t.Fatal(err)
	}
	request, err := skilltool.DiagnosticRequest(protocol, checked)
	if err != nil {
		t.Fatal(err)
	}
	if v := skilltool.CheckRequest(target.Component, request); v != nil {
		return "", v
	}
	ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
	defer cancel()
	var out strings.Builder
	err = itDriver(t, target.Component).Run(ctx, target, Call{Request: request}, &out)
	return out.String(), err
}

func TestITRedis(t *testing.T) {
	for _, tc := range []struct{ version, env, latency string }{
		{"6", "PICUS_IT_REDIS6_ADDR", "no_variant"},
		{"7", "PICUS_IT_REDIS_ADDR", ">=7.0"},
		{"8", "PICUS_IT_REDIS8_ADDR", ">=7.0"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			address := itEnv(t, tc.env)
			password := itEnv(t, "PICUS_IT_REDIS_PASSWORD")
			target := func() *Target {
				conn := testTarget("redis", address)
				conn.Password = password
				return conn
			}
			raw := itVersion(t, target(), tc.version, "")
			itProbe(t, target(), "")
			runITOperations(t, target, raw, map[string]string{"command_latency": tc.latency})
			if tc.version == "7" {
				if _, err := itDiagnostic(t, target(), map[string]any{"command": "CONFIG GET requirepass"}); err == nil {
					t.Fatal("CONFIG GET requirepass was allowed")
				}
				wrong := target()
				wrong.Password = "wrong-" + password
				itProbe(t, wrong, KindAuth)
			}
		})
	}
	t.Run("TLS", func(t *testing.T) {
		address := itEnv(t, "PICUS_IT_REDIS_TLS_ADDR")
		password := itEnv(t, "PICUS_IT_REDIS_PASSWORD")
		for _, mode := range []string{"verify", "skip-verify", "disable"} {
			t.Run(mode, func(t *testing.T) {
				target := testTarget("redis", address)
				target.Password, target.TLS = password, mode
				if mode == "verify" {
					target.CA = itCA(t, "PICUS_IT_REDIS_CA")
				}
				if mode != "disable" {
					itProbe(t, target, "")
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
				defer cancel()
				if _, err := itDriver(t, "redis").Probe(ctx, target); err == nil {
					t.Fatal("plaintext unexpectedly succeeded against the TLS-only endpoint")
				}
			})
		}
	})
}

func TestITMySQL(t *testing.T) {
	for _, tc := range []struct{ version, env, replica, lockWaits string }{
		{"5.7", "PICUS_IT_MYSQL57_ADDR", "<8.0.22 flavor=mysql", ">=5.7 <8.0 flavor=mysql"},
		{"8.4", "PICUS_IT_MYSQL_ADDR", ">=8.0.22 flavor=mysql", ">=8.0.1 flavor=mysql"},
		{"8.0", "PICUS_IT_MYSQL80_ADDR", ">=8.0.22 flavor=mysql", ">=8.0.1 flavor=mysql"},
		{"9.7", "PICUS_IT_MYSQL97_ADDR", ">=8.0.22 flavor=mysql", ">=8.0.1 flavor=mysql"},
		{"26.7", "PICUS_IT_MYSQL267_ADDR", ">=8.0.22 flavor=mysql", ">=8.0.1 flavor=mysql"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			address := itEnv(t, tc.env)
			user, password := itEnv(t, "PICUS_IT_MYSQL_USER"), itEnv(t, "PICUS_IT_MYSQL_PASSWORD")
			var ca []byte
			mode := "disable"
			if tc.version == "8.4" {
				ca, mode = itCA(t, "PICUS_IT_MYSQL_CA"), "verify"
			}
			target := func() *Target {
				conn := testTarget("mysql", address)
				conn.Username, conn.Password, conn.TLS, conn.CA = user, password, mode, ca
				return conn
			}
			raw := itVersion(t, target(), tc.version, "")
			tablespacesVariant := ">=8.0 flavor=mysql"
			if tc.version == "5.7" {
				tablespacesVariant = ">=5.7 <8.0 flavor=mysql"
			}
			runITOperations(t, target, raw, map[string]string{
				"replica_status": tc.replica, "lock_waits": tc.lockWaits, "settings": ">=5.7 flavor=mysql",
				"global_status": ">=5.7 flavor=mysql", "buffer_pool": ">=5.7 flavor=mysql",
				"tablespace_summary": tablespacesVariant, "mariadb_tablespaces": "no_variant",
			})
			setting := "transaction_read_only"
			if tc.version == "5.7" {
				setting = "tx_read_only"
			}
			out, err := itDiagnostic(t, target(), map[string]any{"statement": "SELECT @@session." + setting + " AS readonly_flag", "format": "batch"})
			if err != nil || out != "readonly_flag\n1\n" {
				t.Fatalf("MySQL session is not read-only: %q, %v", out, err)
			}
			_, err = itDiagnostic(t, target(), map[string]any{"statement": "SHOW SLAVE STATUS"})
			if tc.version == "5.7" || tc.version == "8.0" {
				if err != nil {
					t.Fatalf("MySQL %s SHOW SLAVE STATUS: %v", raw.Raw, err)
				}
				return
			}
			requireKind(t, err, KindServer)
			if !strings.Contains(err.Error(), "1064") {
				t.Fatalf("MySQL %s: missing original syntax error: %v", raw.Raw, err)
			}
			if _, err := itDiagnostic(t, target(), map[string]any{"statement": "SHOW REPLICA STATUS"}); err != nil {
				t.Fatalf("MySQL %s SHOW REPLICA STATUS: %v", raw.Raw, err)
			}
			if tc.version != "8.4" {
				return
			}
			for _, tc := range []struct {
				name, mode string
				ca, wrong  bool
				want       Kind
			}{
				{"wrong password", "skip-verify", false, true, KindAuth},
				{"no CA", "verify", false, false, KindTLS},
				{"known CA", "verify", true, false, ""},
				{"skip verification", "skip-verify", false, false, ""},
				{"plaintext", "disable", false, false, ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					conn := target()
					conn.TLS = tc.mode
					if !tc.ca {
						conn.CA = nil
					}
					if tc.wrong {
						conn.Password = "wrong-" + password
					}
					itProbe(t, conn, tc.want)
				})
			}
		})
	}
}

func TestITPostgres(t *testing.T) {
	for _, tc := range []struct{ version, env string }{
		{"9.6", "PICUS_IT_POSTGRES96_ADDR"},
		{"12", "PICUS_IT_POSTGRES12_ADDR"},
		{"13", "PICUS_IT_POSTGRES13_ADDR"},
		{"14", "PICUS_IT_POSTGRES14_ADDR"},
		{"16", "PICUS_IT_POSTGRES_ADDR"},
		{"17", "PICUS_IT_POSTGRES17_ADDR"},
		{"18", "PICUS_IT_POSTGRES18_ADDR"},
		{"19", "PICUS_IT_POSTGRES19_ADDR"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			address := itEnv(t, tc.env)
			user, password := itEnv(t, "PICUS_IT_POSTGRES_USER"), itEnv(t, "PICUS_IT_POSTGRES_PASSWORD")
			target := func() *Target {
				conn := testTarget("postgres", address)
				conn.Username, conn.Password = user, password
				return conn
			}
			raw := itVersion(t, target(), tc.version, "")
			if raw.Traits["role"] != "primary" {
				t.Fatalf("expected primary, got %v", raw.Traits)
			}
			replicationVariant := ">=10 role=primary"
			if tc.version == "9.6" {
				replicationVariant = ">=9.6 <10 role=primary"
			}
			runITOperations(t, target, raw, map[string]string{"replication": replicationVariant})
			t.Run("statement_extension_identity", func(t *testing.T) {
				testITPostgresExtensionIdentity(t, target)
			})
			out, err := itDiagnostic(t, target(), map[string]any{"statement": "SHOW transaction_read_only", "format": "unaligned"})
			if err != nil || out != "transaction_read_only\non\n(1 row)\n" {
				t.Fatalf("PostgreSQL transaction is not read-only: %q, %v", out, err)
			}
			itProbe(t, target(), "") // prefer falls back when the fixture rejects SSLRequest.
			if tc.version == "16" {
				plain := target()
				plain.TLS = "disable"
				itProbe(t, plain, "")
				secure := target()
				secure.TLS = "skip-verify"
				itProbe(t, secure, KindTLS)
				wrong := target()
				wrong.TLS, wrong.Password = "disable", "wrong-"+password
				itProbe(t, wrong, KindAuth)
			}
		})
	}
}

func TestITKafka(t *testing.T) {
	for _, tc := range []struct{ name, env, version, flavor, sasl string }{
		{"ZooKeeper", "PICUS_IT_KAFKA_ZK_ADDR", "3.7", "zookeeper", ""},
		{"KRaft", "PICUS_IT_KAFKA_ADDR", "3.9", "kraft", ""},
		{"Pending KRaft 3.0", "PICUS_IT_KAFKA30_ADDR", "3.0", "kraft", ""},
		{"Pending KRaft 3.1", "PICUS_IT_KAFKA31_ADDR", "3.1", "kraft", ""},
		{"Pending KRaft 3.2", "PICUS_IT_KAFKA32_ADDR", "3.2", "kraft", ""},
		{"Pending KRaft 3.3", "PICUS_IT_KAFKA33_ADDR", "3.3", "kraft", ""},
		{"Pending ZooKeeper 3.9", "PICUS_IT_KAFKA_ZK39_ADDR", "3.9", "zookeeper", ""},
		{"Pending KRaft 4.0", "PICUS_IT_KAFKA40_ADDR", "4.0", "kraft", ""},
		{"4.1", "PICUS_IT_KAFKA41_ADDR", "4.1", "kraft", ""},
		{"PLAIN", "PICUS_IT_KAFKA_SASL_ADDR", "", "kraft", "PLAIN"},
		{"SCRAM-SHA-256", "PICUS_IT_KAFKA_SASL_ADDR", "", "kraft", "SCRAM-SHA-256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address := itEnv(t, tc.env)
			var user, password string
			var config []byte
			if tc.sasl != "" {
				user, password = itEnv(t, "PICUS_IT_KAFKA_SASL_USER"), itEnv(t, "PICUS_IT_KAFKA_SASL_PASSWORD")
				config = []byte("security.protocol=SASL_PLAINTEXT\nsasl.mechanism=" + tc.sasl + "\n")
			}
			target := func() *Target {
				conn := testTarget("kafka", address)
				conn.Username, conn.Password, conn.ClientConfig = user, password, config
				return conn
			}
			seedKafka(t, target())
			raw := itVersion(t, target(), tc.version, tc.flavor)
			want := ">=3.0 mode=kraft"
			if tc.flavor == "zookeeper" {
				want = "no_variant"
			}
			runITOperations(t, target, raw, map[string]string{"quorum_status": want})
			itProbe(t, target(), "")
			if tc.sasl != "" {
				wrong := target()
				wrong.Password = "wrong-" + password
				itProbe(t, wrong, KindAuth)
			}
			unsupported := target()
			unsupported.ClientConfig = []byte("bootstrap.servers=somewhere:9092")
			itProbe(t, unsupported, KindConfig)
			if tc.flavor == "kraft" && tc.sasl == "" {
				for _, request := range []map[string]any{
					{"request": "list_groups"},
					{"request": "describe_group", "group": "*", "members": "true", "verbose": "true"},
					{"request": "list_topics", "topic": "picus-it", "internal": "false"},
					{"request": "topic_configs", "topic": "picus-it"},
					{"request": "end_offsets", "topic": "picus-it"},
					{"request": "log_dirs", "topic": "picus-it"},
					{"request": "api_versions"},
				} {
					if _, err := itDiagnostic(t, target(), request); err != nil {
						t.Errorf("%s: %v", request["request"], err)
					}
				}
			}
		})
	}
}

func seedKafka(t *testing.T, target *Target) {
	t.Helper()
	settings, err := kafkaProperties(target)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	// The disposable fixture explicitly authorizes topic creation, producing and offset commits.
	options := []kgo.Opt{kgo.SeedBrokers(target.Endpoints...), kgo.ConsumeTopics("picus-it"),
		kgo.ConsumerGroup("picus-it-group"), kgo.DisableAutoCommit(), kgo.RecordPartitioner(kgo.ManualPartitioner())}
	if settings.sasl != nil {
		options = append(options, kgo.SASL(settings.sasl))
	}
	client, err := kgo.NewClient(options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	_, err = kadm.NewClient(client).CreateTopic(ctx, 3, 1, nil, "picus-it")
	if err != nil && !errors.Is(err, kerr.TopicAlreadyExists) {
		t.Fatal(err)
	}
	if err := client.ProduceSync(ctx, &kgo.Record{Topic: "picus-it", Value: []byte("one")},
		&kgo.Record{Topic: "picus-it", Value: []byte("two")},
		&kgo.Record{Topic: "picus-it", Value: []byte("three")}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	fetched := client.PollRecords(ctx, 3)
	if err := fetched.Err(); err != nil {
		t.Fatal(err)
	}
	records := fetched.Records()
	for len(records) < 3 {
		more := client.PollRecords(ctx, 3-len(records))
		if err := more.Err(); err != nil {
			t.Fatal(err)
		}
		records = append(records, more.Records()...)
	}
	if err := client.CommitRecords(ctx, records...); err != nil {
		t.Fatal(err)
	}
	// Leave three produced records after the committed offsets.
	for _, record := range records {
		if err := client.ProduceSync(ctx, &kgo.Record{
			Topic: record.Topic, Partition: record.Partition, Value: []byte("unconsumed"),
		}).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestITOtherComponents(t *testing.T) {
	for _, tc := range []struct{ component, env, series string }{
		{"zookeeper", "PICUS_IT_ZOOKEEPER_ADDR", "3.9"},
		{"tidb", "PICUS_IT_TIDB_ADDR", "7.5"},
		{"tidb", "PICUS_IT_TIDB85_ADDR", "8.5"},
		{"tidb-pd", "PICUS_IT_PD_ADDR", "7.5"},
		{"tidb-pd", "PICUS_IT_PD85_ADDR", "8.5"},
		{"starrocks", "PICUS_IT_STARROCKS_ADDR", "3.3"},
		{"starrocks", "PICUS_IT_STARROCKS40_ADDR", "4.0"},
		{"starrocks", "PICUS_IT_STARROCKS_SHARED_DATA_ADDR", "4.0"},
		{"doris", "PICUS_IT_DORIS_ADDR", "2.1"},
		{"doris", "PICUS_IT_DORIS30_ADDR", "3.0"},
		{"doris", "PICUS_IT_DORIS40_ADDR", "4.0"},
		{"doris", "PICUS_IT_DORIS_SHARED_DATA_ADDR", "3.0"},
	} {
		t.Run(tc.component+"/"+tc.series+"/"+tc.env, func(t *testing.T) {
			address := itEnv(t, tc.env)
			var user string
			if tc.component == "tidb" {
				user = itEnv(t, "PICUS_IT_TIDB_USER")
			} else if tc.component == "starrocks" || tc.component == "doris" {
				user = "root"
			}
			target := func() *Target {
				conn := testTarget(tc.component, address)
				conn.Username = user
				return conn
			}
			raw := itVersion(t, target(), tc.series, "")
			if tc.component == "starrocks" || tc.component == "doris" {
				wantMode := "shared-nothing"
				if strings.Contains(tc.env, "SHARED_DATA") {
					wantMode = "shared-data"
				}
				if raw.Traits["mode"] != wantMode {
					t.Fatalf("storage mode = %q, want %q", raw.Traits["mode"], wantMode)
				}
			}
			itProbe(t, target(), "")
			runITOperations(t, target, raw, nil)
		})
	}
}

func TestNativeGuards(t *testing.T) {
	for _, tc := range []struct {
		component, rule string
		request         skilltool.Request
	}{
		{"mysql", "sql.kind", skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "DELETE FROM information_schema.processlist"}}},
		{"mysql", "sql.source", skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SELECT * FROM shop.orders"}}},
		{"mysql", "sql.source", skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SELECT * FROM mysql.user"}}},
		{"redis", "redis.business_key", skilltool.Request{Redis: []string{"GET", "k"}}},
		{"redis", "redis.command", skilltool.Request{Redis: []string{"CONFIG", "SET", "maxmemory", "1"}}},
		{"kafka", "kafka.type", skilltool.Request{Kafka: &skilltool.KafkaRequest{Type: "unknown"}}},
	} {
		v := skilltool.CheckRequest(tc.component, tc.request)
		if v == nil || v.Rule != tc.rule {
			t.Errorf("%s: got %v, want refusal %s", tc.component, v, tc.rule)
		}
	}
	// Native drivers can dial only the endpoints registered in the target's dialer.
	target := testTarget("redis", "127.0.0.1:1")
	target.Endpoints = []string{"127.0.0.1:2"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	request := skilltool.Request{Redis: []string{"PING"}}
	if v := skilltool.CheckRequest("redis", request); v != nil {
		t.Fatal(v)
	}
	err := itDriver(t, "redis").Run(ctx, target, Call{Request: request}, io.Discard)
	requireKind(t, err, KindNotRegistered)
}
