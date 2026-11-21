package edge

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

func testAgent(url string) *Agent {
	return &Agent{
		Server: url, Insecure: true, Credential: "cred", Version: "test",
		Log:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		HeartbeatInterval: 50 * time.Millisecond, FactsInterval: time.Hour,
		MinBackoff: 10 * time.Millisecond, MaxBackoff: 40 * time.Millisecond, StableAfter: time.Hour,
	}
}

func readEnvelope(ctx context.Context, t *testing.T, c *websocket.Conn) (edgeproto.Envelope, bool) {
	t.Helper()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Errorf("read: %v", err)
		return edgeproto.Envelope{}, false
	}
	var env edgeproto.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Errorf("decode: %v", err)
		return edgeproto.Envelope{}, false
	}
	return env, true
}

func TestAgentTunnel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		if r.Header.Get("Authorization") != "Bearer cred" {
			t.Errorf("bad authorization header")
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		for _, want := range []string{edgeproto.TypeHello, edgeproto.TypeFacts, edgeproto.TypeHeartbeat} {
			env, ok := readEnvelope(ctx, t, c)
			if !ok || env.Type != want {
				t.Errorf("got %q, want %s", env.Type, want)
				return
			}
		}
		ping, _ := edgeproto.Encode(edgeproto.TypeRequest, "r1", edgeproto.Request{Method: edgeproto.MethodPing})
		unknown, _ := edgeproto.Encode(edgeproto.TypeRequest, "r2", edgeproto.Request{Method: "nope"})
		c.Write(ctx, websocket.MessageText, ping)
		c.Write(ctx, websocket.MessageText, unknown)
		seen := map[string]edgeproto.Response{}
		for len(seen) < 2 {
			env, ok := readEnvelope(ctx, t, c)
			if !ok {
				return
			}
			if env.Type != edgeproto.TypeResponse {
				continue // heartbeats keep coming
			}
			var resp edgeproto.Response
			json.Unmarshal(env.Payload, &resp)
			seen[env.ID] = resp
		}
		if seen["r1"].Error != "" || string(seen["r1"].Result) != "{}" {
			t.Errorf("ping response: %+v", seen["r1"])
		}
		if seen["r2"].Error != "unsupported method: nope" {
			t.Errorf("unknown method response: %+v", seen["r2"])
		}
	}))
	defer srv.Close()

	runCtx, stop := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- testAgent(srv.URL).Run(runCtx) }()
	<-done
	stop()
	if err := <-errc; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestAgentRevoked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(edgeproto.RevokedHeader, "1")
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := testAgent(srv.URL).Run(ctx); err != ErrRevoked {
		t.Fatalf("got %v, want ErrRevoked", err)
	}
}

// A 401 without the revoked marker may come from a proxy; the agent must keep retrying.
func TestAgentBare401Retries(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- testAgent(srv.URL).Run(ctx) }()
	deadline := time.Now().Add(8 * time.Second)
	for attempts.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-errc:
		t.Fatalf("Run returned %v after a bare 401; it must keep retrying", err)
	default:
	}
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if attempts.Load() < 3 {
		t.Fatalf("only %d attempts", attempts.Load())
	}
}

type warningCounter struct {
	slog.Handler
	warnings atomic.Int32
}

func (h *warningCounter) Handle(_ context.Context, r slog.Record) error {
	if r.Level == slog.LevelWarn {
		h.warnings.Add(1)
	}
	return nil
}

func TestAgentUnknownCredentialRetries(t *testing.T) {
	type attempt struct {
		at       time.Time
		warnings int32
	}
	handler := &warningCounter{Handler: slog.NewTextHandler(io.Discard, nil)}
	attempts := make(chan attempt, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case attempts <- attempt{at: time.Now(), warnings: handler.warnings.Load()}:
		default:
		}
		w.Header().Set(edgeproto.UnknownCredentialHeader, "1")
		http.Error(w, "unknown credential", http.StatusUnauthorized)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a := testAgent(srv.URL)
	a.Log = slog.New(handler)
	a.rejectLogEvery = time.Hour
	a.methods = DefaultMethods() // Keep restart watcher warnings out of this tunnel test.
	errc := make(chan error, 1)
	go func() { errc <- a.Run(ctx) }()

	var previous time.Time
	var startupWarnings int32
	for i := range 5 {
		select {
		case got := <-attempts:
			if i == 0 {
				startupWarnings = got.warnings // Run already logged the --insecure warning.
			} else if gap := got.at.Sub(previous); gap < 15*time.Millisecond {
				t.Errorf("retry %d came after %s, want at least 15ms", i, gap)
			}
			previous = got.at
		case err := <-errc:
			t.Fatalf("Run returned %v after %d attempts", err, i)
		case <-ctx.Done():
			t.Fatalf("only %d attempts before timeout", i)
		}
	}
	select {
	case err := <-errc:
		t.Fatalf("Run returned %v instead of retrying", err)
	default:
	}
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if got := handler.warnings.Load() - startupWarnings; got != 1 {
		t.Errorf("got %d retry warnings, want 1", got)
	}
}

func TestAgentReconnectsOnceCredentialKnown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var attempts atomic.Int32
	connected := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) <= 3 {
			w.Header().Set(edgeproto.UnknownCredentialHeader, "1")
			http.Error(w, "unknown credential", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		env, ok := readEnvelope(ctx, t, c)
		if !ok {
			return
		}
		if env.Type != edgeproto.TypeHello {
			t.Errorf("first frame = %q, want %s", env.Type, edgeproto.TypeHello)
			return
		}
		select {
		case connected <- struct{}{}:
		default:
		}
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	errc := make(chan error, 1)
	go func() { errc <- testAgent(srv.URL).Run(ctx) }()

	select {
	case <-connected:
	case err := <-errc:
		t.Fatalf("Run returned %v before connecting", err)
	case <-ctx.Done():
		t.Fatal("Agent did not connect once the credential became known")
	}
	select {
	case err := <-errc:
		t.Fatalf("Run returned %v after connecting", err)
	default:
	}
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestAgentRefusesPlainHTTP(t *testing.T) {
	a := testAgent("http://picus.example.com")
	a.Insecure = false
	if err := a.Run(context.Background()); err == nil {
		t.Fatal("Run accepted http:// without Insecure")
	}
}

func TestAgentReconnects(t *testing.T) {
	var connects atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		connects.Add(1)
		c.Close(websocket.StatusGoingAway, "bye") // drop every tunnel immediately
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- testAgent(srv.URL).Run(ctx) }()
	deadline := time.Now().Add(8 * time.Second)
	for connects.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	if connects.Load() < 3 {
		t.Fatalf("agent connected only %d times", connects.Load())
	}
}
