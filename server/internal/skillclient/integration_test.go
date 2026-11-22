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
// Kafka fixtures allow seeding picus-it and committing offsets for picus-it-group.

import (
	"context"
	"errors"
	"io"
	"os"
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
	if _, ok := skilltool.ParseVersion(target.Component, raw); err != nil || label == "" || !ok {
		t.Fatalf("%s probe: label=%q, version=%q, error=%v", target.Component, label, raw, err)
	}
}

func itVersion(t *testing.T, target *Target, series, flavor string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
	defer cancel()
	raw, err := itDriver(t, target.Component).Version(ctx, target)
	version, ok := skilltool.ParseVersion(target.Component, raw)
	if err != nil || raw == "" || !ok || version.Flavor != flavor {
		t.Fatalf("%s version=%q (want series %q, flavor %q), error=%v", target.Component, raw, series, flavor, err)
	}
	if series != "" && !version.Matches(">="+series) {
		t.Fatalf("%s version=%q, expected at least %s", target.Component, raw, series)
	}
	if series != "" && target.Component != "kafka" && !version.Matches("<"+seriesCeiling(series)) {
		t.Fatalf("%s version=%q, expected series %s", target.Component, raw, series)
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

func runITOperations(t *testing.T, target func() *Target, raw string, overrides map[string]string) {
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
			for _, param := range tool.Params {
				switch {
				case param.Name == "group":
					input[param.Name] = "picus-it-group"
				case param.Name == "topic":
					input[param.Name] = "picus-it"
				case param.Name == "word":
					input[param.Name] = "ruok"
				case param.Required && param.Type == skilltool.TypeEnum:
					input[param.Name] = param.Values[0]
				}
			}
			values, err := skilltool.CheckArgs(tool, input)
			if err != nil {
				t.Fatal(err)
			}
			target := target()
			if tool.TimeoutSeconds > 0 {
				target.Timeout = time.Duration(tool.TimeoutSeconds) * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
			defer cancel()
			var out strings.Builder
			driver := itDriver(t, component)
			variant, attempts, err := RunOperation(component, raw, tool.Op, values, func(call Call) error {
				out.Reset()
				return driver.Run(ctx, target, call, &out)
			})
			want, ok := overrides[op.Name]
			if want == "no_variant" {
				requireKind(t, err, KindNoVariant)
				if variant != "" || attempts != 0 || !strings.Contains(err.Error(), "any kraft") {
					t.Fatalf("unexpected no_variant result: variant=%q, attempts=%d, err=%v", variant, attempts, err)
				}
				return
			}
			if !ok {
				want = variantName(op.Variants[0])
			}
			if err != nil || attempts != 1 || variant != want {
				t.Fatalf("version=%q variant=%q (want %q), attempts=%d, error=%v", raw, variant, want, attempts, err)
			}
			if component == "zookeeper" && strings.TrimSpace(out.String()) != "imok" {
				t.Fatalf("unexpected ruok response: %q", out.String())
			}
		})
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
		t.Fatal(v)
	}
	ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
	defer cancel()
	var out strings.Builder
	err = itDriver(t, target.Component).Run(ctx, target, Call{Request: request}, &out)
	return out.String(), err
}

func TestITRedis(t *testing.T) {
	for _, tc := range []struct{ version, env, latency string }{
		{"6", "PICUS_IT_REDIS6_ADDR", "any"},
		{"7", "PICUS_IT_REDIS_ADDR", ">=7.0"},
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
			runITOperations(t, target, raw, map[string]string{"latency": tc.latency})
			if tc.version == "7" {
				out, err := itDiagnostic(t, target(), map[string]any{"command": "CONFIG GET requirepass"})
				if err != nil || strings.Contains(out, password) || !strings.Contains(out, "requirepass\n***") {
					t.Fatalf("CONFIG GET did not return a masked requirepass: %v", err)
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
		{"5.7", "PICUS_IT_MYSQL57_ADDR", "any", ">=5.7 <8.0"},
		{"8.4", "PICUS_IT_MYSQL_ADDR", ">=8.0.22 <10", ">=8.0"},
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
			runITOperations(t, target, raw, map[string]string{"replica_status": tc.replica, "lock_waits": tc.lockWaits})
			setting := "transaction_read_only"
			if tc.version == "5.7" {
				setting = "tx_read_only"
			}
			out, err := itDiagnostic(t, target(), map[string]any{"statement": "SELECT @@session." + setting + " AS readonly_flag", "format": "batch"})
			if err != nil || out != "readonly_flag\n1\n" {
				t.Fatalf("MySQL session is not read-only: %q, %v", out, err)
			}
			_, err = itDiagnostic(t, target(), map[string]any{"statement": "SHOW SLAVE STATUS"})
			if tc.version == "5.7" {
				if err != nil {
					t.Fatalf("MySQL %s SHOW SLAVE STATUS: %v", raw, err)
				}
				return
			}
			requireKind(t, err, KindServer)
			if !strings.Contains(err.Error(), "1064") {
				t.Fatalf("MySQL %s: missing original syntax error: %v", raw, err)
			}
			if _, err := itDiagnostic(t, target(), map[string]any{"statement": "SHOW REPLICA STATUS"}); err != nil {
				t.Fatalf("MySQL %s SHOW REPLICA STATUS: %v", raw, err)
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
		{"13", "PICUS_IT_POSTGRES13_ADDR"},
		{"16", "PICUS_IT_POSTGRES_ADDR"},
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
			runITOperations(t, target, raw, map[string]string{"replication": ">=10", "activity": ">=9.6", "lock_waits": ">=9.6"})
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
			want := "any kraft"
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
		kgo.ConsumerGroup("picus-it-group"), kgo.DisableAutoCommit()}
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
	if len(records) == 0 {
		t.Fatal("no records fetched from picus-it")
	}
	if err := client.CommitRecords(ctx, records...); err != nil {
		t.Fatal(err)
	}
}

func TestITOtherComponents(t *testing.T) {
	for _, tc := range []struct{ component, env, series string }{
		{"zookeeper", "PICUS_IT_ZOOKEEPER_ADDR", ""},
		{"tidb", "PICUS_IT_TIDB_ADDR", "7.5"},
		{"tidb-pd", "PICUS_IT_PD_ADDR", "7.5"},
	} {
		t.Run(tc.component, func(t *testing.T) {
			address := itEnv(t, tc.env)
			var user string
			if tc.component == "tidb" {
				user = itEnv(t, "PICUS_IT_TIDB_USER")
			}
			target := func() *Target {
				conn := testTarget(tc.component, address)
				conn.Username = user
				return conn
			}
			raw := itVersion(t, target(), tc.series, "")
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
