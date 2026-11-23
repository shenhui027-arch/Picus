package skilltool

import "testing"

func TestClickHouseRequestPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		allowed   bool
	}{
		{"columns and filter", "SELECT name, free_space FROM system.disks WHERE free_space > 1 ORDER BY free_space LIMIT 20", true},
		{"aggregate", "SELECT database, count() AS n FROM system.parts WHERE active GROUP BY database ORDER BY n DESC LIMIT 30", true},
		{"bounded text", "SELECT substring(query, 1, 120) AS query FROM system.processes LIMIT 10", true},
		{"failed replication metadata", "SELECT num_tries FROM system.replication_queue WHERE num_tries > 0 OR last_exception != '' LIMIT 50", true},
		{"raw exception predicate", "SELECT num_tries FROM system.replication_queue WHERE last_exception LIKE '%fixture%' LIMIT 50", false},
		{"keeper metadata", "SELECT name, numChildren FROM system.zookeeper WHERE path = '/clickhouse/tables' LIMIT 50", true},
		{"settings name and value", "SELECT name, value FROM system.settings WHERE name IN ('readonly') LIMIT 1", true},
		{"bounded logs", "SELECT event_time, exception_code FROM system.query_log WHERE event_date >= today() - 1 AND event_time > now() - INTERVAL 180 MINUTE AND exception_code != 0 LIMIT 1", true},
		{"business source", "SELECT name FROM app.tables LIMIT 1", false},
		{"sensitive table", "SELECT name FROM system.users LIMIT 1", false},
		{"unqualified source", "SELECT name FROM disks LIMIT 1", false},
		{"table function syntax", "SELECT number FROM numbers(100) LIMIT 10", false},
		{"sensitive source nested", "SELECT name FROM system.disks WHERE name IN (SELECT name FROM system.users LIMIT 1) LIMIT 1", false},
		{"multiple sources", "SELECT name FROM system.disks, system.tables LIMIT 1", false},
		{"settings clause", "SELECT name FROM system.disks LIMIT 1 SETTINGS max_threads = 1", false},
		{"output clause", "SELECT name FROM system.disks LIMIT 1 FORMAT JSON", false},
		{"comment", "SELECT name FROM system./* comment */disks LIMIT 1", false},
		{"multiple statements", "SELECT name FROM system.disks LIMIT 1; SELECT name FROM system.disks LIMIT 1", false},
		{"statement kind", "SHOW TABLES", false},
		{"sensitive column", "SELECT engine_full FROM system.tables LIMIT 1", false},
		{"wildcard", "SELECT * FROM system.tables LIMIT 1", false},
		{"raw query text", "SELECT query FROM system.processes LIMIT 1", false},
		{"text with misleading alias", "SELECT left(query, 100) AS user FROM system.processes LIMIT 1", false},
		{"text too large", "SELECT left(query, 201) AS query FROM system.processes LIMIT 1", false},
		{"text ordering", "SELECT query_id FROM system.processes ORDER BY query LIMIT 1", false},
		{"keeper payload", "SELECT value FROM system.zookeeper WHERE path = '/' LIMIT 1", false},
		{"keeper path", "SELECT name FROM system.zookeeper WHERE path = '/other' LIMIT 1", false},
		{"keeper alias", "SELECT name AS path FROM system.zookeeper WHERE path = '/' LIMIT 1", false},
		{"settings value without name", "SELECT value FROM system.settings WHERE changed LIMIT 1", false},
		{"settings duplicate value", "SELECT name, value, value FROM system.settings WHERE changed LIMIT 1", false},
		{"settings value in condition", "SELECT name FROM system.settings WHERE value = '0' LIMIT 1", false},
		{"logs without date boundary", "SELECT event_time FROM system.query_log WHERE event_time > now() - INTERVAL 30 MINUTE LIMIT 1", false},
		{"logs outside window", "SELECT event_time FROM system.part_log WHERE event_date >= today() - 1 AND event_time > now() - INTERVAL 181 MINUTE LIMIT 1", false},
		{"logs with alternate predicate", "SELECT event_time FROM system.query_log WHERE event_date >= today() - 1 AND event_time > now() - INTERVAL 30 MINUTE AND exception_code = 60 OR exception_code = 0 LIMIT 1", false},
		{"logs with shadowed bound", "SELECT exception_code AS event_date FROM system.query_log WHERE event_date >= today() - 1 AND event_time > now() - INTERVAL 30 MINUTE LIMIT 1", false},
		{"unbounded parts", "SELECT partition FROM system.parts LIMIT 1", false},
		{"unbounded rows", "SELECT name FROM system.disks LIMIT 1001", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Request{SQL: &SQLRequest{Statement: tc.sql}}
			if v := CheckRequest("clickhouse", r); (v == nil) != tc.allowed {
				t.Fatalf("allowed=%t, got %v", tc.allowed, v)
			}
		})
	}
}

