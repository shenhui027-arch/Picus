package skillclient

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"picus/internal/skillops"
	"picus/internal/skilltool"
)

func catalogOp(t *testing.T, component, name string) skillops.Op {
	t.Helper()
	for _, op := range skillops.Ops(component) {
		if op.Name == name {
			return op
		}
	}
	t.Fatalf("missing catalog operation %s.%s", component, name)
	return skillops.Op{}
}

func TestSelectVariants(t *testing.T) {
	mysql := []skilltool.Variant{
		{Versions: ">=26.7", When: map[string]string{"flavor": "mysql"}},
		{Versions: ">=9.7 <26.7", When: map[string]string{"flavor": "mysql"}},
		{Versions: ">=8.0", When: map[string]string{"flavor": "mysql", "cluster": "galera"}},
		{Versions: ">=8.0", When: map[string]string{"flavor": "mysql", "cluster": "group-replication"}},
		{Versions: ">=11.4", When: map[string]string{"flavor": "mariadb", "cluster": "galera"}},
		{Versions: ">=8.0", When: map[string]string{"flavor": "mysql"}},
	}
	redis := []skilltool.Variant{
		{Versions: ">=8", When: map[string]string{"flavor": "valkey", "role": "replica"}},
		{Versions: ">=7.2", When: map[string]string{"flavor": "redis"}},
	}
	postgres := []skilltool.Variant{
		{Versions: ">=16", When: map[string]string{"role": "standby"}},
		{Versions: ">=16", When: map[string]string{"role": "primary"}},
	}
	starrocks := []skilltool.Variant{{Versions: ">=3.3", When: map[string]string{"mode": "shared-data"}}}
	kafka := catalogOp(t, "kafka", "quorum_status").Variants
	for _, tc := range []struct {
		name, component, raw string
		traits               map[string]string
		variants             []skilltool.Variant
		order                []int
	}{
		{"MySQL 8.4", "mysql", "8.4.3", map[string]string{"flavor": "mysql", "cluster": "none"}, mysql, []int{5}},
		{"MySQL 9.7", "mysql", "9.7", map[string]string{"flavor": "mysql"}, mysql, []int{1}},
		{"MySQL 26.7", "mysql", "26.7.1", map[string]string{"flavor": "mysql"}, mysql, []int{0}},
		{"MariaDB Galera", "mysql", "5.5.5-11.4.3-MariaDB", map[string]string{"flavor": "mariadb", "cluster": "galera"}, mysql, []int{4}},
		{"PXC Galera", "mysql", "8.0.36-28.1", map[string]string{"flavor": "percona", "cluster": "galera"}, mysql, []int{2}},
		{"Group Replication", "mysql", "8.4.3", map[string]string{"flavor": "mysql", "cluster": "group-replication"}, mysql, []int{3}},
		{"unknown cluster", "mysql", "8.4", map[string]string{"flavor": "mysql"}, mysql, []int{2, 3, 5}},
		{"Redis 7.2", "redis", "7.2.4", map[string]string{"flavor": "redis"}, redis, []int{1}},
		{"Valkey 8", "redis", "8.0.1", map[string]string{"flavor": "valkey", "role": "replica"}, redis, []int{0}},
		{"Postgres primary", "postgres", "16.4", map[string]string{"role": "primary"}, postgres, []int{1}},
		{"Postgres standby", "postgres", "16.4", map[string]string{"role": "standby"}, postgres, []int{0}},
		{"Postgres unknown role", "postgres", "16.4", nil, postgres, []int{0, 1}},
		{"StarRocks shared-data", "starrocks", "3.3.1-release", map[string]string{"mode": "shared-data"}, starrocks, []int{0}},
		{"Kafka KRaft", "kafka", "4.0", map[string]string{"mode": "kraft"}, kafka, []int{0}},
		{"Kafka ZooKeeper with unknown version", "kafka", "", map[string]string{"mode": "zookeeper"}, kafka, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := selectVariants(tc.component, Detected{Raw: tc.raw, Traits: tc.traits}, tc.variants)
			if !slices.Equal(order, tc.order) {
				t.Fatalf("order %v, want %v", order, tc.order)
			}
		})
	}
}

