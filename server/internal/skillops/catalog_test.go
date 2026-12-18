package skillops

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"picus/internal/catalog"
	"picus/internal/skillclient"
	"picus/internal/skilltool"
)

func TestSQLServerAvailabilityGroupWithoutAlwaysOn(t *testing.T) {
	for _, op := range Ops("sqlserver") {
		if op.Name != "ag_replicas" && op.Name != "ag_databases" {
			continue
		}
		for _, version := range []string{"15.0.4510.2", "16.0.1000.6"} {
			t.Run(op.Name+"/"+version, func(t *testing.T) {
				for _, hadr := range []string{"0", "1"} {
					runs := 0
					detected := skillclient.Detected{Raw: version, Traits: map[string]string{"hadr": hadr}}
					_, attempts, unavailable, err := skillclient.RunOperation(op.Component, detected, op.Tool().Op, nil,
						func(skillclient.Call) error {
							runs++
							return nil
						}, func(call skillclient.Call) (string, error) {
							if !strings.Contains(call.Request.SQL.Statement, "SERVERPROPERTY('IsHadrEnabled')") {
								t.Fatalf("unexpected precheck: %+v", call.Request)
							}
							return "is_hadr_enabled\thadr_manager_status\n" + hadr + "\t1\n", nil
						})
					if err != nil || attempts != runs || hadr == "0" && (runs != 0 || !strings.Contains(unavailable, "未启用 AlwaysOn")) ||
						hadr == "1" && (runs != 1 || unavailable != "") {
						t.Fatalf("HADR=%s: attempts=%d, queries=%d, unavailable=%q, err=%v", hadr, attempts, runs, unavailable, err)
					}
				}
			})
		}
	}
}

func TestDockerContainersAll(t *testing.T) {
	for _, op := range Ops("docker") {
		if op.Name != "containers" {
			continue
		}
		for _, tc := range []struct {
			args map[string]any
			want string
		}{
			{nil, "true"},
			{map[string]any{"all": true}, "true"},
			{map[string]any{"all": false}, "false"},
			{map[string]any{"all": "true"}, "true"},
			{map[string]any{"all": "false"}, "false"},
		} {
			values, err := skilltool.CheckArgs(op.Tool(), tc.args)
			if err != nil {
				t.Fatalf("args %v: %v", tc.args, err)
			}
			req, err := skilltool.RenderRequest(op.Component, op.Variants[0].Request, values)
			if err != nil || req.HTTP == nil || req.HTTP.Query["all"] != tc.want || skilltool.CheckRequest(op.Component, req) != nil {
				t.Fatalf("args %v: want all=%s, got %+v, err %v", tc.args, tc.want, req.HTTP, err)
			}
		}
		for _, args := range []map[string]any{{"all": 1.0}, {"all": "yes"}, {"status": true}, {"health": false}} {
			if _, err := skilltool.CheckArgs(op.Tool(), args); err == nil {
				t.Errorf("accepted invalid args %v", args)
			}
		}
		return
	}
	t.Fatal("missing docker.containers")
}

