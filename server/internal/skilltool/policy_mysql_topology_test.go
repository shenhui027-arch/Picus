package skilltool

import (
	"strings"
	"testing"
)

func TestMySQLTopologyHTTPPolicy(t *testing.T) {
	for _, tc := range []struct {
		component, path string
		query           map[string]string
		allowed         bool
	}{
		{"mysqlrouter", MySQLRouterStatus, nil, true},
		{"mysqlrouter", MySQLRouterPrefix + "/routes/route-1/blockedHosts", nil, true},
		{"mysqlrouter", MySQLRouterPrefix + "/routes/route-1/blocked_hosts", nil, false},
		{"mysqlrouter", MySQLRouterPrefix + "/router/config", nil, false},
		{"mysqlrouter", MySQLRouterPrefix + "/routing/guidelines/schema", nil, false},
		{"mysqlrouter", MySQLRouterPrefix + "/routes/../connections", nil, false},
		{"mysqlrouter", MySQLRouterPrefix + "/routes/route%2fsecret/health", nil, false},
		{"mysqlrouter", MySQLRouterPrefix + "/routes/route-1/connections", map[string]string{"limit": "1"}, false},
		{"orchestrator", "/api/instance/fixture-node/65535", nil, true},
		{"orchestrator", "/api/instance/fixture-node/65536", nil, false},
		{"orchestrator", "/api/instance/fixture-node/0", nil, false},
		{"orchestrator", "/api/instance/fixture:3306/3306", nil, false},
		{"orchestrator", "/api/instance/fixture%2fnested/3306", nil, false},
		{"orchestrator", "/api/replication-analysis/instance/fixture/3306", nil, true},
		{"orchestrator", "/api/topology/fixture:3306", nil, true},
		{"orchestrator", "/api/topology/.", nil, false},
		{"orchestrator", "/api/search", map[string]string{"s": "fixture:3306"}, true},
		{"orchestrator", "/api/search", map[string]string{"s": "*"}, false},
		{"orchestrator", "/api/search", nil, false},
		{"orchestrator", "/api/search/fixture", map[string]string{"s": "other"}, false},
		{"orchestrator", "/api/audit/instance/fixture/3306/1000", nil, true},
		{"orchestrator", "/api/audit-recovery/1001", nil, false},
		{"orchestrator", "/api/audit-recovery/id/2147483648", nil, true},
		{"orchestrator", "/api/audit-recovery/id/2147483649", nil, false},
		{"orchestrator", "/api/audit-recovery/cluster/fixture:3306/0", map[string]string{"unacknowledged": "true"}, true},
		{"orchestrator", "/api/audit-recovery", map[string]string{"unacknowledged": "false"}, false},
		{"orchestrator", "/api/audit-failure-detection", map[string]string{"unacknowledged": "true"}, false},
		{"orchestrator", "/api/discovery-metrics-aggregated/600", nil, true},
		{"orchestrator", "/api/discovery-metrics-aggregated/601", nil, false},
		{"orchestrator", "/api/discovery-metrics-raw/60", nil, false},
		{"orchestrator", "/api/leader-check/200", nil, false},
		{"orchestrator", "/api/cluster/alias/fixture", nil, false},
	} {
		t.Run(tc.component+tc.path, func(t *testing.T) {
			request := Request{HTTP: &HTTPRequest{Path: tc.path, Query: tc.query}}
			if v := CheckRequest(tc.component, request); (v == nil) != tc.allowed {
				t.Fatalf("allowed=%t, got %v", tc.allowed, v)
			}
		})
	}
}

