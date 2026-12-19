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
