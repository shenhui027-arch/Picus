//go:build linux

package skillclient

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kmsg"

	"picus/internal/skilltool"
)

// Keep the assertions that close research questions visible in the same record as the operations.
func recordITPending(t *testing.T, component, version, item string) {
	t.Helper()
	t.Cleanup(func() {
		if t.Skipped() {
			return
		}
		result := "通过"
		if t.Failed() {
			result = "失败，见测试输出"
		}
		itRecord(t, component, version, item, "-", result, "待实测条目")
	})
}

func TestITPendingMySQLHA(t *testing.T) {
	for _, tc := range []struct {
		env, series, flavor, cluster string
		pfsOff                       bool
	}{
		{"PICUS_IT_MARIADB106_ADDR", "10.6", "mariadb", "none", true},
		{"PICUS_IT_MARIADB1011_ADDR", "10.11", "mariadb", "none", true},
		{"PICUS_IT_MARIADB123_ADDR", "12.3", "mariadb", "none", true},
		{"PICUS_IT_MARIADB114_ADDR", "11.4", "mariadb", "none", true},
		{"PICUS_IT_MARIADB_GALERA_ADDR", "11.4", "mariadb", "galera", true},
		{"PICUS_IT_PXC57_ADDR", "5.7", "percona", "galera", false},
		{"PICUS_IT_PXC84_ADDR", "8.4", "percona", "galera", false},
		{"PICUS_IT_PXC_ADDR", "8.0", "percona", "galera", false},
		{"PICUS_IT_MYSQL57_GR_ADDR", "5.7", "mysql", "group-replication", false},
		{"PICUS_IT_MYSQL80_GR_ADDR", "8.0", "mysql", "group-replication", false},
		{"PICUS_IT_MYSQL97_GR_ADDR", "9.7", "mysql", "group-replication", false},
		{"PICUS_IT_MYSQL267_GR_ADDR", "26.7", "mysql", "group-replication", false},
		{"PICUS_IT_MYSQL_GR_ADDR", "8.4", "mysql", "group-replication", false},
	} {
		t.Run(tc.env, func(t *testing.T) {
			address := itEnv(t, tc.env)
			user, password := itEnv(t, "PICUS_IT_MYSQL_USER"), itEnv(t, "PICUS_IT_MYSQL_PASSWORD")
			target := func() *Target {
				conn := testTarget("mysql", address)
				conn.Username, conn.Password, conn.TLS = user, password, "disable"
				return conn
			}
			raw := itVersion(t, target(), tc.series, tc.flavor)
			recordITPending(t, "mysql", raw.Raw, "Pending MariaDB 2-3/2-4/2-7 与 MySQL 3-C1/3-C2")
			if raw.Traits["cluster"] != tc.cluster {
				t.Fatalf("cluster=%q, want %s", raw.Traits["cluster"], tc.cluster)
			}
			deadlocks := catalogOp(t, "mysql", "deadlocks")
			out, _, _, err := itOperation(t, target(), deadlocks, raw, nil)
			if err != nil || !(strings.Contains(out, "\tenabled") || strings.Contains(out, "\tdisabled")) {
				t.Fatalf("deadlock counter default state: %q, %v", out, err)
			}
			itRecord(t, "mysql", raw.Raw, "Pending 2-7 lock_deadlocks", "-", strings.TrimSpace(out), "默认值")
			if tc.cluster == "galera" {
				op := catalogOp(t, "mysql", "galera_status")
				out, selected, attempts, err := itOperation(t, target(), op, raw, nil)
				if err != nil || attempts != 1 || !strings.Contains(selected, "cluster=galera") ||
					!strings.Contains(strings.ToLower(out), "wsrep_local_state\t4") ||
					!strings.Contains(strings.ToLower(out), "wsrep_local_state_comment\tsynced") ||
					!strings.Contains(strings.ToLower(out), "wsrep_cluster_status\tprimary") {
					t.Fatalf("Galera state: variant=%s, output=%q, err=%v", selected, out, err)
				}
			}
			if tc.cluster == "group-replication" {
				op := catalogOp(t, "mysql", "group_members")
				out, selected, attempts, err := itOperation(t, target(), op, raw, nil)
				if err != nil || attempts != 1 || !strings.Contains(selected, "cluster=group-replication") ||
					!strings.Contains(out, "ONLINE") || tc.series != "5.7" && !strings.Contains(out, "PRIMARY") {
					t.Fatalf("GR state: variant=%s, output=%q, err=%v", selected, out, err)
				}
			}
			overrides := map[string]string{}
			if tc.pfsOff {
				op := catalogOp(t, "mysql", "statement_digests")
				out, selected, attempts, err := itOperation(t, target(), op, raw, nil)
				if err != nil || attempts != 0 || !strings.Contains(selected, "flavor=mariadb") ||
					!strings.Contains(out, "数据源未开启") {
					t.Fatalf("Performance Schema off: selected=%q attempts=%d output=%q err=%v", selected, attempts, out, err)
				}
				overrides["statement_digests"] = "unavailable"
			}
			runITOperations(t, target, raw, overrides)
		})
	}
}

