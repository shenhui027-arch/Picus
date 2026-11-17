package redact

import (
	"strings"
	"testing"
)

func TestRedactsCredentials(t *testing.T) {
	r := Default()
	for _, c := range []struct{ in, want string }{
		{`password=hunter2 user=bob`, `password=[REDACTED] user=bob`},
		{`DB_PASSWORD: "s3cr et"`, `DB_PASSWORD: "[REDACTED]"`},
		{`{"api_key":"abc123","name":"x"}`, `{"api_key":"[REDACTED]","name":"x"}`},
		{`{"client_secret": 'xyz'}`, `{"client_secret": '[REDACTED]'}`},
		{`X-Api-Key: k-998877`, `X-Api-Key: [REDACTED]`},
		{`apiKey=AbC`, `apiKey=[REDACTED]`},
		{`{\"access_token\":\"tok-1\"}`, `{\"access_token\":\"[REDACTED]\"}`},
		{`Authorization: Bearer abc.def.ghi`, `Authorization: Bearer [REDACTED]`},
		{`"Authorization":["Basic dXNlcjpwYXNz"]`, `"Authorization":["Basic [REDACTED]"]`},
		{`curl -H "x" bearer AbCdEf123456789`, `curl -H "x" bearer [REDACTED]`},
		{`dsn postgres://picus:gate-only@db:5432/picus`, `dsn postgres://picus:[REDACTED]@db:5432/picus`},
		{`amqp://guest:guest@mq/`, `amqp://guest:[REDACTED]@mq/`},
		{"-----BEGIN RSA PRIVATE KEY-----\nMIIEow\nIBAAK\n-----END RSA PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----[REDACTED]-----END RSA PRIVATE KEY-----"},
		{"-----BEGIN PRIVATE KEY-----\nMIIEow cut off", "-----BEGIN PRIVATE KEY-----[REDACTED]"},
		{`token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U end`, `token [REDACTED] end`},
		{`key AKIAIOSFODNN7EXAMPLE used`, `key [REDACTED] used`},
		{`ghp_0123456789abcdefghijklmnopqrstuvwxyzAB`, `[REDACTED]`},
		{`LTAI5tAbCdEfGhIjKlMn`, `[REDACTED]`},
		{`xoxb-1234567890-abcdefghij`, `[REDACTED]`},
		{`sk-ant-api03-abcdefghijklmnopqrstuv`, `[REDACTED]`},
		{`"credentials": {"user":"a","password":"b"}`, `"credentials": {"user":"a","password":"[REDACTED]"}`},
	} {
		got, n := r.Redact(c.in)
		if got != c.want || n == 0 {
			t.Errorf("%q:\n got %q (%d)\nwant %q", c.in, got, n, c.want)
		}
	}
}

// What only looks like a secret is left alone: IDs, hashes, numbers, counts named like tokens, empty
// or masked values, references, the working directory.
func TestLeavesWhatIsNoSecret(t *testing.T) {
	r := Default()
	for _, in := range []string{
		`trace_id=4bf92f3577b34da6a3ce929d0e0e4736 span_id=00f067aa0ba902b7`,
		`"traceId":"0af7651916cd43dd8448eb211c80319c"`,
		`request 550e8400-e29b-41d4-a716-446655440000 done`,
		`sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08`,
		`order 12345678901234567890 total 99.50`,
		`"max_tokens": 4096, "input_tokens": 1200, "token_count": 7`,
		`password authentication failed for user "app"`,
		`password: ""`, `password=null`, `"api_key": "***"`, `secret: ${DB_SECRET}`, `password: {{ .Values.pw }}`,
		`PWD=/home/app OLDPWD=/root`,
		`secretName: db-creds`,
		`http://host:8080/path@x`,
		`commit 3f2a9c1e8b7d6a5f4e3d2c1b0a9f8e7d6c5b4a39`,
	} {
		if got, n := r.Redact(in); got != in || n != 0 {
			t.Errorf("%q became %q (%d)", in, got, n)
		}
	}
}

func TestCountsEveryReplacement(t *testing.T) {
	got, n := Default().Redact(`password=a token=b https://u:p@h/ x`)
	if n != 3 || strings.Count(got, Placeholder) != 3 {
		t.Fatalf("%q: %d", got, n)
	}
}

func TestConfiguredRules(t *testing.T) {
	// Built-in rules off, one's own on: a group is what is replaced, else the whole match.
	r, err := New(Config{Patterns: []string{`emp-(\d{6})`, `INTERNAL-[A-Z]{4}`}})
	if err != nil {
		t.Fatal(err)
	}
	if got, n := r.Redact(`emp-123456 INTERNAL-ABCD password=x`); got != `emp-[REDACTED] [REDACTED] password=x` || n != 2 {
		t.Fatalf("custom: %q %d", got, n)
	}
	// A built-in rule switched off.
	r, err = New(Config{Builtin: true, Disabled: []string{RuleURLPass}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Redact(`https://u:p@h/ password=x`); got != `https://u:p@h/ password=[REDACTED]` {
		t.Fatalf("disabled: %q", got)
	}
	if _, err := New(Config{Builtin: true, Disabled: []string{"nope"}}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown rule: %v", err)
	}
	if _, err := New(Config{Patterns: []string{`(`}}); err == nil || !strings.Contains(err.Error(), "pattern 1") {
		t.Fatalf("bad pattern: %v", err)
	}
	if got, n := (&Redactor{}).Redact("password=x"); got != "password=x" || n != 0 {
		t.Fatal("an empty redactor masked something")
	}
	var none *Redactor
	if got, _ := none.Redact("password=x"); got != "password=x" {
		t.Fatal("nil masked something")
	}
	// The process default follows SetDefault.
	SetDefault(r)
	defer SetDefault(nil)
	if got, _ := String("https://u:p@h/"); got != "https://u:p@h/" {
		t.Fatalf("String did not use the default: %q", got)
	}
}

// One scan of a large result stays fast and leaves its size about as it was.
func BenchmarkRedactLargeResult(b *testing.B) {
	line := `{"time":"2026-11-13T10:00:00Z","level":"info","msg":"GET /api/orders 200 12ms","trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"}` + "\n"
	text := strings.Repeat(line, 2<<20/len(line)) + "password=x\n"
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		if _, n := Default().Redact(text); n != 1 {
			b.Fatal(n)
		}
	}
}

// A result dense with credentials is the worst case: the expression runs on all of it.
func BenchmarkRedactDense(b *testing.B) {
	line := `{"user":"app","password":"p4ss-word","api_key":"k-1234567890","url":"https://u:secret@db:5432/x"}` + "\n"
	text := strings.Repeat(line, 2<<20/len(line))
	b.SetBytes(int64(len(text)))
	b.ResetTimer()
	for b.Loop() {
		Default().Redact(text)
	}
}

// Credentials far apart in one long line, as a JSON result has them, are all found.
func TestFindsCredentialsAcrossALongLine(t *testing.T) {
	filler := strings.Repeat(`{"msg":"GET /a 200","n":1},`, 4000)
	in := `[` + filler + `{"password":"one"},` + filler + `{"token":"two"},` + filler + `"https://u:three@h/"]`
	got, n := Default().Redact(in)
	if n != 3 || strings.Contains(got, `"one"`) || strings.Contains(got, `"two"`) || strings.Contains(got, "three") {
		t.Fatalf("found %d", n)
	}
}
