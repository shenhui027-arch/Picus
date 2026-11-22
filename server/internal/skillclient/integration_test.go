//go:build linux

package skillclient

// The PICUS_IT_* variables must refer to disposable local test services.
// PICUS_IT_REDIS_ADDR and PICUS_IT_REDIS_PASSWORD: Redis plaintext endpoint and its password.
// PICUS_IT_REDIS_TLS_ADDR and PICUS_IT_REDIS_CA: TLS-only Redis endpoint and CA PEM path, same password.
// PICUS_IT_MYSQL_ADDR, PICUS_IT_MYSQL_USER, PICUS_IT_MYSQL_PASSWORD and PICUS_IT_MYSQL_CA:
// MySQL 8.4 test endpoint and login, with a self-signed CA PEM path and plaintext also enabled.
// PICUS_IT_POSTGRES_ADDR, PICUS_IT_POSTGRES_USER and PICUS_IT_POSTGRES_PASSWORD:
// PostgreSQL endpoint with password authentication and TLS disabled.
// PICUS_IT_KAFKA_ADDR: plaintext KRaft broker endpoint(s).
// PICUS_IT_KAFKA_SASL_ADDR, PICUS_IT_KAFKA_SASL_USER and PICUS_IT_KAFKA_SASL_PASSWORD:
// KRaft SASL_PLAINTEXT listener with PLAIN and SCRAM-SHA-256 enabled for this test login.
// Kafka tests create and write to the picus-it topic and commit picus-it-group offsets.
// PICUS_IT_ZOOKEEPER_ADDR: endpoint with the ruok and srvr four-letter commands enabled.

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"gopkg.in/yaml.v3"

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
	if err != nil || label == "" {
		t.Fatalf("%s probe failed: %v", target.Component, err)
	}
}