func TestBuiltinOperations(t *testing.T) {
	built, err := loadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"mysqlrouter":      {"status", "routes", "route_status", "route_config", "route_health", "route_destinations", "route_connections", "route_blocked_hosts", "routing_status", "metadata_list", "metadata_status", "metadata_config", "pool_list", "pool_status", "pool_config", "guidelines"},
		"orchestrator":     {"clusters", "clusters_info", "cluster_info", "topology", "cluster_instances", "cluster_master", "instance", "instance_replicas", "problems", "replication_analysis", "replication_analysis_cluster", "replication_analysis_instance", "replication_analysis_changelog", "audit_recovery", "audit_recovery_cluster", "audit_recovery_id", "audit_recovery_steps", "audit_failure_detection", "blocked_recoveries", "active_recovery", "recent_recovery", "global_recovery_state", "recovery_filters", "downtimed", "maintenance", "in_maintenance", "node_health", "leader_check", "raft_state", "raft_leader", "raft_peers", "raft_health", "raft_status", "discovery_metrics", "discovery_queue_metrics", "backend_query_metrics", "write_buffer_metrics", "search"},
		"nacos":            {"readiness", "liveness", "server_state", "cluster_nodes", "cluster_self", "node_health", "naming_metrics", "services", "service_names", "instances", "catalog_instances", "service_detail", "switches", "connections", "clients", "subscribers", "namespaces", "actuator_health"},
		"eureka":           {"health", "apps", "app", "instance", "delta", "vip", "status", "dashboard", "metrics"},
		"dolphinscheduler": {"health", "monitor_masters", "monitor_workers", "monitor_alert_servers", "monitor_databases", "worker_groups", "queue_count", "command_state_count", "task_state_count", "workflow_state_count", "metric", "prometheus_subset"},

		"clickhouse":      {"version", "ping", "replicas_status", "processes", "metrics", "events", "async_metrics", "parts_summary", "merges", "mutations", "replicas", "replication_queue", "replicated_fetches", "distribution_queue", "disks", "errors", "slow_queries", "failed_queries", "part_failures", "detached_parts", "clusters", "settings_changed", "server_settings", "tables_top", "dictionaries", "ddl_queue", "warnings", "keeper_connection", "keeper_nodes"},
		"nginx":           {"stub_status"},
		"haproxy":         {"stats", "stats_scope", "process_info"},
		"elasticsearch":   {"info", "cluster_health", "unhealthy_indices", "cat_indices", "cat_shards", "alloc_explain", "cat_nodes", "cat_allocation", "cat_thread_pool", "pending_tasks", "cat_recovery", "cat_segments", "cat_plugins", "cat_templates", "cat_aliases", "cat_master", "cluster_blocks", "cluster_stats", "cluster_settings", "nodes_stats", "nodes_stats_indices", "hot_threads", "nodes_info", "ilm_explain", "ilm_status", "slm_status", "slm_policy", "ism_explain", "health_report", "snapshot_repos", "snapshots", "snapshot_running", "tasks", "search_backpressure"},
		"rabbitmq":        {"overview", "nodes", "node_memory", "health_alarms", "health_local_alarms", "health_port_listener", "health_protocol_listener", "health_virtual_hosts", "health_certificate_expiration", "health_mirror_sync", "health_quorum_critical", "queues", "queues_vhost", "queue_detail", "queue_bindings", "connections", "channels", "consumers", "exchanges", "vhosts", "policies", "shovels", "federation_links", "cluster_name", "feature_flags"},
		"prometheus":      {"targets", "rules", "alerts", "alertmanagers", "runtime_info", "build_info", "flags", "config", "tsdb_status", "walreplay", "scrape_pools", "query"},
		"alertmanager":    {"status", "receivers", "alerts", "alert_groups", "silences", "ready", "healthy"},
		"grafana":         {"health", "datasources", "datasource_health", "admin_stats", "settings", "search", "alert_rules", "alert_instances", "service_accounts", "org"},
		"loki":            {"ready", "buildinfo", "services", "config", "ring", "labels", "index_stats", "index_volume", "rules"},
		"tempo":           {"ready", "buildinfo", "services", "endpoints", "config", "overrides", "ring", "echo", "search_tags"},
		"otel-collector":  {"metrics", "health", "servicez", "pipelinez", "extensionz", "featurez"},
		"docker":          {"ping", "version", "info", "containers", "container_inspect", "container_stats", "container_top", "container_logs", "container_changes", "events", "disk_usage", "images", "volumes", "networks"},
		"keepalived":      {"process", "vip", "config", "log"},
		"kafka":           {"consumer_group_describe", "consumer_group_state", "topic_describe", "under_replicated_partitions", "offline_partitions", "under_min_isr", "broker_list", "topic_configs", "log_dirs", "quorum_status", "group_list", "topic_elr", "finalized_features"},
		"mysql":           {"replica_status", "processlist", "lock_waits", "global_status", "buffer_pool", "settings", "deadlocks", "statement_digests", "tablespace_summary", "mariadb_tablespaces", "replication_workers", "galera_status", "galera_cluster", "galera_replication", "galera_settings", "galera_provider_tuning", "pxc_cluster_view", "group_members", "group_member_stats", "replication_connection"},
		"postgres":        {"activity", "lock_waits", "replication", "settings", "connections", "statement_extension", "replication_slots", "vacuum_stats", "vacuum_progress", "checkpoints", "wal_archive", "wal_generation", "bgwriter", "io", "database_stats", "wal_receiver", "xmin_holders", "slot_xmin_holders", "prepared_xacts", "statement_digests"},
		"redis":           {"info", "slowlog", "client_list", "role", "latency", "command_latency", "memory_stats", "settings", "cluster_mode", "cluster_health", "cluster_nodes", "error_stats", "key_sizes", "io_threads", "client_list_by_type", "latency_history", "acl_log", "commandlog", "latency_doctor", "memory_doctor", "cluster_shards", "cluster_links"},
		"starrocks":       {"backends", "frontends", "tablet_health", "compute_nodes", "running_queries", "load_jobs", "processlist", "compactions", "be_compactions", "partition_compaction_score", "tablet_schedules", "routine_load_jobs", "global_queries"},
		"tidb-pd":         {"pd_stores", "pd_members", "pd_health", "pd_hotspot", "pd_region_check", "pd_schedule", "pd_schedulers", "pd_gc_safepoint"},
		"tidb":            {"cluster_info", "store_status", "processlist", "lock_waits", "deadlocks", "slow_queries", "ddl_jobs", "resource_groups", "mdl_blockers", "long_transactions", "statements_summary"},
		"zookeeper":       {"four_letter", "dirs"},
		"proxysql":        {"connection_pool", "query_digest", "global", "commands"},
		"zookeeper-admin": {"admin_command", "dirs"},
	}
	for component, ids := range want {
		seen := make(map[string]bool)
		for _, op := range built.byComponent[component] {
			seen[op.Name] = true
		}
		for _, id := range ids {
			if !seen[id] {
				t.Errorf("missing %s.%s", component, id)
			}
		}
	}
	if len(built.byComponent["doris"]) != 0 {
		t.Error("Doris operations require container verification before inclusion")
	}
	domain, ok := catalog.Lookup(SiteDir)
	if !ok || domain.Apply != catalog.Hot || domain.Key == nil || domain.Builtin == nil || domain.Effective == nil {
		t.Fatalf("directory registration: %+v", domain)
	}
	builtins, err := domain.Builtin()
	if err != nil || len(builtins) != len(built.entries) {
		t.Fatalf("built-in editor documents: count %d, err %v", len(builtins), err)
	}
}