func TestS2BHTTPRoutes(t *testing.T) {
	for _, tc := range []struct {
		component, path string
		query           map[string]string
		allowed         bool
	}{
		{"nginx", "/nginx_status", nil, true},
		{"nginx", "/", nil, false},
		{"nginx", "/anything", nil, false},
		{"nginx", "/nginx_status", map[string]string{"a": "1"}, false},
		{"haproxy", "/stats/csv", nil, true},
		{"haproxy", "/stats/csv", map[string]string{"scope": "web-main.1"}, true},
		{"haproxy", "/stats/process", nil, true},
		{"haproxy", "/stats;json", nil, false},
		{"haproxy", "/stats;typed", nil, false},
		{"haproxy", "/stats", nil, false},
		{"haproxy", "/stats/csv", map[string]string{"scope": "web;csv"}, false},
		{"haproxy", "/stats/csv", map[string]string{"action": "disable"}, false},
		{"haproxy", "/stats/csv", map[string]string{"b": "web", "s": "srv"}, false},
		{"haproxy", "/stats/process", map[string]string{"scope": "app"}, false},
		{"clickhouse", "/replicas_status", map[string]string{"verbose": "1"}, true},
		{"clickhouse", "/ping", nil, true},
		{"clickhouse", "/replicas_status", map[string]string{"verbose": "true"}, false},
		{"clickhouse", "/ping", map[string]string{"query": "SELECT 1"}, false},
		{"clickhouse", "/", nil, false},
	} {
		t.Run(tc.component+tc.path, func(t *testing.T) {
			r := Request{HTTP: &HTTPRequest{Path: tc.path, Query: tc.query}}
			if v := CheckRequest(tc.component, r); (v == nil) != tc.allowed {
				t.Fatalf("allowed=%t, query=%v, got %v", tc.allowed, tc.query, v)
			}
		})
	}
}

func TestS2BRegisteredStatusEndpoints(t *testing.T) {
	for _, tc := range []struct {
		component, statusPath, statsURI, path, query string
		valid                                        bool
	}{
		{"nginx", "", "", "/nginx_status", "", true},
		{"nginx", "/internal/stub-status", "", "/internal/stub-status", "", true},
		{"nginx", "//other/status", "", "", "", false},
		{"nginx", "/a/../status", "", "", "", false},
		{"nginx", "/a/./status", "", "", "", false},
		{"nginx", "/status?x=1", "", "", "", false},
		{"nginx", "/a/%2fstatus", "", "", "", false},
		{"haproxy", "", "", "/stats", "", true},
		{"haproxy", "", "/haproxy?stats", "/haproxy", "stats", true},
		{"haproxy", "", "/stats?bad", "", "", false},
		{"haproxy", "", "/stats;csv", "", "", false},
		{"haproxy", "", "/stats?stats#fragment", "", "", false},
		{"haproxy", "/nginx_status", "/stats", "", "", false},
		{"clickhouse", "/status", "", "", "", false},
	} {
		t.Run(tc.component+"/"+tc.statusPath+tc.statsURI, func(t *testing.T) {
			path, query, valid := StatusEndpoint(tc.component, tc.statusPath, tc.statsURI)
			if valid != tc.valid || valid && (path != tc.path || query != tc.query) {
				t.Fatalf("unexpected endpoint: %q, %q, valid=%t", path, query, valid)
			}
		})
	}
}
