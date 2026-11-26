package redact

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestRuleNames(t *testing.T) {
	r, err := New(Config{Patterns: []string{"a+", "b+", "c+"}, Names: []string{"alpha", "  "}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := r.Rules(), []string{"alpha", "pattern_2", "pattern_3"}; !slices.Equal(got, want) {
		t.Errorf("rules: got %q, want %q", got, want)
	}
	if _, err := New(Config{Patterns: []string{"("}, Names: []string{"bad-one"}}); err == nil || !strings.Contains(err.Error(), `pattern "bad-one"`) {
		t.Errorf("bad named pattern: %v", err)
	}
	if got := (*Redactor)(nil).Rules(); got != nil {
		t.Errorf("nil redactor rules: got %q, want nil", got)
	}
	if got := (&Redactor{}).Rules(); got != nil {
		t.Errorf("zero redactor rules: got %q, want nil", got)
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

// A result dense with credentials: every line has several triggers that match.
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

// Cases from review: shapes that were missed, and lines that must stay as they are.
func TestRedactsMoreShapes(t *testing.T) {
	pemB64 := base64.StdEncoding.EncodeToString([]byte("-----BEGIN PRIVATE KEY-----\nMIIEvgIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----\n"))
	long := strings.Repeat("a", 5000) + "TAILSECRET"
	for _, c := range []struct{ in, want string }{
		{`redis://:hunter2pw@redis:6379/0`, `redis://:[REDACTED]@redis:6379/0`},
		{`{"SecretKey": "Gu5t9xQ"}`, `{"SecretKey": "[REDACTED]"}`},
		{`SECRET_KEY=abc123 MINIO_SECRET_KEY=def456`, `SECRET_KEY=[REDACTED] MINIO_SECRET_KEY=[REDACTED]`},
		{`AccountName=acct;AccountKey=abc==;EndpointSuffix=x`, `AccountName=acct;AccountKey=[REDACTED];EndpointSuffix=x`},
		{`DB_PASS=hunter2 SMTP_PASS=x2y`, `DB_PASS=[REDACTED] SMTP_PASS=[REDACTED]`},
		{`tls.key: ` + pemB64, `tls.key: [REDACTED]`},
		{`client-key-data: abcdefgh12345678`, `client-key-data: [REDACTED]`},
		{`data ` + pemB64 + ` end`, `data [REDACTED] end`},
		{"-----BEGIN PGP PRIVATE KEY BLOCK-----\nlQOYBF\n-----END PGP PRIVATE KEY BLOCK-----", "-----BEGIN PGP PRIVATE KEY BLOCK-----[REDACTED]-----END PGP PRIVATE KEY BLOCK-----"},
		{`<password>hunter2</password>`, `<password>[REDACTED]</password>`},
		{`<db.password>hunter2</db.password>`, `<db.password>[REDACTED]</db.password>`},
		{`Cookie: SESSIONID=abc123`, `Cookie: [REDACTED]`},
		{`mysqldump --password s3cret --user app`, `mysqldump --password [REDACTED] --user app`},
		{`requirepass foobared`, `requirepass [REDACTED]`},
		{`'password' => 'x1y2'`, `'password' => '[REDACTED]'`},
		{"token: |\n  abcdef123456\n  ghijkl\nnext: 1", "token: |\n  [REDACTED]\nnext: 1"},
		{"  key:\n    api_key: >-\n      line-one\n    other: x", "  key:\n    api_key: >-\n      [REDACTED]\n    other: x"},
		{`{"password": 123456, "n": 1}`, `{"password": "[REDACTED]", "n": 1}`},
		{`{"password":"hunter2-truncated`, `{"password":"[REDACTED]`},
		{`password="` + long + `" next`, `password="[REDACTED]" next`},
		{`password=` + long + ` next`, `password=[REDACTED] next`},
		{`{"auths":{"reg":{"auth":"dXNlcjpwYXNz"}}}`, `{"auths":{"reg":{"auth":"[REDACTED]"}}}`},
		{`https://acct.blob/c?sv=2020-08-04&sig=abc%2Bdef&se=1`, `https://acct.blob/c?sv=2020-08-04&sig=[REDACTED]&se=1`},
		{`sk-0123456789abcdef0123456789abcdef`, `[REDACTED]`},
		{`sk-proj-abc-def_ghi-jkl-mnop-qrstu`, `[REDACTED]`},
	} {
		got, n := Default().Redact(c.in)
		if got != c.want || n == 0 {
			t.Errorf("%q:\n got %q (%d)\nwant %q", c.in, got, n, c.want)
		}
	}
	for _, in := range []string{
		"  secret:\n    secretName: tls-certs",
		"PASSWORD=\nHOME=/root",
		`host sk-prod-mysql-master-01 is down`,
		`pod sk-order-service-5f6d7c8b9-abcde restarted`,
		`{"NextToken": "AAAA1234bbbb", "next_page_token": "x1", "continuation_token": "y2"}`,
		`kube_secret_info{namespace="prod",secret="db-credentials"} 1`,
		`Bearer authentication failed`,
		`bypass=1 compass=north oauth=x signal=1 sort_key=3 partition_key: a`,
		"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----",
	} {
		if got, n := Default().Redact(in); got != in || n != 0 {
			t.Errorf("%q became %q (%d)", in, got, n)
		}
	}
	// Only the password of a nested block is masked; the lines around it stay.
	in := "credentials:\n  username: admin\n  password: x1y2"
	if got, _ := Default().Redact(in); got != "credentials:\n  username: admin\n  password: [REDACTED]" {
		t.Errorf("nested: %q", got)
	}
}

// What two rules both match is masked in one piece, whichever starts first.
func TestOverlappingMatchesAreMerged(t *testing.T) {
	r, err := New(Config{Builtin: true, Patterns: []string{`host=(\S{0,12})`}})
	if err != nil {
		t.Fatal(err)
	}
	got, n := r.Redact(`host=pg://u:hunter2secret@db`)
	if strings.Contains(got, "secret") || strings.Contains(got, "hunter") || n != 1 {
		t.Fatalf("%q %d", got, n)
	}
}

// Inputs built to make the scan slow stay well within a second per megabyte.
func TestPathologicalInputsStayFast(t *testing.T) {
	for name, unit := range map[string]string{
		"begin markers":        "-----BEGIN X\n",
		"jwt starts":           "eyJhbGciOiJI.",
		"key words":            "keykeykey",
		"dense credentials":    `{"password":"p4ss","api_key":"k-1","url":"https://u:s@db/x"}` + "\n",
		"unclosed private key": "-----BEGIN PRIVATE KEY-----\nabc\n",
		"long key run":         strings.Repeat("a", 200) + "token=",
	} {
		text := strings.Repeat(unit, (1<<20)/len(unit))
		start := time.Now()
		Default().Redact(text)
		// The guard is against re-reading values (quadratic on 1 MB: minutes), not machine speed;
		// a loaded CI box can take several seconds for the linear scan, so the bound is generous.
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("%s: 1 MB took %s", name, took)
		}
	}
}

// Cases from the second review round.
func TestRedactsReviewRoundTwo(t *testing.T) {
	pem := base64.StdEncoding.EncodeToString([]byte("-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("MIIEvgIBADANBgkqhkiG9w0BAQEFAASC", 6) + "\n-----END PRIVATE KEY-----\n"))
	var folded []string
	for i := 0; i < len(pem); i += 76 {
		folded = append(folded, pem[i:min(len(pem), i+76)])
	}
	longQuoted := strings.Repeat("q", 5000)
	for _, c := range []struct{ in, want string }{
		{`{"clientId":"x","secret":"0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b"}`, `{"clientId":"x","secret":"[REDACTED]"}`},
		{`secret: s3cr3t-value`, `secret: [REDACTED]`},
		{`secret=abc-def-ghi`, `secret=[REDACTED]`},
		{"key: " + strings.Join(folded, "\n") + "\nnext: 1", "key: [REDACTED]\nnext: 1"},
		{`{"password":"` + longQuoted + ` tail","n":1}`, `{"password":"[REDACTED]","n":1}`},
		{"- password: |\n    l1\n  other: 1", "- password: |\n    [REDACTED]\n  other: 1"},
		{`{"name":"DB_PASSWORD","value":"hunter2"}`, `{"name":"DB_PASSWORD","value":"[REDACTED]"}`},
		{"- name: DB_PASSWORD\n  value: hunter2", "- name: DB_PASSWORD\n  value: [REDACTED]"},
		{`curl -u admin:hunter2 https://h/`, `curl -u admin:[REDACTED] https://h/`},
		{`mysql -h db -u app -phunter2 shop`, `mysql -h db -u app -p[REDACTED] shop`},
		{`ssh_key: AAAAB3NzaC1yc2E client_key=abc123`, `ssh_key: [REDACTED] client_key=[REDACTED]`},
	} {
		got, n := Default().Redact(c.in)
		if got != c.want || n == 0 {
			t.Errorf("%.80q:\n got %.200q (%d)\nwant %.200q", c.in, got, n, c.want)
		}
	}
	for _, in := range []string{
		`"routing.key": "orders.created", "cache.key": "user:42"`,
		`type=SECCOMP sig=11 pass: 42 auth: ok`,
		`kube_secret_info{namespace="prod", secret="db-credentials"} 1`,
		`{"name":"LOG_LEVEL","value":"info"}`,
		`mysql -P 3306 -h db`,
	} {
		if got, n := Default().Redact(in); got != in || n != 0 {
			t.Errorf("%q became %q (%d)", in, got, n)
		}
	}
}

// Values found not to be secrets are not read again from the triggers inside them.
func TestHarmlessValuesStayFast(t *testing.T) {
	for name, unit := range map[string]string{"pwd paths": "pwd=/", "references": "password=${", "masks": "token=***x"} {
		text := strings.Repeat(unit, (1<<20)/len(unit))
		start := time.Now()
		Default().Redact(text)
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s: 1 MB took %s", name, took)
		}
	}
}

// Cases from the third review round: exemptions that let credentials through, a Cookie header
// with several cookies, quoted command-line credentials, values running past the scanned stretch.
func TestRedactsReviewRoundThree(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`page_access_token=EAA-example-123456789`, `page_access_token=[REDACTED]`},
		{`pass=hunter2 auth=x1`, `pass=[REDACTED] auth=[REDACTED]`},
		{`Cookie: theme=light; SID=abcdef0123456789`, `Cookie: [REDACTED]`},
		{"< Set-Cookie: SID=abc123; Path=/; HttpOnly\r\nX: 1", "< Set-Cookie: [REDACTED]\r\nX: 1"},
		{`curl -H 'Cookie: a=b; sid=c' https://h/`, `curl -H 'Cookie: [REDACTED]' https://h/`},
		{`redis-cli --pass "s3cr3t-value" PING`, `redis-cli --pass "[REDACTED]" PING`},
		{`curl -u 'admin:hunter2' https://h/`, `curl -u 'admin:[REDACTED]' https://h/`},
		{`curl --user "admin:hun\"ter2" x`, `curl --user "admin:[REDACTED]" x`},
		{`redis://u:` + strings.Repeat("a", 300) + `@h/`, `redis://u:[REDACTED]@h/`},
		{`password='` + strings.Repeat("a", 5000) + ` tailX9' next`, `password='[REDACTED]' next`},
	} {
		got, n := Default().Redact(c.in)
		if got != c.want || n == 0 {
			t.Errorf("%.80q:\n got %.200q (%d)\nwant %.200q", c.in, got, n, c.want)
		}
	}
	for _, in := range []string{
		`pass: 3 auth: disabled sig=11 pass=OK`,
		`{"nextToken": "AAAA1234bbbb", "page_token": "x1", "sync_token": "y2"}`,
	} {
		if got, n := Default().Redact(in); got != in || n != 0 {
			t.Errorf("%q became %q (%d)", in, got, n)
		}
	}
}

// A credential key holding a list or an object is masked whole, not only its first value.
func TestMasksCredentialCollections(t *testing.T) {
	got, n := Default().Redact(`{"service":"db","credentials":["first-1","second-2"],"auth":{"user":"u","note":"third-3"},"empty":[]}`)
	if strings.Contains(got, "first-1") || strings.Contains(got, "second-2") || strings.Contains(got, "third-3") || n != 2 {
		t.Fatalf("%q: %d", got, n)
	}
	if !strings.Contains(got, `"service":"db"`) || !json.Valid([]byte(got)) {
		t.Fatalf("too much was changed: %q", got)
	}
}
