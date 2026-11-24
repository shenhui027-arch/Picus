package skilltool

import (
	"reflect"
	"strings"
	"testing"
)

func TestRegisteredComponents(t *testing.T) {
	want := []string{"alertmanager", "clickhouse", "docker", "dolphinscheduler", "doris", "elasticsearch", "etcd", "eureka", "grafana", "haproxy", "kafka", "keepalived", "loki", "mongodb", "mysql", "mysqlrouter", "nacos", "nginx", "oracle", "orchestrator", "otel-collector",
		"postgres", "prometheus", "proxysql", "rabbitmq", "redis", "rocketmq", "sqlserver", "starrocks", "tempo", "tidb", "tidb-pd", "zookeeper", "zookeeper-admin"}
	if !reflect.DeepEqual(Components, want) {
		t.Fatalf("registered names: %v", Components)
	}
	for _, tc := range []struct {
		name, protocol, address, config string
		tls                             bool
	}{
		{"alertmanager", ProtocolHTTP, "", "", true},
		{"clickhouse", ProtocolClickHouse, "", "", true},
		{"haproxy", ProtocolHTTP, "", "", true},
		{"elasticsearch", ProtocolHTTP, "", "", true},
		{"rabbitmq", ProtocolHTTP, "", "", true},
		{"mysqlrouter", ProtocolHTTP, "", "", true},
		{"orchestrator", ProtocolHTTP, "", "", true},
		{"nacos", ProtocolHTTP, "", "", true},
		{"eureka", ProtocolHTTP, "", "", true},
		{"dolphinscheduler", ProtocolHTTP, "", "", true},
		{"nginx", ProtocolHTTP, "", "", true},
		{"docker", ProtocolHTTP, DockerSocket, "", false},
		{"grafana", ProtocolHTTP, "", "", true},
		{"keepalived", ProtocolKeepalived, "", "", false},
		{"loki", ProtocolHTTP, "", "", true},
		{"otel-collector", ProtocolHTTP, "", "", true},
		{"prometheus", ProtocolHTTP, "", "", true},
		{"tempo", ProtocolHTTP, "", "", true},
		{"sqlserver", ProtocolSQLServer, "", "", true},
		{"oracle", ProtocolOracle, "", "", true},
		{"mongodb", ProtocolMongoDB, "", "", true},
		{"etcd", ProtocolEtcd, "", "", true},
		{"rocketmq", ProtocolRocketMQ, "", "", true},
		{"doris", ProtocolMySQL, "", ClientConfigMySQL, true},
		{"kafka", ProtocolKafka, "127.0.0.1:9092", ClientConfigKafka, true},
		{"mysql", ProtocolMySQL, "127.0.0.1:3306", ClientConfigMySQL, true},
		{"postgres", ProtocolPostgres, "127.0.0.1:5432", "", true},
		{"proxysql", ProtocolMySQL, "", "", true},
		{"zookeeper-admin", ProtocolHTTP, "", "", true},
		{"redis", ProtocolRedis, "127.0.0.1:6379", "", true},
		{"starrocks", ProtocolMySQL, "", ClientConfigMySQL, true},
		{"tidb", ProtocolMySQL, "", ClientConfigMySQL, true},
		{"tidb-pd", ProtocolHTTP, "", "", true},
		{"zookeeper", ProtocolZooKeeper, "127.0.0.1:2181", "", false},
	} {
		info, ok := LookupComponent(tc.name)
		if !ok || info.Name != tc.name || info.Protocol != tc.protocol || info.DefaultAddress != tc.address ||
			info.ClientConfig != tc.config || info.TLS != tc.tls {
			t.Errorf("%s registry entry: %+v", tc.name, info)
		}
		switch tc.protocol {
		case ProtocolMySQL, ProtocolPostgres:
			if info.SQL == nil || info.SQL.Family != tc.protocol || info.HTTP != nil {
				t.Errorf("%s SQL registry entry: %+v", tc.name, info)
			}
		case ProtocolClickHouse:
			if info.HTTP == nil || len(info.HTTP.Routes) != 2 || len(info.Traits["session_readonly"]) != 3 {
				t.Errorf("%s HTTP and traits: %+v", tc.name, info)
			}
		case ProtocolEtcd:
			if info.HTTP == nil || info.HTTP.Auth != HTTPAuthToken {
				t.Errorf("%s gateway token policy: %+v", tc.name, info)
			}
		case ProtocolHTTP:
			if info.HTTP == nil || len(info.HTTP.Routes) == 0 || info.SQL != nil ||
				checkHTTPRequest(info.HTTP, &HTTPRequest{Path: info.HTTP.ProbePath}) != nil {
				t.Errorf("%s HTTP registry entry: %+v", tc.name, info)
			}
		default:
			if info.SQL != nil || info.HTTP != nil {
				t.Errorf("%s has unexpected SQL or HTTP policy", tc.name)
			}
		}
	}
	if _, ok := LookupComponent("unknown"); ok {
		t.Fatal("unknown component exists")
	}
}

func TestMySQLFamilyPolicies(t *testing.T) {
	for _, tc := range []struct {
		component string
		shows     []string
		schema    string
	}{
		{"tidb", []string{"PROCESSLIST", "FULL PROCESSLIST", "STATUS", "GLOBAL STATUS", "STATUS LIKE 'x'", "GLOBAL STATUS LIKE 'x'", "VARIABLES LIKE 'x'", "GLOBAL VARIABLES LIKE 'x'", "CONFIG"}, "performance_schema"},
		{"starrocks", []string{"BACKENDS", "FRONTENDS", "COMPUTE NODES", "BROKER", "PROCESSLIST", "FULL PROCESSLIST", "VARIABLES LIKE 'x'", "GLOBAL VARIABLES LIKE 'x'", "PROC '/statistic'"}, "information_schema"},
		{"doris", []string{"BACKENDS", "FRONTENDS", "BROKER", "PROCESSLIST", "FULL PROCESSLIST", "VARIABLES LIKE 'x'", "GLOBAL VARIABLES LIKE 'x'", "PROC '/statistic'"}, "information_schema"},
	} {
		t.Run(tc.component, func(t *testing.T) {
			allowed := []string{"SELECT * FROM information_schema.tables LIMIT 10", "SELECT * FROM " + tc.schema + ".tables"}
			for _, form := range tc.shows {
				allowed = append(allowed, "SHOW "+form)
			}
			for _, sql := range allowed {
				for _, program := range []string{"mysql", "mariadb"} {
					if v := CheckArgv(tc.component, program, []string{"-B", "--execute=" + sql}); v != nil {
						t.Errorf("%s: %v", sql, v)
					}
				}
			}
			for _, sql := range []string{"SELECT * FROM app.orders", "SELECT * FROM mysql.user", "SHOW DATABASES",
				"SET x = 1", "SELECT 1; SELECT 2", "SELECT * FROM information_schema.tables INTO OUTFILE '/tmp/a'"} {
				if reason := CheckSQL(tc.component, sql); reason == "" {
					t.Errorf("allowed %s", sql)
				}
			}
		})
	}
	if CheckSQL("tidb", "SHOW BACKENDS") == "" || CheckSQL("doris", "SHOW COMPUTE NODES") == "" ||
		CheckSQL("starrocks", "SELECT * FROM performance_schema.threads") == "" {
		t.Fatal("accepted another component's system query")
	}
	if reason := CheckSQL(ComponentRedis, "SELECT 1"); !strings.Contains(reason, "not supported") {
		t.Errorf("unsupported SQL component: %q", reason)
	}
}
