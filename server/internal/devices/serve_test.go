package devices

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	picusstore "picus/internal/store"
)

// A tunnel registered for a device that no longer exists, which is what remains when a removal
// lands between the credential check and the registration, is closed before it reads a frame.
func TestServeClosesTunnelOfMissingDevice(t *testing.T) {
	url := os.Getenv("PICUS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	pool, err := picusstore.Open(context.Background(), url)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(pool.Close)

	h := newHub(&store{pool: pool}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	const missing = int64(987654321)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.serve(r.Context(), missing, conn)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	_, _, err = conn.Read(ctx)
	if status := websocket.CloseStatus(err); status != websocket.StatusPolicyViolation {
		t.Fatalf("close status = %v (%v), want policy violation", status, err)
	}
	// The server's clean-up runs just after the close frame goes out.
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		left := len(h.sessions)
		h.mu.Unlock()
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions left registered", left)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