func runIT(t *testing.T, target *Target, op Op) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), target.Timeout)
	defer cancel()
	if op.Builtin != "" {
		if v := skilltool.CheckBuiltin(target.Component, op.Builtin, op.BuiltinArgs); v != nil {
			t.Fatal(v)
		}
	} else if v := skilltool.CheckArgv(target.Component, op.Program, op.Args); v != nil {
		t.Fatal(v)
	}
	var out strings.Builder
	if err := itDriver(t, target.Component).Run(ctx, target, op, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func itManifest(t *testing.T, skill string) skilltool.Manifest {
	t.Helper()
	file, err := os.Open(filepath.Join("..", "..", "skills", skill, skilltool.File))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var manifest skilltool.Manifest
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	if problems := skilltool.Check(manifest); len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, tool := range manifest.Tools {
		if v := skilltool.CheckReadOnly(tool); v != nil {
			t.Fatalf("%s: %v", tool.Name, v)
		}
	}
	return manifest
}

func runITManifest(t *testing.T, target func() *Target, skill string, params map[string]any) {
	t.Helper()
	for _, tool := range itManifest(t, skill).Tools {
		t.Run(tool.Name, func(t *testing.T) {
			conn := target()
			if tool.TimeoutSeconds > 0 {
				conn.Timeout = time.Duration(tool.TimeoutSeconds) * time.Second
			}
			input := make(map[string]any)
			for _, param := range tool.Params {
				if value, ok := params[param.Name]; ok {
					input[param.Name] = value
				}
			}
			values, err := skilltool.CheckArgs(tool, input)
			if err != nil {
				t.Fatal(err)
			}
			address := strings.Join(conn.Endpoints, ",")
			var op Op
			if tool.Kind() == skilltool.KindBuiltin {
				op.Builtin = tool.Builtin.Name
				op.BuiltinArgs, err = skilltool.RenderBuiltin(tool.Builtin.Args, values, address)
			} else {
				op.Program = strings.TrimSuffix(tool.Command.Programs[0], ".sh")
				op.Args, err = skilltool.Render(tool.Command.Args, values, address)
			}
			if err != nil {
				t.Fatal(err)
			}
			runIT(t, conn, op)
		})
	}
}

func TestNewSkillManifests(t *testing.T) {
	for _, skill := range []string{"doris-troubleshooting", "starrocks-troubleshooting", "tidb-troubleshooting"} {
		t.Run(skill, func(t *testing.T) { itManifest(t, skill) })
	}
}

func TestITRedis(t *testing.T) {
	password := itEnv(t, "PICUS_IT_REDIS_PASSWORD")
	t.Run("plaintext", func(t *testing.T) {
		address := itEnv(t, "PICUS_IT_REDIS_ADDR")
		target := func() *Target {
			conn := testTarget("redis", address)
			conn.Password = password
			return conn
		}
		runITManifest(t, target, "redis-troubleshooting", map[string]any{"section": "replication"})
		itProbe(t, target(), "")
		if out := runIT(t, target(), Op{Program: "redis-cli", Args: []string{"ROLE"}}); !strings.HasPrefix(out, "role=") {
			t.Fatalf("unexpected ROLE output: %q", out)
		}
		wrong := target()
		wrong.Password = "wrong-" + password
		itProbe(t, wrong, KindAuth)
	})
	t.Run("TLS", func(t *testing.T) {
		address := itEnv(t, "PICUS_IT_REDIS_TLS_ADDR")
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
	address, user, password := itEnv(t, "PICUS_IT_MYSQL_ADDR"), itEnv(t, "PICUS_IT_MYSQL_USER"), itEnv(t, "PICUS_IT_MYSQL_PASSWORD")
	target := func() *Target {
		conn := testTarget("mysql", address)
		conn.Username, conn.Password, conn.TLS = user, password, "skip-verify"
		return conn
	}
	for _, skill := range []string{"mysql-replication", "mysql-slow-query"} {
		t.Run(skill, func(t *testing.T) { runITManifest(t, target, skill, nil) })
	}
	if out := runIT(t, target(), Op{Program: "mysql", Args: []string{"-B", "-e", "SHOW GLOBAL STATUS LIKE 'Uptime'"}}); !strings.Contains(out, "Uptime") {
		t.Fatalf("unexpected SHOW STATUS output: %q", out)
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
			if tc.ca {
				conn.CA = itCA(t, "PICUS_IT_MYSQL_CA")
			}
			if tc.wrong {
				conn.Password = "wrong-" + password
			}
			itProbe(t, conn, tc.want)
		})
	}
}

func TestITPostgres(t *testing.T) {
	address, user, password := itEnv(t, "PICUS_IT_POSTGRES_ADDR"), itEnv(t, "PICUS_IT_POSTGRES_USER"), itEnv(t, "PICUS_IT_POSTGRES_PASSWORD")
	target := func() *Target {
		conn := testTarget("postgres", address)
		conn.Username, conn.Password = user, password
		return conn
	}
	runITManifest(t, target, "postgres-troubleshooting", nil)
	itProbe(t, target(), "") // prefer falls back when a plaintext PostgreSQL server replies N.
	plain := target()
	plain.TLS = "disable"
	itProbe(t, plain, "")
	secure := target()
	secure.TLS = "skip-verify"
	itProbe(t, secure, KindTLS) // explicit TLS does not fall back when the fixture rejects SSLRequest.
	wrong := target()
	wrong.TLS, wrong.Password = "disable", "wrong-"+password
	itProbe(t, wrong, KindAuth)
}

func TestITKafka(t *testing.T) {
	for _, mechanism := range []string{"PLAINTEXT", "PLAIN", "SCRAM-SHA-256"} {
		t.Run(mechanism, func(t *testing.T) {
			var address, user, password string
			var config []byte
			if mechanism == "PLAINTEXT" {
				address = itEnv(t, "PICUS_IT_KAFKA_ADDR")
			} else {
				address = itEnv(t, "PICUS_IT_KAFKA_SASL_ADDR")
				user, password = itEnv(t, "PICUS_IT_KAFKA_SASL_USER"), itEnv(t, "PICUS_IT_KAFKA_SASL_PASSWORD")
				config = []byte("security.protocol=SASL_PLAINTEXT\nsasl.mechanism=" + mechanism + "\n")
			}
			target := func() *Target {
				conn := testTarget("kafka", address)
				conn.Username, conn.Password, conn.ClientConfig = user, password, config
				return conn
			}
			seedKafka(t, target())
			itProbe(t, target(), "")
			runITManifest(t, target, "kafka-troubleshooting", map[string]any{"group": "picus-it-group", "topic": "picus-it"})
			for _, tc := range []struct {
				program string
				args    []string
				want    string
			}{
				{"kafka-consumer-groups", []string{"--list"}, "picus-it-group"},
				{"kafka-consumer-groups", []string{"--describe", "--group", "picus-it-group", "--state"}, "ASSIGNMENT-STRATEGY"},
				{"kafka-consumer-groups", []string{"--describe", "--group", "picus-it-group", "--members", "--verbose"}, "ASSIGNMENT"},
				{"kafka-topics", []string{"--list", "--topic", "picus-it"}, "picus-it"},
				{"kafka-log-dirs", []string{"--describe"}, "broker="},
				{"kafka-log-dirs", []string{"--describe", "--topic-list", "picus-it"}, "OFFSET-LAG"},
				{"kafka-broker-api-versions", nil, " APIs: "},
				{"kafka-metadata-quorum", []string{"describe", "--status"}, "LeaderId:"},
			} {
				t.Run(tc.program+" "+strings.Join(tc.args, " "), func(t *testing.T) {
					args := append([]string{"--bootstrap-server", address}, tc.args...)
					if output := runIT(t, target(), Op{Program: tc.program, Args: args}); !strings.Contains(output, tc.want) {
						t.Errorf("missing %q in the result", tc.want)
					}
				})
			}
			if mechanism != "PLAINTEXT" {
				wrong := target()
				wrong.Password = "wrong-" + password
				itProbe(t, wrong, KindAuth)
			}
			unsupported := target()
			unsupported.ClientConfig = []byte("bootstrap.servers=somewhere:9092")
			itProbe(t, unsupported, KindConfig)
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

func TestITZooKeeper(t *testing.T) {
	address := itEnv(t, "PICUS_IT_ZOOKEEPER_ADDR")
	if out := runIT(t, testTarget("zookeeper", address), Op{Builtin: skilltool.BuiltinFourLetter,
		BuiltinArgs: map[string]string{"word": "ruok"}}); strings.TrimSpace(out) != "imok" {
		t.Fatalf("unexpected ruok response: %q", out)
	}
	itProbe(t, testTarget("zookeeper", address), "")
}

func TestNativeGuards(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, tc := range []struct {
		component, program string
		args               []string
	}{
		{"mysql", "mysql", []string{"-e", "SELECT * FROM mysql.user"}},
		{"redis", "redis-cli", []string{"FLUSHALL"}},
		{"kafka", "kafka-topics", []string{"--bootstrap-server", "localhost:9092", "--delete"}},
	} {
		if v := skilltool.CheckArgv(tc.component, tc.program, tc.args); v == nil {
			t.Fatalf("%s command escaped the allowlist", tc.component)
		}
		target := testTarget(tc.component, "127.0.0.1:1")
		err := itDriver(t, tc.component).Run(ctx, target, Op{Program: tc.program, Args: tc.args}, io.Discard)
		requireKind(t, err, KindConfig)
	}
	// Kafka may learn addresses only from the first registered cluster metadata response.
	target := testTarget("redis", "127.0.0.1:1")
	target.Endpoints = []string{"127.0.0.1:2"}
	err := itDriver(t, "redis").Run(ctx, target, Op{Program: "redis-cli", Args: []string{"PING"}}, io.Discard)
	requireKind(t, err, KindNotRegistered)
}