func TestOrchestratorRefusesSideEffectGET(t *testing.T) {
	for _, path := range strings.Fields(`
		tag/fixture/3306/name/value untag/fixture/3306/name untag-all/fixture/3306
		snapshot-topologies submit-masters-to-kv-stores headers resolve/fixture/3306
		relocate/fixture/3306/new/3306 relocate-below/fixture/3306/new/3306 relocate-slaves/fixture/3306/new/3306
		regroup-slaves/fixture/3306 move-up/fixture/3306 move-up-slaves/fixture/3306 move-below/fixture/3306/new/3306
		move-equivalent/fixture/3306/new/3306 repoint/fixture/3306 repoint-slaves/fixture/3306
		make-co-master/fixture/3306 enslave-siblings/fixture/3306 enslave-master/fixture/3306 master-equivalent/fixture/3306
		regroup-slaves-bls/fixture/3306 move-below-gtid/fixture/3306/new/3306 move-slaves-gtid/fixture/3306/new/3306
		regroup-slaves-gtid/fixture/3306 match/fixture/3306 match-below/fixture/3306/new/3306 match-up/fixture/3306
		match-slaves/fixture/3306 match-up-slaves/fixture/3306 regroup-slaves-pgtid/fixture/3306 make-master/fixture/3306 make-local-master/fixture/3306
		enable-gtid/fixture/3306 disable-gtid/fixture/3306 gtid-errant-reset-master/fixture/3306 gtid-errant-inject-empty/fixture/3306
		skip-query/fixture/3306 start-slave/fixture/3306 restart-slave/fixture/3306 stop-slave/fixture/3306 stop-slave-nice/fixture/3306
		reset-slave/fixture/3306 detach-slave/fixture/3306 reattach-slave/fixture/3306 detach-slave-master-host/fixture/3306
		reattach-slave-master-host/fixture/3306 restart-slave-statements/fixture/3306 delay-replication/fixture/3306/10
		flush-binary-logs/fixture/3306 purge-binary-logs/fixture/3306
		enable-semi-sync-master/fixture/3306 disable-semi-sync-master/fixture/3306 enable-semi-sync-replica/fixture/3306
		disable-semi-sync-replica/fixture/3306 set-read-only/fixture/3306 set-writeable/fixture/3306 kill-query/fixture/3306/1
		recover/fixture/3306 recover-lite/fixture/3306 graceful-master-takeover/fixture graceful-master-takeover-auto/fixture
		force-master-failover/fixture force-master-takeover/fixture register-candidate/fixture/3306/prefer
		discover/fixture/3306 async-discover/fixture/3306 refresh/fixture/3306 forget/fixture/3306 forget-cluster/fixture
		reload-cluster-alias set-cluster-alias/fixture/other begin-maintenance/fixture/3306/operator/reason
		end-maintenance/1 end-maintenance/fixture/3306 begin-downtime/fixture/3306/operator/reason/1m end-downtime/fixture/3306
		ack-recovery/1 ack-all-recoveries enable-global-recoveries disable-global-recoveries reload-configuration
		reset-hostname-resolve-cache register-hostname-unresolve/fixture/alias deregister-hostname-unresolve/fixture
		grab-election reelect raft-add-peer/fixture raft-remove-peer/fixture raft-yield raft-yield-hint/fixture
		raft-snapshot raft-follower-health-report/fixture locate-gtid-errant/fixture/3306
		can-replicate-from/fixture/3306/new/3306 can-replicate-from-gtid/fixture/3306/new/3306 last-pseudo-gtid/fixture/3306
		bulk-instances bulk-promotion-rules cluster-pool-instances heuristic-cluster-pool-instances heuristic-cluster-pool-lag
		submit-pool-instances agents agent/fixture agent-umount/fixture agent-mount/fixture agent-create-snapshot/fixture
		agent-removelv/fixture agent-mysql-stop/fixture agent-mysql-start/fixture agent-seed/fixture agent-abort-seed/fixture
		agent-custom-command/fixture agent-active-seeds/fixture agent-recent-seeds/fixture agent-seed-details/fixture agent-seed-states/fixture seeds
	`) {
		t.Run(path, func(t *testing.T) {
			if v := CheckRequest("orchestrator", Request{HTTP: &HTTPRequest{Path: "/api/" + path}}); v == nil {
				t.Fatal("accepted excluded GET")
			}
		})
	}
}

