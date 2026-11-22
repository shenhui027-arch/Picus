package skillclient

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRedisConfigRedaction(t *testing.T) {
	rows := []any{"requirepass", "secret", "masterauth", "secret", "TLS-KEY-FILE-PASS", "secret",
		"tls-client-key-file-pass", "secret", "masteruser", "keeper", "maxmemory", "512"}
	redactRedisConfig(rows)
	want := []any{"requirepass", "***", "masterauth", "***", "TLS-KEY-FILE-PASS", "***",
		"tls-client-key-file-pass", "***", "masteruser", "keeper", "maxmemory", "512"}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("redacted fields: %v, want %v", rows, want)
	}
}

func TestRedisFormatting(t *testing.T) {
	var out strings.Builder
	entries := []any{[]any{int64(42), int64(0), int64(12), []any{"GET", strings.Repeat("a", 70)}, "127.0.0.1:5678", "worker"}}
	if err := writeSlowLog(&out, entries); err != nil ||
		out.String() != "id=42 at=1970-01-01T00:00:00Z duration_us=12 client=127.0.0.1:5678 name=worker cmd=GET\n" {
		t.Errorf("SLOWLOG: %q %v", out.String(), err)
	}
	out.Reset()
	if ok, err := writeRole(&out, []any{"master", int64(12), []any{[]any{"::1", "6379", "5"}}}, 200); !ok || err != nil ||
		out.String() != "role=master offset=12\nreplica=[::1]:6379 offset=5\n" {
		t.Errorf("ROLE master: %q %v", out.String(), err)
	}
	out.Reset()
	if ok, err := writeRole(&out, []any{"slave", "127.0.0.1", int64(6379), "connected", int64(10)}, 200); !ok || err != nil ||
		out.String() != "role=slave master=127.0.0.1:6379 state=connected offset=10\n" {
		t.Errorf("ROLE slave: %q %v", out.String(), err)
	}
	out.Reset()
	if err := writeRedis(&out, []any{"hi\r", int64(5), nil, []any{"inner"}}, false, 0, 0); err != nil ||
		out.String() != "1) \"hi\"\n2) (integer) 5\n3) (nil)\n4) \n  1) \"inner\"\n" {
		t.Errorf("generic RESP: %q %v", out.String(), err)
	}
}


func TestRedisArrayRowLimit(t *testing.T) {
	rows := []any{"ok", "ok", "must not render"}
	var out markedOutput
	if err := writeRedisArray(&out, rows, true, 2); !errors.Is(err, ErrOutputFull) {
		t.Fatalf("error=%v", err)
	}
	if !out.truncated || out.String() != "ok\nok\n…（已截断，只显示前 2 行）\n" {
		t.Fatalf("truncated=%v, output=%q", out.truncated, out.String())
	}
}

func TestRedisInfoMasksSensitiveFields(t *testing.T) {
	got := maskRedisInfo("master_auth:secret\nrequirepass:secret\nkeyspace_hits:123\n")
	if got != "master_auth:***\nrequirepass:***\nkeyspace_hits:123\n" {
		t.Fatalf("INFO = %q", got)
	}
}

func TestValkeyVersionUsesNativeVersion(t *testing.T) {
	got := redisInfoVersion(map[string]string{
		"server_name": "valkey", "redis_version": "7.2.4", "valkey_version": "8.0.1",
	}, map[string]string{"role": "slave"}, map[string]string{"cluster_enabled": "0"})
	if got.Raw != "8.0.1" || got.Traits["flavor"] != "valkey" || got.Traits["role"] != "replica" ||
		got.Traits["mode"] != "standalone" {
		t.Fatalf("version %+v", got)
	}
	if got := redisInfoVersion(map[string]string{"server_name": "valkey", "redis_version": "7.2.4"}, nil, nil); got.Raw != "" {
		t.Fatalf("Valkey with no native version fell back to %s", got.Raw)
	}
}

func TestRedisACLLogOmitsBusinessObjectAndClientInfo(t *testing.T) {
	var out strings.Builder
	rows := []any{[]any{"count", int64(2), "reason", "key", "object", "private-business-key",
		"username", "fixture-user", "client-info", "name=private-client-context"}}
	if err := writeRedisACLLog(&out, rows); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "count=2 reason=key username=fixture-user\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