func TestBuiltinVariantRanges(t *testing.T) {
	built, err := loadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	type versionCase struct {
		raw  string
		want int
	}
	mongoReplicaCases := []versionCase{
		{"4.3.99 mode=replica", -1}, {"4.4.0 mode=replica", 0}, {"8.0.0 mode=replica", 0}, {"9.0.0 mode=replica", -1},
		{"4.4.0 mode=standalone", -1},
	}
	etcdProbeCases := []versionCase{
		{"3.5.11", -1}, {"3.5.12", 0}, {"3.6.0", 0}, {"3.7.0", 0}, {"3.8.0", -1},
	}
	rocketMQ53Cases := []versionCase{
		{"4.9.7", -1}, {"5.3.0", -1}, {"5.3.1", 0}, {"5.99.99", 0}, {"6.0.0", -1},
	}
	checks := map[string][]versionCase{
		"mysqlrouter.guidelines":                 {{"8.0.32", -1}, {"8.4.10", -1}, {"9.5.0", 0}, {"10.0.0", -1}},
		"mysqlrouter.pool_list":                  {{"8.0.32 rest_connection_pool=yes", 2}, {"8.4.10 rest_connection_pool=yes", 1}, {"9.5.0 rest_connection_pool=yes", 0}, {"9.5.0 rest_connection_pool=no", -1}},
		"mysqlrouter.pool_status":                {{"8.0.32 rest_connection_pool=yes", 2}, {"8.4.10 rest_connection_pool=yes", 1}, {"9.5.0 rest_connection_pool=yes", 0}, {"9.5.0 rest_connection_pool=no", -1}},
		"mysqlrouter.pool_config":                {{"8.0.32 rest_connection_pool=yes", 2}, {"8.4.10 rest_connection_pool=yes", 1}, {"9.5.0 rest_connection_pool=yes", 0}, {"9.5.0 rest_connection_pool=no", -1}},
		"orchestrator.raft_state":                {{"3.1.4 raft=yes", 1}, {"3.2.4 raft=yes", 0}, {"3.2.4 raft=no", -1}},
		"orchestrator.raft_leader":               {{"3.1.4 raft=yes", 1}, {"3.2.4 raft=yes", 0}, {"3.2.4 raft=no", -1}},
		"orchestrator.raft_peers":                {{"3.1.4 raft=yes", 1}, {"3.2.4 raft=yes", 0}, {"3.2.4 raft=no", -1}},
		"orchestrator.raft_health":               {{"3.1.4 raft=yes", 1}, {"3.2.4 raft=yes", 0}, {"3.2.4 raft=no", -1}},
		"orchestrator.raft_status":               {{"3.1.4 raft=yes", -1}, {"3.2.4 raft=yes", 0}, {"3.2.4 raft=no", -1}},
		"orchestrator.audit_recovery_steps":      {{"3.1.4", -1}, {"3.2.4", 0}, {"4.0.0", -1}},
		"mysql.galera_cluster":                   {{"10.6.28-MariaDB cluster=galera", 1}, {"11.4.13-MariaDB cluster=galera", 0}, {"8.0.46 flavor=percona cluster=galera", 2}, {"5.7.44 flavor=percona cluster=galera", -1}, {"8.0.46 cluster=none", -1}, {"10.11.6-MariaDB cluster=galera", -1}},
		"mysql.galera_replication":               {{"10.6.28-MariaDB cluster=galera", 1}, {"11.4.13-MariaDB cluster=galera", 0}, {"8.0.46 flavor=percona cluster=galera", 2}, {"5.7.44 flavor=percona cluster=galera", -1}, {"8.0.46 cluster=none", -1}, {"10.11.6-MariaDB cluster=galera", -1}},
		"mysql.galera_settings":                  {{"10.6.28-MariaDB cluster=galera", 1}, {"11.4.13-MariaDB cluster=galera", 0}, {"8.0.46 flavor=percona cluster=galera", 2}, {"5.7.44 flavor=percona cluster=galera", -1}, {"8.0.46 cluster=none", -1}, {"10.11.6-MariaDB cluster=galera", -1}},
		"mysql.galera_provider_tuning":           {{"10.6.28-MariaDB cluster=galera", 1}, {"11.4.13-MariaDB cluster=galera", 0}, {"8.0.46 flavor=percona cluster=galera", 2}, {"5.7.44 flavor=percona cluster=galera", -1}, {"8.0.46 cluster=none", -1}, {"10.11.6-MariaDB cluster=galera", -1}},
		"mysql.pxc_cluster_view":                 {{"10.6.28-MariaDB cluster=galera", -1}, {"11.4.13-MariaDB cluster=galera", -1}, {"8.0.46 flavor=percona cluster=galera", 0}, {"5.7.44 flavor=percona cluster=galera", -1}, {"8.0.46 cluster=none", -1}},
		"nacos.cluster_self":                     {{"1.4.7", -1}, {"2.4.3", 1}, {"3.0.3", 0}},
		"nacos.node_health":                      {{"1.4.7", -1}, {"2.4.3", 0}, {"3.0.3", -1}},
		"nacos.service_names":                    {{"1.4.7", 1}, {"2.4.3", 0}, {"3.0.3", -1}},
		"nacos.catalog_instances":                {{"1.4.7", 1}, {"2.4.3", 0}, {"3.0.3", -1}},
		"nacos.actuator_health":                  {{"1.4.7", 1}, {"2.4.3", 0}, {"3.0.3", -1}},
		"nacos.connections":                      {{"1.4.7", -1}, {"2.4.3", 1}, {"3.0.3", 0}},
		"nacos.clients":                          {{"1.4.7", -1}, {"2.4.3", 1}, {"3.0.3", 0}},
		"dolphinscheduler.monitor_alert_servers": {{"3.1", -1}, {"3.2", 1}, {"3.3", 0}},

		"elasticsearch.ilm_explain":         {{"7.17.28 flavor=elasticsearch", 0}, {"8.19.5 flavor=elasticsearch", 1}, {"1.3.20 flavor=opensearch", -1}, {"2.19.3 flavor=opensearch", -1}},
		"elasticsearch.ilm_status":          {{"7.17.28 flavor=elasticsearch", 0}, {"8.19.5 flavor=elasticsearch", 1}, {"1.3.20 flavor=opensearch", -1}, {"2.19.3 flavor=opensearch", -1}},
		"elasticsearch.slm_status":          {{"7.17.28 flavor=elasticsearch", 0}, {"8.19.5 flavor=elasticsearch", 1}, {"1.3.20 flavor=opensearch", -1}, {"2.19.3 flavor=opensearch", -1}},
		"elasticsearch.slm_policy":          {{"7.17.28 flavor=elasticsearch", 0}, {"8.19.5 flavor=elasticsearch", 1}, {"1.3.20 flavor=opensearch", -1}, {"2.19.3 flavor=opensearch", -1}},
		"elasticsearch.ism_explain":         {{"7.17.28 flavor=elasticsearch", -1}, {"8.19.5 flavor=elasticsearch", -1}, {"1.3.20 flavor=opensearch", 0}, {"2.19.3 flavor=opensearch", 1}},
		"elasticsearch.health_report":       {{"7.17.28 flavor=elasticsearch", -1}, {"8.19.5 flavor=elasticsearch", 0}, {"1.3.20 flavor=opensearch", -1}, {"2.19.3 flavor=opensearch", -1}},
		"elasticsearch.search_backpressure": {{"7.17.28 flavor=elasticsearch", -1}, {"8.19.5 flavor=elasticsearch", -1}, {"1.3.20 flavor=opensearch", -1}, {"2.19.3 flavor=opensearch", 0}},
		"rabbitmq.health_mirror_sync":       {{"3.8.34", 0}, {"3.12.14", 1}, {"4.1.8", -1}},
		"rabbitmq.federation_links":         {{"3.8.34", -1}, {"3.12.14", -1}, {"4.1.8", 0}},
		"rabbitmq.feature_flags":            {{"3.8.34", -1}, {"3.12.14", -1}, {"4.1.8", 0}},
		"clickhouse.server_settings":        {{"22.8.21.38", -1}, {"25.8.33.6", 0}},
		"clickhouse.keeper_connection":      {{"22.8.21.38", -1}, {"25.8.33.6", 0}},
		"mysql.replica_status": {
			{"5.7.44", 2},
			{"8.0.21", 2},
			{"8.0.22", 0},
			{"8.4.3", 0},
			{"10.4.34-MariaDB", 3},
			{"10.5.0-MariaDB", 3},
			{"5.5.5-10.5.1-MariaDB", 1},
			{"10.11.6-MariaDB", 1},
		},
		"mysql.lock_waits": {
			{"5.7.44", 2},
			{"8.0.11", 1},
			{"8.4.3", 1},
			{"10.5.0-MariaDB", 0},
			{"10.11.6-MariaDB", 0},
		},
		"mysql.global_status": {
			{"5.7.44", 1},
			{"8.0.11", 1},
			{"8.4.3", 1},
			{"10.5.0-MariaDB", 0},
			{"10.11.6-MariaDB", 0},
		},
		"mysql.buffer_pool": {
			{"5.7.44", 1},
			{"8.0.11", 1},
			{"8.4.3", 1},
			{"10.5.0-MariaDB", 0},
			{"10.11.6-MariaDB", 0},
		},
		"mysql.settings": {
			{"5.7.44", 1},
			{"8.0.11", 1},
			{"8.4.3", 1},
			{"10.5.0-MariaDB", 0},
			{"10.11.6-MariaDB", 0},
		},
		"mysql.deadlocks": {
			{"5.7.44", 1},
			{"8.0.11", 1},
			{"8.4.3", 1},
			{"10.5.0-MariaDB", 0},
			{"11.4.4-MariaDB", 0},
		},
		"mysql.tablespace_summary": {
			{"5.7.44", 1},
			{"8.0.11", 0},
			{"8.4.3", 0},
			{"10.5.0-MariaDB", -1},
			{"10.11.6-MariaDB", -1},
		},
		"mysql.mariadb_tablespaces": {
			{"5.7.44", -1},
			{"8.0.11", -1},
			{"8.4.3", -1},
			{"10.5.0-MariaDB", 0},
			{"10.11.6-MariaDB", 0},
		},
		"redis.command_latency": {
			{"5.0.14", -1},
			{"6.2.16", -1},
			{"7.0.15", 0},
		},
		"kafka.quorum_status": {
			{"2.8.2 mode=zookeeper", -1},
			{"3.7.0 mode=zookeeper", -1},
			{"3.0.0 mode=kraft", 0},
			{"3.3.2 mode=kraft", 0},
			{"3.9.1 mode=kraft", 0},
			{"4.0.0 mode=kraft", 0},
		},
		"tidb.resource_groups": {
			{"5.7.25-TiDB-v6.5.12", -1},
			{"5.7.25-TiDB-v7.0.0", -1},
			{"5.7.25-TiDB-v7.1.0", 0},
			{"5.7.25-TiDB-v7.5.1", 0},
			{"5.7.25-TiDB-v8.5.0", 0},
		},
		"tidb.mdl_blockers": {
			{"5.7.25-TiDB-v6.5.0", 1},
			{"5.7.25-TiDB-v7.5.1", 1},
			{"5.7.25-TiDB-v8.0.0", 0},
			{"5.7.25-TiDB-v8.5.0", 0},
		},
		"starrocks.running_queries": {
			{"2.5.20", -1},
			{"3.1.3", -1},
			{"3.1.4", 0},
			{"3.2.0", 0},
			{"3.3.9", 0},
		},
		"starrocks.load_jobs": {
			{"2.5.20", -1},
			{"3.0.0", -1},
			{"3.1.0", 0},
			{"3.3.9", 0},
		},
		"postgres.replication": {
			{"9.6.24 role=standby", 2},
			{"9.6.24 role=primary", 3},
			{"10.23 role=standby", 0},
			{"10.23 role=primary", 1},
			{"11.22 role=standby", 0},
			{"11.22 role=primary", 1},
			{"12.22 role=standby", 0},
			{"12.22 role=primary", 1},
			{"13.21 role=standby", 0},
			{"13.21 role=primary", 1},
			{"14.18 role=standby", 0},
			{"14.18 role=primary", 1},
			{"15.13 role=standby", 0},
			{"15.13 role=primary", 1},
			{"16.9 role=standby", 0},
			{"16.9 role=primary", 1},
			{"17.5 role=standby", 0},
			{"17.5 role=primary", 1},
			{"18.0 role=standby", 0},
			{"18.0 role=primary", 1},
			{"19.0 role=standby", 0},
			{"19.0 role=primary", 1},
		},
		"postgres.replication_slots": {
			{"9.6.24", 3},
			{"10.23", 2},
			{"12.22", 2},
			{"13.21", 1},
			{"16.9", 1},
			{"17.5", 0},
			{"18.0", 0},
			{"19.0", 0},
		},
		"postgres.checkpoints": {
			{"9.6.24", 2},
			{"16.9", 2},
			{"17.5", 1},
			{"18.0", 0},
			{"19.0", 0},
		},
		"postgres.wal_generation": {
			{"13.21", -1},
			{"14.18", 1},
			{"15.13", 1},
			{"16.9", 1},
			{"17.5", 1},
			{"18.0", 0},
			{"19.0", 0},
		},
		"mysql.processlist": {
			{"5.7.44", 1},
			{"8.0.21", 1},
			{"8.0.22", 0},
			{"9.7.0", 0},
			{"26.7.0", 0},
			{"10.11.8-MariaDB", 1},
			{"11.4.4-MariaDB", 1},
			{"12.3.0-MariaDB", 1},
		},
		"mysql.statement_digests": {
			{"5.7.44", 0},
			{"8.0.45", 0},
			{"9.7.0", 0},
			{"26.10.0", 0},
			{"10.6.22-MariaDB", 1},
			{"11.4.4-MariaDB", 1},
			{"12.3.0-MariaDB", 1},
		},
		"mysql.replication_workers": {
			{"5.7.44", 1},
			{"8.0.12", 1},
			{"8.0.13", 0},
			{"8.4.3", 0},
			{"9.7.0", 0},
			{"26.7.0", 0},
			{"11.4.4-MariaDB", -1},
		},
		"mysql.galera_status": {
			{"5.7.44 cluster=galera flavor=percona", 1},
			{"8.0.45 cluster=galera flavor=percona", 1},
			{"8.4.3 cluster=galera flavor=percona", 1},
			{"10.6.22-MariaDB cluster=galera", 0},
			{"10.11.6-MariaDB cluster=galera", 0},
			{"11.4.4-MariaDB cluster=galera", 0},
			{"11.4.4-MariaDB cluster=none", -1},
			{"8.4.3 cluster=group-replication", -1},
		},
		"mysql.group_members": {
			{"5.7.44 cluster=group-replication", 1},
			{"8.0.42 cluster=group-replication", 0},
			{"8.4.3 cluster=group-replication", 0},
			{"9.7.0 cluster=group-replication", 0},
			{"26.7.0 cluster=group-replication", 0},
			{"8.4.3 cluster=none", -1},
			{"8.4.3 cluster=galera", -1},
		},
		"mysql.group_member_stats": {
			{"5.7.44 cluster=group-replication", 1},
			{"8.0.42 cluster=group-replication", 0},
			{"8.4.3 cluster=group-replication", 0},
			{"9.7.0 cluster=group-replication", 0},
			{"26.7.0 cluster=group-replication", 0},
			{"8.4.3 cluster=none", -1},
		},
		"postgres.statement_digests": {
			{"9.6.24", 1},
			{"12.22", 1},
			{"13.21", 0},
			{"14.18", 0},
			{"17.5", 0},
			{"18.0", 0},
			{"19.0", 0},
		},
		"postgres.database_stats": {
			{"9.6.24", 2},
			{"13.21", 2},
			{"14.18", 1},
			{"16.9", 1},
			{"17.5", 1},
			{"18.0", 0},
			{"19.0", 0},
		},
		"postgres.wal_receiver": {
			{"12.22 role=standby", -1},
			{"13.21 role=standby", 0},
			{"16.9 role=standby", 0},
			{"19.0 role=standby", 0},
			{"18.0 role=primary", -1},
		},
		"redis.key_sizes": {
			{"7.4.0 flavor=redis", -1},
			{"8.0.0 flavor=redis", 0},
			{"8.6.0 flavor=redis", 0},
			{"8.0.0 flavor=valkey", -1},
		},
		"redis.io_threads": {
			{"7.4.0 flavor=redis", -1},
			{"8.0.0 flavor=redis", 0},
			{"9.0.0 flavor=valkey", -1},
		},
		"redis.commandlog": {
			{"7.2.5 flavor=valkey", -1},
			{"8.0.0 flavor=valkey", -1},
			{"8.1.0 flavor=valkey", 0},
			{"9.1.0 flavor=valkey", 0},
			{"8.1.0 flavor=redis", -1},
		},
		"redis.cluster_links": {
			{"6.2.0 mode=cluster", -1},
			{"7.0.0 mode=cluster", 0},
			{"8.0.0 mode=standalone", -1},
		},
		"kafka.broker_list": {
			{"2.8.0 mode=zookeeper", 1},
			{"3.9.0 mode=zookeeper", 1},
			{"3.9.0 mode=kraft", 1},
			{"4.0.0 mode=kraft", 0},
			{"4.1.0 mode=kraft", 0},
		},
		"kafka.group_list": {
			{"3.9.0 mode=kraft", -1},
			{"4.0.0 mode=kraft", 0},
			{"4.1.0 mode=kraft", 0},
		},
		"kafka.topic_elr": {
			{"3.9.0 mode=kraft", -1},
			{"4.0.0 mode=kraft", 0},
			{"4.1.0 mode=kraft", 0},
		},
		"starrocks.backends": {
			{"2.5.20 mode=shared-nothing", 1},
			{"3.3.9 mode=shared-nothing", 1},
			{"3.4.0 mode=shared-data", 0},
			{"4.0.8 mode=shared-data", 0},
			{"4.1.0 mode=shared-nothing", 1},
		},
		"starrocks.processlist": {
			{"3.4.0", 1},
			{"4.0.0", 0},
		},
		"starrocks.tablet_schedules": {
			{"3.3.9 mode=shared-nothing", -1},
			{"3.4.0 mode=shared-nothing", 1},
			{"4.0.0 mode=shared-nothing", 0},
			{"4.1.0 mode=shared-data", -1},
		},
		"zookeeper.dirs": {
			{"3.5.0", -1},
			{"3.6.0", -1},
			{"3.8.0", -1},
			{"3.9.1", -1},
			{"3.9.2", 0},
		},
		"zookeeper-admin.dirs": {
			{"3.9.1", -1},
			{"3.9.2", 0},
		},
		"loki.index_volume": {
			{"2.99.99", -1},
			{"3.0.0", 0},
			{"3.99.99", 0},
			{"4.0.0", -1},
		},
		"grafana.datasource_health": {
			{"9.5.21", -1},
			{"10.99.99", -1},
			{"11.0.0", 0},
		},
		"tempo.overrides": {
			{"2.3.1", -1},
			{"2.6.99", -1},
			{"2.7.0", 0},
			{"3.0.0", -1},
		},
		"prometheus.scrape_pools": {
			{"2.99.99", -1},
			{"3.0.0", 0},
			{"3.99.99", 0},
			{"4.0.0", -1},
		},

		"oracle.resource_limits": {
			{"20.99.99 container=root", -1}, {"21.0.0 container=root", 0}, {"21.99.99 container=root", 0}, {"22.0.0 container=root", -1},
			{"22.99.99 container=root", -1}, {"23.0.0 container=root", 0}, {"23.99.99 container=root", 0}, {"24.0.0 container=root", -1},
			{"23.0.0 container=pdb", -1},
		},
		"oracle.resource_limits_pdb": {
			{"20.99.99 container=pdb", -1}, {"21.0.0 container=pdb", 0}, {"21.99.99 container=pdb", 0}, {"22.0.0 container=pdb", -1},
			{"22.99.99 container=pdb", -1}, {"23.0.0 container=pdb", 0}, {"23.99.99 container=pdb", 0}, {"24.0.0 container=pdb", -1},
			{"23.0.0 container=root", -1},
		},
		"mongodb.replica_status": mongoReplicaCases,
		"mongodb.flow_control":   mongoReplicaCases,
		"mongodb.repl":           mongoReplicaCases,
		"mongodb.top": {
			{"4.3.99 mode=standalone", -1}, {"4.4.0 mode=standalone", 0}, {"8.0.0 mode=replica", 1},
			{"8.0.0 mode=mongos", -1}, {"9.0.0 mode=replica", -1},
		},
		"etcd.livez":                   etcdProbeCases,
		"etcd.readyz":                  etcdProbeCases,
		"rocketmq.broker_member_group": rocketMQ53Cases,
		"rocketmq.topic_config":        rocketMQ53Cases,
		"rocketmq.group_config":        rocketMQ53Cases,
		"rocketmq.group_topics":        rocketMQ53Cases,
		"rocketmq.group_subscription":  rocketMQ53Cases,
		"rocketmq.ha_status":           rocketMQ53Cases,
	}
	// 共用版本区间和变体顺序的操作可共用用例。单独验证不同的区间或特征。
	componentChecks := map[string][]versionCase{
		"mysqlrouter":      {{"8.0.32", 2}, {"8.4.10", 1}, {"9.5.0", 0}, {"10.0.0", -1}},
		"orchestrator":     {{"3.1.4", 1}, {"3.2.4", 0}, {"4.0.0", -1}},
		"nacos":            {{"1.4.7", 2}, {"2.4.3", 1}, {"3.0.3", 0}, {"2.3.0", -1}, {"3.1.0", -1}},
		"eureka":           {{"1.10", 1}, {"2.0", 0}, {"1.11", -1}, {"2.1", -1}},
		"dolphinscheduler": {{"3.1", 2}, {"3.2", 1}, {"3.3", 0}, {"3.4", -1}},

		"elasticsearch": {
			{"7.17.28 flavor=elasticsearch", 0},
			{"8.19.5 flavor=elasticsearch", 1},
			{"1.3.20 flavor=opensearch", 2},
			{"2.19.3 flavor=opensearch", 3},
			{"8.19.5 flavor=opensearch", -1},
			{"2.19.3 flavor=elasticsearch", -1},
			{"8.20.0 flavor=elasticsearch", -1},
			{"2.20.0 flavor=opensearch", -1},
			{"8.19.5", -1},
		},
		"rabbitmq":   {{"3.8.34", 0}, {"3.12.14", 1}, {"4.1.8", 2}, {"3.13.0", -1}, {"4.2.0", -1}},
		"clickhouse": {{"22.7.0", -1}, {"22.8.21.38 replicated=yes", 1}, {"25.8.33.6 replicated=yes", 0}},
		"nginx":      {{"1.19.0", -1}, {"1.20.2", 1}, {"1.28.3", 0}, {"2.0.0", -1}},
		"haproxy":    {{"2.1.0", -1}, {"2.2.34", 2}, {"2.8.0", -1}, {"3.0.31", 1}, {"3.1.17", 0}, {"3.2.0", -1}},
		"docker": {
			{"20.9.99", -1}, {"20.10.0", 0}, {"22.99.99", 0}, {"23.0.0", 0}, {"27.0.0", 0},
		},
		"keepalived": {
			{"1.2.99", -1}, {"1.3.0", 0}, {"1.99.99", 0}, {"2.0.0", 0}, {"2.99.99", 0}, {"3.0.0", -1},
		},
		"otel-collector": {
			{"0.95.99", -1}, {"0.96.0", 0}, {"0.122.99", 0}, {"0.123.0", 0}, {"0.999.99", 0}, {"1.0.0", -1},
		},
		"tempo": {
			{"2.2.99", -1}, {"2.3.0", 0}, {"2.6.99", 0}, {"2.7.0", 0}, {"2.99.99", 0}, {"3.0.0", -1},
		},
		"loki": {
			{"2.8.99", -1}, {"2.9.0", 0}, {"2.99.99", 0}, {"3.0.0", 0}, {"3.99.99", 0}, {"4.0.0", -1},
		},
		"alertmanager": {
			{"0.24.99", -1}, {"0.25.0", 0}, {"0.27.99", 0}, {"0.28.0", 0}, {"0.99.99", 0}, {"1.0.0", -1},
		},
		"grafana": {
			{"9.4.99", -1}, {"9.5.0", 0}, {"10.99.99", 0}, {"11.0.0", 0}, {"12.99.99", 0}, {"13.0.0", -1},
		},
		"prometheus": {
			{"2.44.99", -1}, {"2.45.0", 0}, {"2.99.99", 0}, {"3.0.0", 0}, {"3.99.99", 0}, {"4.0.0", -1},
		},
		"sqlserver": {
			{"14.99.99", -1}, {"15.0.0", 1}, {"15.99.99", 1}, {"16.0.0", 0},
		},
		"oracle": {
			{"20.99.99", -1}, {"21.0.0", 0}, {"21.99.99", 0}, {"22.0.0", -1},
			{"22.99.99", -1}, {"23.0.0", 0}, {"23.99.99", 0}, {"24.0.0", -1},
		},
		"mongodb": {
			{"4.3.99", -1}, {"4.4.0", 0}, {"8.0.0", 0}, {"8.99.99", 0}, {"9.0.0", -1},
		},
		"etcd": {
			{"3.3.99", -1}, {"3.4.0", 0}, {"3.6.0", 0}, {"3.7.0", 0}, {"3.8.0", -1},
		},
		"rocketmq": {
			{"4.9.6", -1}, {"4.9.7", 0}, {"4.99.99", 0}, {"5.0.0", -1},
			{"5.3.0", -1}, {"5.3.1", 0}, {"5.99.99", 0}, {"6.0.0", -1},
		},
	}
	for component, ops := range built.byComponent {
		for _, op := range ops {
			cases := checks[op.ID]
			if len(cases) == 0 {
				cases = componentChecks[component]
			}
			if len(cases) == 0 && len(op.Variants) > 1 {
				t.Errorf("%s has no version test", op.ID)
			}
			for _, tc := range cases {
				t.Run(op.ID+"/"+tc.raw, func(t *testing.T) {
					parts := strings.Fields(tc.raw)
					raw, traits := parts[0], map[string]string{}
					if component == "mysql" {
						traits["flavor"] = "mysql"
						if strings.Contains(raw, "MariaDB") {
							traits["flavor"] = "mariadb"
						}
					}
					for _, feature := range parts[1:] {
						key, value, ok := strings.Cut(feature, "=")
						if !ok {
							t.Fatalf("invalid feature %q", feature)
						}
						traits[key] = value
					}
					info, _ := skilltool.LookupComponent(component)
					version, ok := skilltool.DetectedVersion(component, raw, traits)
					if !ok {
						t.Fatalf("invalid %s version %q", component, tc.raw)
					}
					got := -1
					for i, variant := range op.Variants {
						matches := version.Matches(variant.Versions)
						for k, want := range variant.When {
							have := version.Traits[k]
							matches = matches && (have == want || info.TraitAliases[k][have] == want)
						}
						if matches {
							got = i
							break
						}
					}
					if got != tc.want {
						t.Errorf("selected index %d, want %d", got, tc.want)
					}
				})
			}
		}
	}
}

