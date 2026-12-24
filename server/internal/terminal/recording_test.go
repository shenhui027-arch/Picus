package terminal

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestRecorderOutputRedactsSecrets(t *testing.T) {
	rec := newRecorder(nil, 1, 1<<20, 80, 24)
	rec.buf = rec.buf[:0] // discard initial resize event

	line := "export PASSWORD=supersecret123\nAuthorization: Bearer tok_live_abc123456\ndb=postgres://admin:mySecretPass@10.0.0.5:5432/picus\n"
	if !rec.output([]byte(line)) {
		t.Fatal("output returned false unexpectedly")
	}

	var event []json.RawMessage
	if err := json.Unmarshal(rec.buf, &event); err != nil {
		t.Fatalf("unmarshal event %q: %v", rec.buf, err)
	}
	var encoded string
	if err := json.Unmarshal(event[2], &encoded); err != nil {
		t.Fatal(err)
	}
	decodedBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	decoded := string(decodedBytes)
	for _, secret := range []string{"supersecret123", "tok_live_abc123456", "mySecretPass"} {
		if strings.Contains(decoded, secret) {
			t.Fatalf("recording output leaked secret %q in %q", secret, decoded)
		}
	}
}

func decodeRecordedOutputs(t *testing.T, buf []byte) string {
	t.Helper()
	var out strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(buf)), "\n") {
		if line == "" {
			continue
		}
		var event []json.RawMessage
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("unmarshal event %q: %v", line, err)
		}
		var kind, encoded string
		if err := json.Unmarshal(event[1], &kind); err != nil || kind != "o" {
			continue
		}
		if err := json.Unmarshal(event[2], &encoded); err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(raw)
	}
	return out.String()
}

func TestRecorderRedactsSplitChunksAndANSISequences(t *testing.T) {
	rec := newRecorder(nil, 1, 1<<20, 80, 24)
	rec.buf = rec.buf[:0]

	chunks := []string{
		// Split across multiple PTY chunks
		"export PASS",
		"WORD=super",
		"secret123\n",
		// Wrapped and split by ANSI CSI color codes across chunks
		"export \x1b[31mPASS",
		"WORD\x1b[0m=\x1b[32msuper\x1b[1m",
		"ansiSecret999\x1b[0m\n",
		// Bearer token split with ANSI styling
		"Authorization: Bearer \x1b[33mtok_live_",
		"ansi_split_789\x1b[0m\n",
		// URL password with ANSI styling
		"db=postgres://admin:\x1b[31mmyAnsi",
		"Pass\x1b[0m@10.0.0.5:5432/picus\n",
		// Multi-line PEM private key split across chunks
		"-----BEGIN RSA PRIVATE KEY-----\n",
		"MIIEowIBAAKCAQEA",
		"secretKeyBodyLine1\n",
		"-----END RSA PRIVATE KEY-----\n",
		// Trailing incomplete line (no newline) containing a secret, committed on flush/commitAll
		"API_KEY=trail",
		"ingSecret456",
	}
	for _, chunk := range chunks {
		if !rec.output([]byte(chunk)) {
			t.Fatalf("output(%q) returned false", chunk)
		}
	}
	rec.commitAll()

	decoded := decodeRecordedOutputs(t, rec.buf)
	plain, _ := stripANSI(decoded)
	for _, secret := range []string{
		"supersecret123",
		"ansiSecret999",
		"tok_live_ansi_split_789",
		"myAnsiPass",
		"secretKeyBodyLine1",
		"trailingSecret456",
	} {
		if strings.Contains(decoded, secret) || strings.Contains(plain, secret) {
			t.Fatalf("recording leaked secret %q\nraw: %q\nplain: %q", secret, decoded, plain)
		}
	}
	// Non-secret ANSI styling around the key name should be preserved.
	if !strings.Contains(decoded, "\x1b[31mPASSWORD\x1b[0m=\x1b[32m[REDACTED]\x1b[0m") {
		t.Fatalf("expected ANSI styling around redacted value to be preserved, got: %q", decoded)
	}
}
