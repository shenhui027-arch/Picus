package skillclient

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"picus/internal/skilltool"
)

func TestCommandCallSQL(t *testing.T) {
	for _, tc := range []struct {
		component, program          string
		args                        []string
		statement, format, database string
	}{
		{"mysql", "mysql", []string{"-B", "-e", "SELECT 1"}, "SELECT 1", "batch", ""},
		{"mysql", "mariadb", []string{"--execute=SELECT 1", "--vertical"}, "SELECT 1", "vertical", ""},
		{"mysql", "mysql", []string{"-e", "SELECT 1", "--table"}, "SELECT 1", "table", ""},
		{"mysql", "mysql", []string{"-e", "SELECT 1", "-N"}, "SELECT 1", "batch-noheader", ""},
		{"mysql", "mysql", []string{"-e", "SELECT 1", "-D", "old", "--database=shop"}, "SELECT 1", "batch", "shop"},
		{"postgres", "psql", []string{"-c", "SELECT 1", "-d", "postgres"}, "SELECT 1", "aligned", "postgres"},
		{"postgres", "psql", []string{"-c", "SELECT 1", "-x"}, "SELECT 1", "expanded", ""},
		{"postgres", "psql", []string{"-c", "SELECT 1", "-A"}, "SELECT 1", "unaligned", ""},
		{"postgres", "psql", []string{"-c", "SELECT 1", "-A", "-t"}, "SELECT 1", "tuples", ""},
	} {
		if v := skilltool.CheckArgv(tc.component, tc.program, tc.args); v != nil {
			t.Fatalf("%s %v: %v", tc.program, tc.args, v)
		}
		got, err := CommandCall(tc.component, tc.program, tc.args)
		want := skilltool.SQLRequest{Statement: tc.statement, Format: tc.format, Database: tc.database}
		if err != nil || got.Request.SQL == nil || *got.Request.SQL != want {
			t.Errorf("%s %v: got %+v, %v; want %+v", tc.program, tc.args, got.Request.SQL, err, want)
		}
	}
}

func TestCommandCallKafka(t *testing.T) {
	for _, tc := range []struct {
		program string
		args    []string
		kind    string
		params  map[string]string
	}{
		{"kafka-consumer-groups", []string{"--list"}, "list_groups", nil},
		{"kafka-consumer-groups", []string{"--describe", "--group", "g"}, "group_lag", map[string]string{"group": "g"}},
		{"kafka-consumer-groups", []string{"--describe", "--group=g", "--offsets", "--timeout", "123"}, "group_lag", map[string]string{"group": "g"}},
		{"kafka-consumer-groups", []string{"--describe", "--all-groups"}, "group_lag", map[string]string{"group": "*"}},
		{"kafka-consumer-groups", []string{"--describe", "--all-groups", "--state"}, "describe_group", map[string]string{"group": "*"}},
		{"kafka-consumer-groups", []string{"--describe", "--group=g", "--members"}, "describe_group", map[string]string{"group": "g", "members": "true"}},
		{"kafka-consumer-groups.sh", []string{"--describe", "--group=g", "--members", "--verbose", "--timeout", "123"}, "describe_group", map[string]string{"group": "g", "members": "true", "verbose": "true"}},
		{"kafka-topics", []string{"--list"}, "list_topics", nil},
		{"kafka-topics", []string{"--list", "--exclude-internal", "--topic", "t"}, "list_topics", map[string]string{"topic": "t", "internal": "false"}},
		{"kafka-topics", []string{"--describe"}, "describe_topic", nil},
		{"kafka-topics", []string{"--describe", "--topic", "t"}, "describe_topic", map[string]string{"topic": "t"}},
		{"kafka-topics", []string{"--describe", "--under-replicated-partitions"}, "under_replicated", nil},
		{"kafka-topics", []string{"--describe", "--unavailable-partitions"}, "unavailable_partitions", nil},
		{"kafka-topics", []string{"--describe", "--under-min-isr-partitions"}, "under_min_isr", nil},
		{"kafka-topics", []string{"--describe", "--at-min-isr-partitions"}, "at_min_isr", nil},
		{"kafka-log-dirs", []string{"--describe"}, "log_dirs", nil},
		{"kafka-log-dirs", []string{"--describe", "--broker-list=1,2", "--topic-list", "a,b"}, "log_dirs", map[string]string{"broker": "1,2", "topic": "a,b"}},
		{"kafka-broker-api-versions", nil, "api_versions", nil},
		{"kafka-metadata-quorum", []string{"describe", "--status"}, "describe_quorum", map[string]string{"view": "status"}},
		{"kafka-metadata-quorum", []string{"describe", "--replication"}, "describe_quorum", map[string]string{"view": "replication"}},
	} {
		args := append([]string{"--bootstrap-server", "localhost:9092"}, tc.args...)
		if v := skilltool.CheckArgv("kafka", tc.program, args); v != nil {
			t.Fatalf("%s %v: %v", tc.program, tc.args, v)
		}
		call, err := CommandCall("kafka", tc.program, args)
		got := call.Request.Kafka
		if err != nil || got == nil || got.Type != tc.kind || !maps.Equal(got.Params, tc.params) {
			t.Errorf("%s %v: got %+v, %v; want %s %v", tc.program, tc.args, got, err, tc.kind, tc.params)
			continue
		}
		if v := skilltool.CheckRequest("kafka", call.Request); v != nil {
			t.Errorf("%s %v: %v", tc.program, tc.args, v)
		}
	}
}