func TestBuiltinNormalPatterns(t *testing.T) {
	built, err := loadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	samples := map[string]string{
		"zookeeper.four_letter":                       "imok",
		"orchestrator.problems":                       "[]",
		"orchestrator.replication_analysis_changelog": "[]",
	}
	for _, ops := range built.byComponent {
		for _, op := range ops {
			if op.NormalPattern == "" {
				continue
			}
			t.Run(op.ID, func(t *testing.T) {
				pattern, err := regexp.Compile(op.NormalPattern)
				if err != nil {
					t.Fatal(err)
				}
				if !pattern.MatchString(samples[op.ID]) || pattern.MatchString("unexpected failure") {
					t.Errorf("%q does not distinguish normal output", op.NormalPattern)
				}
			})
		}
	}
}

func TestSiteOperationOverrides(t *testing.T) {
	before := active.Load()
	t.Cleanup(func() { active.Store(before) })
	builtin, err := loadBuiltinOnce()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeSite(t, root, "override.yaml", `id: mysql.replica_status
title: 现场复制状态
timeout_seconds: 0
max_rows: 25
normal_pattern: "replica healthy"
variants:
  - versions: ">=8.4"
    sql: {statement: "SHOW REPLICA STATUS FOR CHANNEL 'main'", format: vertical}
`)
	writeSite(t, root, "disable.yaml", "id: mysql.lock_waits\ndisable: true\n")
	writeSite(t, root, "add.yaml", `id: redis.ping
component: redis
title: 连通性
intent: 返回实例是否应答。
variants:
  - redis: [PING]
`)
	activate, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	activate()
	mysql := Ops("mysql")
	if len(mysql) != len(builtin.byComponent["mysql"])-1 || mysql[0].ID != "mysql.replica_status" || mysql[0].Title != "现场复制状态" || mysql[0].TimeoutSeconds != 0 ||
		mysql[0].Tool().MaxRows != 25 || mysql[0].Tool().NormalPattern != "replica healthy" {
		t.Fatalf("active MySQL directory: %+v", mysql)
	}
	v := mysql[0].Variants
	parsed, _ := skilltool.DetectedVersion("mysql", "8.4.1", nil)
	if len(v) != 5 || !parsed.Matches(v[0].Versions) || !strings.Contains(v[0].Request.SQL.Statement, "'main'") ||
		v[1].Request.SQL.Statement != "SHOW REPLICA STATUS" {
		t.Fatalf("variant order: %+v", v)
	}
	v[0].Request.SQL.Statement = "changed"
	if Ops("mysql")[0].Variants[0].Request.SQL.Statement == "changed" {
		t.Fatal("returned operation can mutate the active directory")
	}
	redis := Ops("redis")
	if redis[len(redis)-1].Name != "ping" {
		t.Fatalf("site addition: %+v", redis)
	}
}

