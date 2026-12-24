package edge

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

func writeServerCertPEM(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
	caPath := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return caPath
}

func TestEnrollRefusesRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(edgeproto.EnrollResponse{DeviceID: 1, Credential: "leaked"})
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/api/v1/devices/enroll", http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	_, err := EnrollWithCA(context.Background(), redirector.URL, "secret-token", edgeproto.HostFacts{Hostname: "h1"}, true, "")
	if err == nil || !strings.Contains(err.Error(), "重定向") {
		t.Fatalf("expected redirect refusal error, got %v", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted %d times", targetHits.Load())
	}
}

func TestEnrollAndAgentRespectCustomCAFile(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/devices/enroll":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(edgeproto.EnrollResponse{DeviceID: 42, Credential: "cred-ca-test"})
		case "/api/v1/devices/tunnel":
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Errorf("accept: %v", err)
				return
			}
			defer c.CloseNow()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if env, ok := readEnvelope(ctx, t, c); !ok || env.Type != edgeproto.TypeHello {
				t.Errorf("expected hello, got %+v", env)
			}
			close(done)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Without custom CA, self-signed TLS server must be rejected.
	if _, err := EnrollWithCA(context.Background(), srv.URL, "tok", edgeproto.HostFacts{Hostname: "h1"}, false, ""); err == nil {
		t.Fatal("expected TLS verification failure without caFile")
	}

	// Missing or invalid CA file fails cleanly.
	if _, err := PlatformHTTPClient(filepath.Join(t.TempDir(), "missing.crt")); err == nil {
		t.Fatal("expected error for missing CA file")
	}
	badCA := filepath.Join(t.TempDir(), "bad.crt")
	if err := os.WriteFile(badCA, []byte("not-a-cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PlatformHTTPClient(badCA); err == nil {
		t.Fatal("expected error for invalid PEM CA file")
	}

	caFile := writeServerCertPEM(t, srv)
	cred, err := EnrollWithCA(context.Background(), srv.URL, "tok", edgeproto.HostFacts{Hostname: "h1"}, false, caFile)
	if err != nil {
		t.Fatalf("EnrollWithCA with valid CA failed: %v", err)
	}
	if cred.DeviceID != 42 || cred.Credential != "cred-ca-test" {
		t.Fatalf("unexpected credential: %+v", cred)
	}

	// Agent using the same CAFile connects over wss:// cleanly.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runCtx, stop := context.WithCancel(ctx)
	agent := &Agent{
		Server:            srv.URL,
		CAFile:            caFile,
		Credential:        cred.Credential,
		Version:           "test",
		Log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		HeartbeatInterval: 50 * time.Millisecond,
		FactsInterval:     time.Hour,
		MinBackoff:        10 * time.Millisecond,
		MaxBackoff:        40 * time.Millisecond,
	}
	errc := make(chan error, 1)
	go func() { errc <- agent.Run(runCtx) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("agent failed to connect to TLS tunnel with custom CA")
	}
	stop()
	if err := <-errc; err != nil {
		t.Fatalf("agent.Run: %v", err)
	}
}