func TestITPendingPostgresStandby(t *testing.T) {
	address := itEnv(t, "PICUS_IT_POSTGRES16_STANDBY_ADDR")
	user, password := itEnv(t, "PICUS_IT_POSTGRES_USER"), itEnv(t, "PICUS_IT_POSTGRES_PASSWORD")
	target := func() *Target {
		conn := testTarget("postgres", address)
		conn.Username, conn.Password = user, password
		return conn
	}
	raw := itVersion(t, target(), "16", "standby")
	recordITPending(t, "postgres", raw.Raw, "Pending 2-9/3-7 cascade replication")
	op := catalogOp(t, "postgres", "replication")
	out, variant, attempts, err := itOperation(t, target(), op, raw, nil)
	if err != nil || variant != ">=10 role=standby" || attempts != 1 ||
		!strings.Contains(out, "replay_lag_bytes") || !strings.Contains(out, "picus-cascade") {
		t.Fatalf("cascading standby: %s, %d attempts, output=%q, error=%v", variant, attempts, out, err)
	}
	runITOperations(t, target, raw, map[string]string{"replication": ">=10 role=standby"})
}

func TestITPendingProxySQL(t *testing.T) {
	address := itEnv(t, "PICUS_IT_PROXYSQL_ADDR")
	user, password := itEnv(t, "PICUS_IT_PROXYSQL_USER"), itEnv(t, "PICUS_IT_PROXYSQL_PASSWORD")
	target := func() *Target {
		conn := testTarget("proxysql", address)
		conn.Username, conn.Password = user, password
		return conn
	}
	raw := itVersion(t, target(), "2", "")
	recordITPending(t, "proxysql", raw.Raw, "Pending 3-C3 stats schema and reset refusal")
	itProbe(t, target(), "")
	runITOperations(t, target, raw, nil)
	for _, table := range []string{"stats.stats_mysql_query_digest_reset", "stats.stats_mysql_connection_pool_reset"} {
		_, err := itDiagnostic(t, target(), map[string]any{"statement": "SELECT count(*) FROM " + table + " LIMIT 1"})
		var refusal *skilltool.Violation
		if !errors.As(err, &refusal) || refusal.Rule != "request.side_effect" {
			t.Errorf("%s: expected side effect refusal, got %v", table, err)
		}
	}
}

func TestITPendingValkey(t *testing.T) {
	for _, tc := range []struct{ env, series string }{
		{"PICUS_IT_VALKEY8_ADDR", "8.1"},
		{"PICUS_IT_VALKEY9_ADDR", "9"},
	} {
		t.Run(tc.series, func(t *testing.T) {
			address := itEnv(t, tc.env)
			password := itEnv(t, "PICUS_IT_REDIS_PASSWORD")
			target := func() *Target {
				conn := testTarget("redis", address)
				conn.Password = password
				return conn
			}
			raw := itVersion(t, target(), tc.series, "valkey")
			recordITPending(t, "redis", raw.Raw, "Pending PR1/PR8/NR6 native version, ROLE, command logs")
			if raw.Traits["flavor"] != "valkey" {
				t.Fatalf("expected Valkey flavor, got %v", raw.Traits)
			}
			runITOperations(t, target, raw, nil)
			out, err := itDiagnostic(t, target(), map[string]any{"command": "INFO server"})
			if err != nil || !strings.Contains(out, "valkey_version:"+raw.Raw) {
				t.Fatalf("Valkey version did not come from valkey_version: %v", err)
			}
			out, err = itDiagnostic(t, target(), map[string]any{"command": "CLIENT LIST TYPE primary"})
			if err != nil {
				t.Fatalf("Valkey primary filter: %q, %v", out, err)
			}
			ctx := itFixtureContext(t)
			conn, err := newRedis(ctx, target(), Call{})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			value, err := conn.Do(ctx, "ROLE").Result()
			items, ok := value.([]any)
			if err != nil || !ok || len(items) == 0 || items[0] != "primary" && items[0] != "master" {
				t.Fatalf("Valkey standalone ROLE: %v", err)
			}
			role := items[0].(string)
			itRecord(t, "redis", raw.Raw, "Pending PR8 ROLE", "-", role, "独立主节点")
			out, err = itDiagnostic(t, target(), map[string]any{"command": "INFO keysizes"})
			if err != nil || strings.TrimSpace(out) != "" && !strings.Contains(strings.ToLower(out), "# keysizes") {
				t.Fatalf("Valkey keysizes payload did not match the expected section: %v", err)
			}
			itRecord(t, "redis", raw.Raw, "Pending NR2 Valkey keysizes", "-", strconv.FormatBool(strings.TrimSpace(out) != ""), "段是否存在")
		})
	}
}