func TestCommandCallRedis(t *testing.T) {
	args := []string{"--raw", "--no-raw", "--tls", "-n", "3", "INFO", "memory"}
	got, err := CommandCall("redis", "redis-cli", args)
	if err != nil || !got.RedisNoRaw || !got.RedisTLS || got.RedisDB != 3 ||
		!reflect.DeepEqual(got.Request.Redis, []string{"INFO", "memory"}) {
		t.Errorf("unexpected call: %+v, %v", got, err)
	}
	got, err = CommandCall("redis", "redis-cli", []string{"--no-raw", "--raw", "PING"})
	if err != nil || got.RedisNoRaw || !reflect.DeepEqual(got.Request.Redis, []string{"PING"}) {
		t.Errorf("unexpected raw call: %+v, %v", got, err)
	}
}

func TestKafkaDiagnosticParameters(t *testing.T) {
	tool := skilltool.Tool{Component: "kafka", Diagnostic: &skilltool.Diagnostic{Protocol: "kafka"},
		Params: skilltool.DiagnosticParams("kafka")}
	for _, args := range []map[string]any{
		{"request": "describe_group", "group": "*", "members": "false", "verbose": "true"},
		{"request": "log_dirs", "broker": strings.TrimSuffix(strings.Repeat("12345,", 64), ","),
			"topic": strings.TrimSuffix(strings.Repeat(strings.Repeat("t", 249)+",", 64), ",")},
	} {
		values, err := skilltool.CheckArgs(tool, args)
		if err != nil {
			t.Fatal(err)
		}
		request, err := skilltool.DiagnosticRequest("kafka", values)
		if err != nil {
			t.Fatal(err)
		}
		if v := skilltool.CheckRequest("kafka", request); v != nil {
			t.Fatal(v)
		}
	}
	for _, tc := range []struct{ key, value string }{
		{"topic", strings.Repeat("t", 250)},
		{"topic", "a,,"},
		{"topic", strings.Repeat("t,", 64) + "t"},
		{"broker", "12345678901"},
	} {
		request := skilltool.Request{Kafka: &skilltool.KafkaRequest{Type: "log_dirs", Params: map[string]string{tc.key: tc.value}}}
		if v := skilltool.CheckRequest("kafka", request); v == nil || v.Rule != "kafka.param" {
			t.Fatalf("invalid %s: got %v", tc.key, v)
		}
	}
}
