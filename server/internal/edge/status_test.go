package edge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

// The answer to hello is written to status.json: the upgrade in install.sh waits for it to know the
// new binary reached the platform.
func TestHelloAckWritesStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		if env, ok := readEnvelope(ctx, t, c); !ok || env.Type != edgeproto.TypeHello {
			t.Errorf("first frame %+v", env)
			return
		}
		ack, _ := edgeproto.Encode(edgeproto.TypeHelloAck, "", edgeproto.HelloAck{Protocol: 1, Status: edgeproto.LinkOK})
		_ = c.Write(ctx, websocket.MessageText, ack)
		for ctx.Err() == nil {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	a := testAgent(srv.URL)
	a.StateDir = t.TempDir()
	a.Version = "0.1.0"
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- a.Run(runCtx) }()
	defer func() { stop(); <-done }()

	path := filepath.Join(a.StateDir, "status.json")
	for ctx.Err() == nil {
		raw, err := os.ReadFile(path)
		if err == nil {
			var got map[string]any
			if json.Unmarshal(raw, &got) != nil || got["version"] != "0.1.0" || got["status"] != "ok" || got["protocol"] != float64(1) || got["connected_at"] == "" || got["pid"] != float64(os.Getpid()) {
				t.Fatalf("status.json = %s", raw)
			}
			if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
				t.Errorf("mode %v", st.Mode())
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no status.json")
}