func TestUnsafeSiteOperationDoesNotActivate(t *testing.T) {
	root := t.TempDir()
	current := active.Load()
	writeSite(t, root, "unsafe.yaml", `id: mysql.replica_status
variants:
  - sql: {statement: "SELECT * FROM shop.orders"}
`)
	activate, err := build(root)
	if err == nil || activate != nil || !strings.Contains(err.Error(), "unsafe.yaml") ||
		!strings.Contains(err.Error(), "$.variants[0].sql") || !strings.Contains(err.Error(), "sql.source") {
		t.Fatalf("unsafe entry error: %v", err)
	}
	if active.Load() != current {
		t.Fatal("failed build changed the active directory")
	}
}

func writeSite(t *testing.T, root, name, content string) {
	t.Helper()
	dir := filepath.Join(root, SiteDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestSiteOperationRejectsUnboundedSelect(t *testing.T) {
	root := t.TempDir()
	writeSite(t, root, "missing-limit.yaml", `id: mysql.replica_status
variants:
  - sql: {statement: "SELECT * FROM information_schema.processlist"}
`)
	activate, err := build(root)
	if err == nil || activate != nil || !strings.Contains(err.Error(), "missing-limit.yaml") ||
		!strings.Contains(err.Error(), "$.variants[0].sql") || !strings.Contains(err.Error(), "sql.limit") {
		t.Fatalf("missing LIMIT error: %v", err)
	}
}

func TestSiteOperationRejectsExcessRows(t *testing.T) {
	root := t.TempDir()
	writeSite(t, root, "too-many-rows.yaml", "id: mysql.replica_status\nmax_rows: 1001\n")
	activate, err := build(root)
	if err == nil || activate != nil || !strings.Contains(err.Error(), "$.max_rows") {
		t.Fatalf("invalid max_rows error: %v", err)
	}
}

func TestSiteOperationChecksTraitsAndPrechecks(t *testing.T) {
	for _, tc := range []struct{ name, extra, want string }{
		{"valid", "requires: [{name: performance_schema, sql: {statement: 'SELECT @@performance_schema', format: batch-noheader}, expect: '1', message: '未开启'}]", ""},
		{"request", "requires: [{name: bad, sql: {statement: 'SELECT * FROM mysql.user'}, expect: '1', message: '未开启'}]", "sql.source"},
		{"regex", "requires: [{name: bad, sql: {statement: 'SELECT 1'}, expect: '[', message: '未开启'}]", "$.requires[0].expect"},
		{"message", "requires: [{name: bad, sql: {statement: 'SELECT 1'}, expect: '1', message: ' ' }]", "$.requires[0].message"},
		{"trait-value", "variants: [{when: {cluster: standalone}, sql: {statement: 'SHOW REPLICA STATUS'}}]", "$.variants[0].when.cluster"},
		{"trait-key", "variants: [{when: {role: primary}, sql: {statement: 'SHOW REPLICA STATUS'}}]", "$.variants[0].when.role"},
		{"old-flavor", "variants: [{flavor: mariadb, sql: {statement: 'SHOW REPLICA STATUS'}}]", "flavor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeSite(t, root, "check.yaml", "id: mysql.replica_status\n"+tc.extra+"\n")
			d, err := loadSite(root)
			if tc.want == "" {
				if err != nil || len(d.byComponent["mysql"][0].Requires) != 1 {
					t.Fatalf("load: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestBuiltinPrechecks(t *testing.T) {
	built, err := loadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]struct{ enabled, disabled string }{
		"performance_schema":           {"1", "0"},
		"statements_digest":            {"YES", "NO"},
		"track_counts":                 {"on", "off"},
		"pg_stat_statements_installed": {"1", ""},
		"pg_stat_statements_preloaded": {"auto_explain, pg_stat_statements", "auto_explain"},
		"pg_stat_statements_track":     {"top", "none"},
		"deadlock_history":             {"10", "0"},
		"metadata_lock":                {"1", "0"},
		"statement_summary":            {"ON", "OFF"},
		"latency_tracking":             {"latency-tracking\nyes", "latency-tracking\nno"},
		"latency_monitor":              {"latency-monitor-threshold\n1", "latency-monitor-threshold\n0"},
		"slowlog_threshold":            {"slowlog-log-slower-than\n0", "slowlog-log-slower-than\n-1"},
		"slowlog_retention":            {"slowlog-max-len\n1", "slowlog-max-len\n0"},
		"slow_query_log":               {"1", "0"},
		"hadr_enabled":                 {"is_hadr_enabled\thadr_manager_status\n1\t0", "is_hadr_enabled\thadr_manager_status\n0\t1"},
	}
	for _, ops := range built.byComponent {
		for _, op := range ops {
			checks := append([]skilltool.Precheck{}, op.Requires...)
			for _, variant := range op.Variants {
				checks = append(checks, variant.Requires...)
			}
			for _, check := range checks {
				t.Run(op.ID+"/"+check.Name, func(t *testing.T) {
					fixture, ok := fixtures[check.Name]
					if !ok {
						t.Fatal("missing enabled and disabled examples")
					}
					re, err := regexp.Compile("\\A(?:" + check.Expect + ")\\z")
					if err != nil {
						t.Fatal(err)
					}
					if !re.MatchString(fixture.enabled) || re.MatchString(fixture.disabled) || re.MatchString("") {
						t.Errorf("precheck %q does not distinguish enabled and disabled output", check.Expect)
					}
				})
			}
		}
	}
}