func TestITPendingKafkaConsumerProtocol(t *testing.T) {
	address := itEnv(t, "PICUS_IT_KAFKA41_ADDR")
	target := testTarget("kafka", address)
	raw := itVersion(t, target, "4.1", "kraft")
	recordITPending(t, "kafka", raw.Raw, "Pending PK2/PK7/NK1 KIP-848 consumer group")
	version, _ := skilltool.DetectedVersion("kafka", raw.Raw, raw.Traits)
	if !version.Matches(">=4.1 <4.2") {
		t.Fatalf("Kafka 4.1 version guess = %q", raw.Raw)
	}
	op := catalogOp(t, "kafka", "consumer_group_state")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	for {
		out, _, _, err := itOperation(t, target, op, raw, map[string]any{"group": "picus-it-consumer"})
		if err == nil && strings.Contains(out, "type=consumer") && strings.Contains(out, "epoch=") &&
			(strings.Contains(out, "state=Stable") || strings.Contains(out, "state=Assigning") || strings.Contains(out, "state=Reconciling")) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("consumer group did not join: %q, %v", out, err)
		case <-time.After(time.Second):
		}
	}
	client, _, _, err := connectKafka(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	request := kmsg.NewPtrDescribeGroupsRequest()
	request.Groups = []string{"picus-it-consumer"}
	response, err := request.RequestWith(ctx, client)
	if err != nil || len(response.Groups) != 1 {
		t.Fatalf("classic DescribeGroups against consumer protocol: %v", err)
	}
	if err := kerr.ErrorForCode(response.Groups[0].ErrorCode); err != nil && !errors.Is(err, kerr.GroupIDNotFound) {
		t.Fatalf("unexpected classic DescribeGroups result: %v", err)
	}
	itRecord(t, "kafka", raw.Raw, "Pending PK2 legacy DescribeGroups", "-", strconv.Itoa(int(response.Groups[0].ErrorCode)), "KIP-1043")
}

func TestITPendingZooKeeperAdminServer(t *testing.T) {
	address := itEnv(t, "PICUS_IT_ZOOKEEPER_SRVR_ADDR")
	adminAddress := itEnv(t, "PICUS_IT_ZOOKEEPER_ADMIN_ADDR")
	tcp := testTarget("zookeeper", address)
	raw := itVersion(t, tcp, "3.9", "")
	recordITPending(t, "zookeeper", raw.Raw, "Pending PZ1/NZ1/NZ2 srvr-only and AdminServer")
	word := catalogOp(t, "zookeeper", "four_letter")
	out, _, _, err := itOperation(t, tcp, word, raw, map[string]any{"word": "srvr"})
	if err != nil || !strings.Contains(out, "Mode:") {
		t.Fatalf("srvr: %q, %v", out, err)
	}
	for _, name := range []string{"mntr", "ruok", "conf", "stat"} {
		_, _, _, err := itOperation(t, tcp, word, raw, map[string]any{"word": name})
		requireKind(t, err, KindServer)
		if !strings.Contains(err.Error(), "AdminServer") {
			t.Fatalf("%s did not identify the AdminServer fallback: %v", name, err)
		}
	}
	target := func() *Target { return testTarget("zookeeper-admin", adminAddress) }
	itProbe(t, target(), "")
	runITOperations(t, target, raw, nil)
}

func TestITPendingRedis8Cluster(t *testing.T) {
	address := itEnv(t, "PICUS_IT_REDIS8_CLUSTER_ADDR")
	password := itEnv(t, "PICUS_IT_REDIS_PASSWORD")
	target := func() *Target {
		conn := testTarget("redis", address)
		conn.Password = password
		return conn
	}
	raw := itVersion(t, target(), "8", "cluster")
	recordITPending(t, "redis", raw.Raw, "Pending NR9 cluster shards and bus links")
	for _, name := range []string{"cluster_health", "cluster_nodes", "cluster_shards", "cluster_links"} {
		t.Run(name, func(t *testing.T) {
			op := catalogOp(t, "redis", name)
			runITOperation(t, target, raw, variantName(op.Variants[0]), op, nil, "")
		})
	}
}

func TestITPendingRedisLatencyTracking(t *testing.T) {
	address := itEnv(t, "PICUS_IT_REDIS8_ADDR")
	target := testTarget("redis", address)
	target.Password = itEnv(t, "PICUS_IT_REDIS_PASSWORD")
	raw := itVersion(t, target, "8", "redis")
	recordITPending(t, "redis", raw.Raw, "Pending PR4 latency-tracking disabled")
	ctx := itFixtureContext(t)
	admin, err := newRedis(ctx, target, Call{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	old, err := admin.ConfigGet(ctx, "latency-tracking").Result()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.ConfigSet(ctx, "latency-tracking", old["latency-tracking"]).Err() })
	if err := admin.ConfigSet(ctx, "latency-tracking", "no").Err(); err != nil {
		t.Fatal(err)
	}
	op := catalogOp(t, "redis", "command_latency")
	out, _, attempts, err := itOperation(t, target, op, raw, nil)
	if err != nil || attempts != 0 || !strings.Contains(out, "数据源未开启") {
		t.Fatalf("latency tracking off: attempts=%d, out=%q, err=%v", attempts, out, err)
	}
}
