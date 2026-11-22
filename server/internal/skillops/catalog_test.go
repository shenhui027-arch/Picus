package skillops

import (
	"os"
	"path/filepath"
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
	want := map[string]int{"redis": 6, "mysql": 4, "postgres": 4, "kafka": 6, "zookeeper": 1, "tidb": 5, "tidb-pd": 5, "starrocks": 5, "doris": 4}
	for component, count := range want {
		if got := len(built.byComponent[component]); got != count {
			t.Errorf("%s has %d operations, want %d", component, got, count)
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

func TestReplicationDialectRanges(t *testing.T) {
	built, err := loadBuiltinOnce()
	if err != nil {
		t.Fatal(err)
	}
	variants := built.byComponent["mysql"][0].Variants
	for raw, want := range map[string]string{"8.0.21": "SHOW SLAVE STATUS", "8.0.22": "SHOW REPLICA STATUS",
		"10.4.34-MariaDB": "SHOW SLAVE STATUS", "10.11.6-MariaDB": "SHOW REPLICA STATUS"} {
		parsed, ok := skilltool.ParseVersion("mysql", raw)
		if !ok {
			t.Fatalf("cannot parse %s", raw)
		}
		got := ""
		for _, v := range variants {
			if (v.Flavor == "" || v.Flavor == parsed.Flavor) && parsed.Matches(v.Versions) {
				got = v.Request.SQL.Statement
				break
			}
		}
		if got != want {
			t.Errorf("%s uses %q, want %q", raw, got, want)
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
	if len(mysql) != 3 || mysql[0].ID != "mysql.replica_status" || mysql[0].Title != "现场复制状态" || mysql[0].TimeoutSeconds != 0 ||
		mysql[0].Tool().MaxRows != 25 || mysql[0].Tool().NormalPattern != "replica healthy" {
		t.Fatalf("active MySQL directory: %+v", mysql)
	}
	v := mysql[0].Variants
	parsed, _ := skilltool.ParseVersion("mysql", "8.4.1")
	if len(v) != 4 || !parsed.Matches(v[0].Versions) || !strings.Contains(v[0].Request.SQL.Statement, "'main'") ||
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