func TestTopologyPathRendering(t *testing.T) {
	for _, tc := range []struct {
		component, template, value string
		allowed                    bool
	}{
		{"elasticsearch", "/_cat/thread_pool/{{value}}", "write,search", true},
		{"elasticsearch", "/_cat/thread_pool/{{value}}", "write,unknown", false},
		{"elasticsearch", "/_plugins/_ism/explain/{{value}}", "it-logs-*", true},
		{"elasticsearch", "/_plugins/_ism/explain/{{value}}", "it-logs-*/_search", false},
		{"elasticsearch", "/_plugins/_ism/explain/prefix-{{value}}", "*", false},
		{"orchestrator", "/api/topology/{{value}}", "fixture:3306", true},
		{"orchestrator", "/api/audit-recovery-steps/{{value}}", "1700000000:" + strings.Repeat("a", 64), true},
		{"orchestrator", "/api/topology/{{value}}", "fixture/3306", false},
	} {
		t.Run(tc.template+"/"+tc.value, func(t *testing.T) {
			request := Request{HTTP: &HTTPRequest{Path: tc.template}}
			_, err := RenderRequest(tc.component, request, map[string]string{"value": tc.value})
			if (err == nil) != tc.allowed {
				t.Fatalf("allowed=%t, got %v", tc.allowed, err)
			}
		})
	}
}

func TestGaleraDiagnosticProjection(t *testing.T) {
	for _, tc := range []struct {
		query   string
		allowed bool
	}{
		{galeraProviderQuery, true},
		{strings.Replace(galeraProviderQuery, "gcache", "secret", 1), false},
		{galeraProviderQuery + ", @@GLOBAL.wsrep_provider_options", false},
		{"SELECT REGEXP_SUBSTR('plain','plain')", false},
		{"SELECT @@GLOBAL.wsrep_provider_options", false},
		{"SELECT @@GLOBAL.wsrep_sst_auth", false},
		{"SELECT @@GLOBAL.wsrep_provider_socket_ssl_cert", false},
		{"SELECT @@GLOBAL.wsrep_on", true},
		{"SELECT variable_name, variable_value FROM information_schema.global_variables WHERE variable_name IN ('wsrep_sync_wait','wsrep_on') ORDER BY variable_name", true},
		{"SELECT variable_name, variable_value FROM information_schema.global_variables WHERE variable_name IN ('wsrep_sst_auth') LIMIT 1", false},
		{"SELECT variable_value AS redirect FROM performance_schema.global_variables", false},
		{"SELECT * FROM performance_schema.variables_by_thread", false},
		{"SELECT * FROM mysql.wsrep_streaming_log", false},
		{"SHOW GLOBAL VARIABLES LIKE 'wsrep%'", false},
		{"SHOW GLOBAL VARIABLES LIKE 'wsrep_sst_auth';", false},
		{"SHOW GLOBAL VARIABLES LIKE 'wsrep_on'", true},
		{"SHOW GLOBAL STATUS LIKE 'wsrep%'", false},
	} {
		t.Run(tc.query[:min(len(tc.query), 96)], func(t *testing.T) {
			request := Request{SQL: &SQLRequest{Statement: tc.query}}
			for _, check := range []func(string, Request) *Violation{CheckRequest, CheckOperationRequest} {
				if v := check("mysql", request); (v == nil) != tc.allowed {
					t.Fatalf("allowed=%t, got %v", tc.allowed, v)
				}
			}
		})
	}
	for _, query := range []string{"SHOW GLOBAL VARIABLES LIKE 'wsrep%'", "SELECT @@GLOBAL.wsrep_provider_options", "SELECT * FROM performance_schema.global_variables"} {
		if CheckSQL("mysql", query) == "" {
			t.Errorf("legacy MySQL policy accepted %s", query)
		}
	}
	if CheckRequest("tidb", Request{SQL: &SQLRequest{Statement: galeraProviderQuery}}) == nil {
		t.Fatal("Galera projection allowed for TiDB")
	}
}
