package skillops

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"picus/internal/catalog"
	"picus/internal/skilltool"
)

func TestBuiltinOperations(t *testing.T) {
	built, err := loadBuiltin()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"mysql": {"replica_status", "processlist", "lock_waits", "global_status", "buffer_pool", "settings", "deadlocks", "statement_digests", "tablespace_summary", "mariadb_tablespaces"},
		"postgres": {"activity", "lock_waits", "replication", "settings", "connections", "statement_extension", "replication_slots", "vacuum_stats", "vacuum_progress", "checkpoints", "wal_archive", "wal_generation"},
		"redis": {"info", "slowlog", "client_list", "role", "latency", "command_latency", "memory_stats", "settings", "cluster_mode", "cluster_health", "cluster_nodes"},
		"kafka": {"consumer_group_describe", "consumer_group_state", "topic_describe", "under_replicated_partitions", "offline_partitions", "under_min_isr", "broker_list", "topic_configs", "log_dirs", "quorum_status"},
		"zookeeper": {"four_letter"},
		"tidb": {"cluster_info", "store_status", "processlist", "lock_waits", "deadlocks", "slow_queries", "ddl_jobs", "resource_groups"},
		"tidb-pd": {"pd_stores", "pd_members", "pd_health", "pd_hotspot", "pd_region_check", "pd_schedule", "pd_schedulers"},
		"starrocks": {"backends", "frontends", "tablet_health", "compute_nodes", "running_queries", "load_jobs", "processlist"},
		"doris": {"backends", "frontends", "tablet_health", "active_queries", "processlist"},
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
	checks := map[string][]struct {
		raw  string
		want int
	}{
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
			{"2.8.2 zookeeper", -1},
			{"3.7.0 zookeeper", -1},
			{"3.0.0 kraft", 0},
			{"3.3.2 kraft", 0},
			{"3.9.1 kraft", 0},
			{"4.0.0 kraft", 0},
		},
		"tidb.resource_groups": {
			{"5.7.25-TiDB-v6.5.12", -1},
			{"5.7.25-TiDB-v7.0.0", -1},
			{"5.7.25-TiDB-v7.1.0", 0},
			{"5.7.25-TiDB-v7.5.1", 0},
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
		"doris.active_queries": {
			{"Doris-1.2.8", -1},
			{"Doris-2.0.0", -1},
			{"Doris-2.1.2", -1},
			{"Doris-2.1.3", 0},
			{"Doris-2.1.7", 0},
		},
		"postgres.replication": {
			{"9.6.24", 1},
			{"10.23", 0},
			{"11.22", 0},
			{"12.22", 0},
			{"13.21", 0},
			{"14.18", 0},
			{"15.13", 0},
			{"16.9", 0},
			{"17.5", 0},
		},
		"postgres.replication_slots": {
			{"9.6.24", 1},
			{"10.23", 0},
			{"11.22", 0},
			{"12.22", 0},
			{"13.21", 0},
			{"14.18", 0},
			{"15.13", 0},
			{"16.9", 0},
			{"17.5", 0},
		},
		"postgres.checkpoints": {
			{"9.6.24", 1},
			{"10.23", 1},
			{"11.22", 1},
			{"12.22", 1},
			{"13.21", 1},
			{"14.18", 1},
			{"15.13", 1},
			{"16.9", 1},
			{"17.5", 0},
		},
		"postgres.wal_generation": {
			{"9.6.24", -1},
			{"10.23", -1},
			{"11.22", -1},
			{"12.22", -1},
			{"13.21", -1},
			{"14.18", 0},
			{"15.13", 0},
			{"16.9", 0},
			{"17.5", 0},
		},
	}
	for component, ops := range built.byComponent {
		for _, op := range ops {
			if len(op.Variants) > 1 && len(checks[op.ID]) == 0 {
				t.Errorf("%s has no version test", op.ID)
			}
			for _, tc := range checks[op.ID] {
				t.Run(op.ID+"/"+tc.raw, func(t *testing.T) {
					raw, traits := tc.raw, map[string]string{}
					if component == "kafka" {
						raw, traits["mode"], _ = strings.Cut(raw, " ")
					} else if component == "mysql" {
						traits["flavor"] = "mysql"
						if strings.Contains(raw, "MariaDB") {
							traits["flavor"] = "mariadb"
						}
					}
					version, ok := skilltool.DetectedVersion(component, raw, traits)
					if !ok {
						t.Fatalf("invalid %s version %q", component, tc.raw)
					}
					got := -1
					for i, variant := range op.Variants {
						matches := version.Matches(variant.Versions)
						for k, want := range variant.When {
							matches = matches && version.Traits[k] == want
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
		"zookeeper.four_letter": "imok",
		"mysql.replica_status": "*************************** 1. row ***************************\n    Replica_IO_Running: Yes\n   Replica_SQL_Running: Yes\n Seconds_Behind_Source: 0\n         Last_IO_Errno: 0\n        Last_SQL_Errno: 0\n          Channel_Name:",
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
	if len(mysql) != len(before.byComponent["mysql"])-1 || mysql[0].ID != "mysql.replica_status" || mysql[0].Title != "现场复制状态" || mysql[0].TimeoutSeconds != 0 ||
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