func TestRunOperationAttempts(t *testing.T) {
	op := &skilltool.Operation{Name: "replicas", Variants: []skilltool.Variant{
		{Versions: ">=8.0.22", Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SHOW REPLICA STATUS"}}},
		{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SHOW SLAVE STATUS"}}},
	}}
	for _, tc := range []struct {
		name, version string
		first, last   error
		want          string
		attempts      int
	}{
		{"server fallback", "", Errorf(KindServer, "syntax error"), nil, "any", 2},
		{"auth stops", "", Errorf(KindAuth, "access denied"), nil, ">=8.0.22", 1},
		{"known match stops", "8.4.3", Errorf(KindServer, "syntax error"), nil, ">=8.0.22", 1},
		{"keeps the last error", "", Errorf(KindServer, "syntax error"), Errorf(KindServer, "missing view"), "any", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs := 0
			variant, attempts, _, err := RunOperation("mysql", Detected{Raw: tc.version}, op, nil, func(call Call) error {
				if want := op.Variants[runs].Request.SQL.Statement; call.Request.SQL.Statement != want {
					t.Errorf("run %d: got %q, want %q", runs, call.Request.SQL.Statement, want)
				}
				runs++
				if runs == 1 {
					return tc.first
				}
				return tc.last
			}, nil)
			wantErr := tc.last
			if tc.attempts == 1 {
				wantErr = tc.first
			}
			if variant != tc.want || attempts != tc.attempts || runs != attempts || !errors.Is(err, wantErr) {
				t.Fatalf("got %q, attempts=%d, runs=%d, err=%v", variant, attempts, runs, err)
			}
		})
	}
}

func TestRunOperationChecksDataSource(t *testing.T) {
	op := &skilltool.Operation{Name: "events", Requires: []skilltool.Precheck{
		{Name: "server", Request: skilltool.Request{Redis: []string{"PING"}}, Expect: "PONG", Message: "无响应"},
	}, Variants: []skilltool.Variant{{
		Requires: []skilltool.Precheck{{
			Name: "latency", Request: skilltool.Request{Redis: []string{"CONFIG", "GET", "latency-tracking"}},
			Expect: "latency-tracking\nyes", Message: "延迟统计未开启",
		}},
		Request: skilltool.Request{Redis: []string{"INFO", "latencystats"}},
	}}}
	for _, probeErr := range []error{nil, Errorf(KindServer, "unsupported")} {
		var calls []string
		_, attempts, unavailable, err := RunOperation("redis", Detected{Raw: "8.0.1"}, op, nil, func(Call) error {
			t.Fatal("unavailable operation ran")
			return nil
		}, func(call Call) (string, error) {
			calls = append(calls, call.Request.Redis[0])
			if len(calls) == 1 {
				return "PONG\n", nil
			}
			return "latency-tracking\nno\n", probeErr
		})
		if err != nil || attempts != 0 || unavailable != "延迟统计未开启" || !slices.Equal(calls, []string{"PING", "CONFIG"}) {
			t.Fatalf("attempts=%d unavailable=%q calls=%v err=%v", attempts, unavailable, calls, err)
		}
	}
}

func TestRunOperationStopsOnRefusal(t *testing.T) {
	for _, tc := range []struct{ sql, rule string }{
		{"SELECT * FROM mysql.user", "sql.source"},
		{"SELECT * FROM information_schema.processlist", "sql.limit"},
	} {
		op := &skilltool.Operation{Name: "processlist", Variants: []skilltool.Variant{
			{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: tc.sql}}},
			{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SHOW PROCESSLIST"}}},
		}}
		_, _, _, err := RunOperation("mysql", Detected{}, op, nil, func(Call) error {
			t.Fatal("refused request reached driver or fell back to another variant")
			return nil
		}, nil)
		var refusal *skilltool.Violation
		if !errors.As(err, &refusal) || refusal.Rule != tc.rule {
			t.Fatalf("want %s, got %v", tc.rule, err)
		}
	}
}

func TestDriverRunRejectsUnapprovedRequests(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		driver    Driver
		component string
		call      Call
	}{
		{"mysql", mysqlDriver{}, "mysql", Call{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SELECT * FROM mysql.user"}}}},
		{"postgres", postgresDriver{}, "postgres", Call{Request: skilltool.Request{SQL: &skilltool.SQLRequest{Statement: "SELECT * FROM pg_shadow"}}}},
		{"kafka", kafkaDriver{}, "kafka", Call{Request: skilltool.Request{Kafka: &skilltool.KafkaRequest{Type: "delete_topic"}}}},
		{"zookeeper", zooKeeperDriver{}, "zookeeper", Call{Request: skilltool.Request{FourLetter: "kill"}}},
		{"redis", redisDriver{}, "redis", Call{Request: skilltool.Request{Redis: []string{"FLUSHALL"}}}},
		{"http", httpDriver{}, "prometheus", Call{Request: skilltool.Request{HTTP: &skilltool.HTTPRequest{Path: "/admin/shutdown"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.driver.Run(ctx, &Target{Component: tc.component}, tc.call, io.Discard)
			var refusal *skilltool.Violation
			if !errors.As(err, &refusal) {
				t.Fatalf("%s Run allowed or returned non-Violation err = %v", tc.name, err)
			}
		})
	}
}
