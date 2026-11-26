package devices

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
	picusstore "picus/internal/store"
)

// An Edge's history: the first hello is "online"; a tunnel that drops and comes back within the
// grace period leaves nothing; one that stays down becomes "offline" at its last frame. The first
// report of a grant is its baseline, a later different one is a "scope" change naming that grant,
// changes within a minute of each other share one row; what the Edge found on its own (a container runtime's name) is no grant.
func TestEdgeHistory(t *testing.T) {
	url := os.Getenv("PICUS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := picusstore.Open(ctx, url)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(pool.Close)
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts) VALUES ('history-test', '{}') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM devices WHERE id = $1`, id) })

	var agentID int64
	if err := pool.QueryRow(ctx, "INSERT INTO edge_agents (device_id) VALUES ($1) RETURNING id", id).Scan(&agentID); err != nil {
		t.Fatal(err)
	}

	s := &store{pool: pool}
	h := newHub(s, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.offlineGrace = 300 * time.Millisecond
	t.Cleanup(func() { h.stop(context.Background()) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.serve(r.Context(), agentID, conn)
	}))
	t.Cleanup(srv.Close)

	connect := func() *websocket.Conn {
		conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	send := func(conn *websocket.Conn, kind string, payload any) {
		frame, err := edgeproto.Encode(kind, "", payload)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Write(ctx, websocket.MessageText, frame); err != nil {
			t.Fatal(err)
		}
	}
	facts := func(actions, terminal bool, runtime string) edgeproto.HostFacts {
		return edgeproto.HostFacts{Hostname: "history-test", Scope: &actioncatalog.Scope{Actions: actions}, Terminal: &edgeproto.TerminalScope{Enabled: terminal, User: "ops"},
			Containers: &edgeproto.ContainerScope{Enabled: true, Socket: "/run/containerd/containerd.sock", Runtime: runtime}}
	}
	// history waits until the recorded events, oldest first, are want (or the deadline passes).
	history := func(want ...string) {
		t.Helper()
		var got []string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			events, err := s.events(ctx, id, time.Now().Add(-time.Hour), 50)
			if err != nil {
				t.Fatal(err)
			}
			got = got[:0]
			for _, e := range slices.Backward(events) {
				got = append(got, e.Kind+strings.Join(e.Changed, ","))
			}
			if slices.Equal(got, want) {
				return
			}
		}
		t.Fatalf("events = %v, want %v", got, want)
	}

	conn := connect()
	send(conn, edgeproto.TypeHello, edgeproto.Hello{
		EdgeVersion: "1.0",
		Protocol:    &edgeproto.ProtocolRange{Min: edgeproto.ProtocolMin, Max: edgeproto.ProtocolMax},
		Features:    edgeproto.Features,
	})
	send(conn, edgeproto.TypeFacts, facts(false, false, "containerd"))
	send(conn, edgeproto.TypeFacts, facts(false, false, ""))
	send(conn, edgeproto.TypeFacts, facts(false, true, ""))
	send(conn, edgeproto.TypeFacts, facts(true, true, "containerd"))
	history("online", "scopeactions,terminal")

	conn.Close(websocket.StatusNormalClosure, "")
	conn = connect()
	send(conn, edgeproto.TypeHello, edgeproto.Hello{
		EdgeVersion: "1.0",
		Protocol:    &edgeproto.ProtocolRange{Min: edgeproto.ProtocolMin, Max: edgeproto.ProtocolMax},
		Features:    edgeproto.Features,
	})
	time.Sleep(3 * h.offlineGrace)
	history("online", "scopeactions,terminal")

	conn.Close(websocket.StatusNormalClosure, "")
	history("online", "scopeactions,terminal", "offline")
}

// Edges left online in the history by a platform that stopped are closed once the new process
// has given them the grace period to come back.
func TestSweepClosesHistoryLeftOnline(t *testing.T) {
	url := os.Getenv("PICUS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := picusstore.Open(ctx, url)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(pool.Close)
	var id int64
	if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts, last_seen_at) VALUES ('sweep-test', '{}', now() - interval '1 hour') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM devices WHERE id = $1`, id) })
	if _, err := pool.Exec(ctx, `INSERT INTO device_events (device_id, at, kind) VALUES ($1, now() - interval '2 hours', 'online')`, id); err != nil {
		t.Fatal(err)
	}

	s := &store{pool: pool}
	h := newHub(s, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.offlineGrace = 50 * time.Millisecond
	h.serving.Add(1)
	h.sweepOffline()

	events, err := s.events(ctx, id, time.Now().Add(-3*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Kind != "offline" {
		t.Fatalf("events = %+v, want offline after online", events)
	}
}

// SetOfflineGraceForTest shortens the disconnect grace for the HTTP tunnel tests.
func SetOfflineGraceForTest(m *Module, grace time.Duration) {
	m.hub.offlineGrace = grace
}
