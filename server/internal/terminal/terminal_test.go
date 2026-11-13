package terminal

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/store"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	flushEvery, checkEvery = 50*time.Millisecond, 50*time.Millisecond
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_terminal"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	testPool, err = store.Open(ctx, parsed.String())
	if err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

// memStream is a terminal in memory: tests feed its output and read what was typed into it.
type memStream struct {
	out    chan outMsg
	closed chan struct{}
	once   sync.Once

	mu      sync.Mutex
	input   []byte
	acked   int
	resizes [][2]int
}

func newMemStream() *memStream {
	return &memStream{out: make(chan outMsg, 64), closed: make(chan struct{})}
}

func (s *memStream) Read(ctx context.Context) ([]byte, error) {
	select {
	case m := <-s.out:
		return m.data, m.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closed:
		return nil, errors.New("stream closed")
	}
}

func (s *memStream) Ack(_ context.Context, n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acked += n
	return nil
}

func (s *memStream) Write(_ context.Context, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.input = append(s.input, data...)
	return nil
}

func (s *memStream) Resize(_ context.Context, cols, rows int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resizes = append(s.resizes, [2]int{cols, rows})
	return nil
}

func (s *memStream) Close() { s.once.Do(func() { close(s.closed) }) }

func (s *memStream) feed(text string) { s.out <- outMsg{data: []byte(text)} }
func (s *memStream) end(err error)    { s.out <- outMsg{err: err} }

func (s *memStream) typed() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.input)
}

func (s *memStream) ackedBytes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acked
}

func (s *memStream) lastResize() [2]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.resizes) == 0 {
		return [2]int{}
	}
	return s.resizes[len(s.resizes)-1]
}

func (s *memStream) isClosed() bool {
	select {
	case <-s.closed:
		return true
	default:
		return false
	}
}

// fakeDevices has one device, 3.
type fakeDevices struct {
	mu      sync.Mutex
	scope   *edgeproto.TerminalScope
	online  bool
	openErr error
	streams []*memStream
}

func (f *fakeDevices) Devices(context.Context) ([]devices.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	status := "offline"
	if f.online {
		status = "online"
	}
	return []devices.Device{{ID: 3, Name: "edge-demo-01", Status: status, Facts: edgeproto.HostFacts{Terminal: f.scope}}}, nil
}

func (f *fakeDevices) setOnline(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.online = v
}

func (f *fakeDevices) setScope(v *edgeproto.TerminalScope) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scope = v
}

func (f *fakeDevices) setOpenErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openErr = err
}

func (f *fakeDevices) Call(context.Context, int64, string, any) (json.RawMessage, error) {
	return nil, errors.New("unexpected call")
}

func (f *fakeDevices) OpenTerminal(_ context.Context, deviceID int64, open edgeproto.TermOpen) (devices.TerminalStream, edgeproto.TermOpened, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return nil, edgeproto.TermOpened{}, f.openErr
	}
	if deviceID != 3 || open.MaxSeconds != 300 || open.Cols != 100 || open.Rows != 30 || open.User != "ops" || open.Shell != "/bin/bash" {
		return nil, edgeproto.TermOpened{}, fmt.Errorf("unexpected open %d %+v", deviceID, open)
	}
	s := newMemStream()
	f.streams = append(f.streams, s)
	return s, edgeproto.TermOpened{User: "ops", Shell: "/bin/bash"}, nil
}

// running counts the shells that were opened and not closed.
func (f *fakeDevices) running() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.streams {
		if !s.isClosed() {
			n++
		}
	}
	return n
}

func (f *fakeDevices) stream(t *testing.T) *memStream {
	t.Helper()
	var s *memStream
	eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.streams) == 0 {
			return false
		}
		s = f.streams[len(f.streams)-1]
		return true
	})
	return s
}

type noIncidents struct{}

func (noIncidents) Incident(context.Context, int64) (incidents.Incident, error) {
	return incidents.Incident{}, incidents.ErrNotFound
}

type env struct {
	t    *testing.T
	m    *Module
	devs *fakeDevices
	srv  *httptest.Server
}

func newEnv(t *testing.T, opts Options) *env {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(),
		`TRUNCATE terminal_sessions, action_requests, jobs, audit_log, sessions, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	devs := &fakeDevices{online: true, scope: &edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash"}}
	queue := jobs.New(testPool, log)
	acts := actions.New(testPool, queue, devs, noIncidents{}, log)
	authService := auth.NewService(testPool)
	m := New(testPool, queue, acts, devs, authService, opts, log)
	srv := httptest.NewServer(httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, testPool.Ping, acts, m))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		m.Stop(ctx)
	})
	return &env{t: t, m: m, devs: devs, srv: srv}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// login creates a user with the role and returns its cookie.
func (e *env) login(username, role string) string {
	e.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("pw-"+username), bcrypt.MinCost)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := testPool.Exec(context.Background(),
		`INSERT INTO users (username, display_name, password_hash, role) VALUES ($1, $2, $3, $4)`,
		username, "显示-"+username, string(hash), role); err != nil {
		e.t.Fatal(err)
	}
	status, _, header := e.do("POST", "/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":%q}`, username, "pw-"+username), "")
	if status != http.StatusOK {
		e.t.Fatalf("login %s: %d", username, status)
	}
	return header.Get("Set-Cookie")
}

func (e *env) do(method, path, body, cookie string) (int, map[string]any, http.Header) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, resp.Header
}

func (e *env) expect(status int, method, path, body, cookie string) map[string]any {
	e.t.Helper()
	got, out, _ := e.do(method, path, body, cookie)
	if got != status {
		e.t.Fatalf("%s %s: want %d, got %d %v", method, path, status, got, out)
	}
	return out
}

// approved files a terminal request as requester and has approver approve it; it returns its id.
func (e *env) approved(requester, approver string) int64 {
	e.t.Helper()
	id := e.requested(requester)
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, approver)
	return id
}

func (e *env) requested(requester string) int64 {
	e.t.Helper()
	created := e.expect(http.StatusCreated, "POST", "/api/v1/terminal/requests", `{"device_id":3,"reason":"排查磁盘","minutes":5}`, requester)
	if created["action"] != "terminal.open" || created["status"] != "pending" {
		e.t.Fatalf("request %v", created)
	}
	return int64(created["id"].(float64))
}

func (e *env) requestStatus(id int64) string {
	e.t.Helper()
	var status string
	if err := testPool.QueryRow(context.Background(), `SELECT status FROM action_requests WHERE id = $1`, id).Scan(&status); err != nil {
		e.t.Fatal(err)
	}
	return status
}

// dial opens the terminal WebSocket of a request, as a page of this server unless origin says otherwise.
func (e *env) dial(cookie string, id int64, origin string) (*websocket.Conn, *http.Response, error) {
	header := http.Header{"Cookie": {cookie}}
	if origin != "" {
		header.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+fmt.Sprintf("/api/v1/terminal/requests/%d/connect?cols=100&rows=30", id),
		&websocket.DialOptions{HTTPHeader: header})
}

func (e *env) connect(cookie string, id int64) *websocket.Conn {
	e.t.Helper()
	conn, _, err := e.dial(cookie, id, e.srv.URL)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readFrame(t *testing.T, conn *websocket.Conn) (websocket.MessageType, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return typ, data
}

func readText(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	typ, data := readFrame(t, conn)
	if typ != websocket.MessageText {
		t.Fatalf("want a text frame, got binary %q", data)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// expectEnd reads until the end frame (skipping output) and returns it.
func expectEnd(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	for {
		typ, data := readFrame(t, conn)
		if typ != websocket.MessageText {
			continue
		}
		var out map[string]any
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		if out["type"] != "end" {
			t.Fatalf("want an end frame, got %v", out)
		}
		return out
	}
}

// drain reads until the connection is closed.
func drain(conn *websocket.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			return
		}
	}
}

func (e *env) expectRefused(cookie string, id int64, reason string) {
	e.t.Helper()
	conn := e.connect(cookie, id)
	if end := expectEnd(e.t, conn); end["reason"] != reason {
		e.t.Fatalf("want %s, got %v", reason, end)
	}
}

func (e *env) userID(username string) int64 {
	e.t.Helper()
	var id int64
	if err := testPool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = $1`, username).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) session(id int64) Session {
	e.t.Helper()
	s, err := getSession(context.Background(), testPool, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) waitEnded(id int64) Session {
	e.t.Helper()
	eventually(e.t, func() bool { return e.session(id).Status == statusEnded })
	return e.session(id)
}

type auditRow struct {
	actor, action, target string
	detail                map[string]any
}

func (e *env) audit(action string) []auditRow {
	e.t.Helper()
	rows, err := testPool.Query(context.Background(),
		`SELECT actor, action, target, detail FROM audit_log WHERE action = $1 ORDER BY id`, action)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.actor, &r.action, &r.target, &r.detail); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// recordingLines returns the stored recording, one event per line.
func (e *env) recordingLines(id int64) []string {
	e.t.Helper()
	rows, err := testPool.Query(context.Background(), `SELECT data FROM terminal_recording_chunks WHERE session_id = $1 ORDER BY seq`, id)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			e.t.Fatal(err)
		}
		lines = append(lines, strings.Split(strings.TrimRight(string(data), "\n"), "\n")...)
	}
	return lines
}

// shownOutput decodes the "o" events of a recording into what the terminal printed.
func shownOutput(t *testing.T, lines []string) string {
	t.Helper()
	var out strings.Builder
	for _, line := range lines {
		var event []any
		if err := json.Unmarshal([]byte(line), &event); err != nil || len(event) != 3 {
			t.Fatalf("bad recording line %q", line)
		}
		if event[1] == "o" {
			raw, err := base64.StdEncoding.DecodeString(event[2].(string))
			if err != nil {
				t.Fatal(err)
			}
			out.Write(raw)
		}
	}
	return out.String()
}

// ranSession opens a session as requester, has the shell print output and the browser disconnect,
// and returns the ended session.
func (e *env) ranSession(requester, approver, output string) Session {
	e.t.Helper()
	id := e.approved(requester, approver)
	conn := e.connect(requester, id)
	ready := readText(e.t, conn)
	stream := e.devs.stream(e.t)
	stream.feed(output)
	if typ, data := readFrame(e.t, conn); typ != websocket.MessageBinary || string(data) != output {
		e.t.Fatalf("output frame %v %q", typ, data)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	return e.waitEnded(int64(ready["session_id"].(float64)))
}

func TestRequestRefusals(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	viewer := e.login("vic", "viewer")
	on := &edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash"}
	const ok = `{"device_id":3,"reason":"x"}`

	for _, c := range []struct {
		name, cookie, body, code string
		scope                    *edgeproto.TerminalScope
		status                   int
	}{
		{"viewer", viewer, ok, "auth.forbidden", on, http.StatusForbidden},
		{"unknown device", alice, `{"device_id":99,"reason":"x"}`, "terminal.device_not_found", on, http.StatusBadRequest},
		{"blank reason", alice, `{"device_id":3,"reason":" "}`, "actions.reason_required", on, http.StatusBadRequest},
		{"too long", alice, `{"device_id":3,"reason":"x","minutes":500}`, "actions.invalid_params", on, http.StatusBadRequest},
		{"closed by its owner", alice, ok, "terminal.not_enabled_on_device", &edgeproto.TerminalScope{}, http.StatusBadRequest},
		{"an Edge without terminals", alice, ok, "terminal.not_enabled_on_device", nil, http.StatusBadRequest},
	} {
		e.devs.setScope(c.scope)
		if got := e.expect(c.status, "POST", "/api/v1/terminal/requests", c.body, c.cookie); got["code"] != c.code {
			t.Fatalf("%s: %v", c.name, got)
		}
	}

	// The request records who the shell would be, for the approver to see and for the opening to check.
	e.devs.setScope(&edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash", Privileged: true})
	id := e.requested(alice)
	var params map[string]string
	if err := testPool.QueryRow(context.Background(), `SELECT params FROM action_requests WHERE id = $1`, id).Scan(&params); err != nil ||
		params["user"] != "ops" || params["shell"] != "/bin/bash" || params["privileged"] != "true" || params["minutes"] != "5" {
		t.Fatalf("params %v %v", params, err)
	}
	// The same gate as any request, and no execution job: the platform does not run a terminal.
	if got := e.expect(http.StatusForbidden, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, alice); got["code"] != "actions.self_approval" {
		t.Fatalf("%v", got)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, bob)
	var jobCount int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = 'action_execute'`).Scan(&jobCount); err != nil || jobCount != 0 {
		t.Fatalf("execute jobs %d %v", jobCount, err)
	}
}

func TestConnectRefusalsDoNotSpendTheApproval(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	carol := e.login("carol", "operator")
	id := e.approved(alice, bob)
	on := &edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash"}
	fill := func(n int) { // n active sessions on the device
		for range n {
			if _, err := testPool.Exec(context.Background(), `INSERT INTO terminal_sessions (request_id, device_id, username, user_id, cols, rows, max_seconds, status)
				VALUES ((SELECT coalesce(max(request_id), 1000) + 1 FROM terminal_sessions), 3, 'x', 0, 80, 24, 60, 'active')`); err != nil {
				t.Fatal(err)
			}
		}
	}

	traced := 0
	for _, c := range []struct {
		name, cookie, want string
		setup              func()
		trace              bool // the requester tried: it is left in the audit log
	}{
		{"another operator", carol, "terminal_not_requester", func() {}, false},
		{"the approver", bob, "terminal_not_requester", func() {}, false},
		{"device offline", alice, "device_offline", func() { e.devs.setOnline(false) }, true},
		{"closed by its owner", alice, "not_enabled_on_device", func() { e.devs.setScope(&edgeproto.TerminalScope{}) }, true},
		{"another login user", alice, "scope_changed", func() { e.devs.setScope(&edgeproto.TerminalScope{Enabled: true, User: "root", Shell: "/bin/bash"}) }, true},
		{"another shell", alice, "scope_changed", func() { e.devs.setScope(&edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/zsh"}) }, true},
		{"became privileged", alice, "scope_changed", func() {
			e.devs.setScope(&edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash", Privileged: true})
		}, true},
		{"too many sessions", alice, "too_many_sessions", func() { fill(edgeproto.TermMaxSessions) }, true},
	} {
		e.devs.setOnline(true)
		e.devs.setScope(on)
		c.setup()
		e.expectRefused(c.cookie, id, c.want)
		if c.trace {
			traced++
		}
	}
	if _, err := testPool.Exec(context.Background(), `DELETE FROM terminal_sessions`); err != nil {
		t.Fatal(err)
	}
	e.devs.setOnline(true)
	e.devs.setScope(on)
	if got := len(e.audit("terminal.open_failed")); got != traced {
		t.Fatalf("%d refusals traced, want %d", got, traced)
	}
	if rows := e.audit("terminal.open_failed"); rows[0].actor != "alice" || rows[0].target != fmt.Sprintf("action_request:%d", id) || rows[0].detail["reason"] != "device_offline" {
		t.Fatalf("trace %+v", rows[0])
	}

	// A page of another site, or none at all, cannot upgrade.
	for name, origin := range map[string]string{"cross origin": "http://evil.example", "no origin": "", "null origin": "null"} {
		_, resp, err := e.dial(alice, id, origin)
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: err %v resp %v", name, err, resp)
		}
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		if body["code"] != "terminal.origin_rejected" {
			t.Fatalf("%s: %v", name, body)
		}
	}
	// Nothing was spent, and a request nobody approved cannot be opened.
	if status := e.requestStatus(id); status != "approved" {
		t.Fatalf("status %s", status)
	}
	e.expectRefused(alice, e.requested(alice), "terminal_not_approved")
	// Past its window it is refused too, and traced.
	if _, err := testPool.Exec(context.Background(), `UPDATE action_requests SET execute_by = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	e.expectRefused(alice, id, "expired")
}

func TestSessionKeepsOutputAndNeverInput(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	conn := e.connect(alice, id)

	ready := readText(t, conn)
	if ready["type"] != "ready" || ready["login_user"] != "ops" || ready["shell"] != "/bin/bash" || ready["device_name"] != "edge-demo-01" ||
		ready["idle_timeout_seconds"] != float64(600) || ready["expires_at"] == "" {
		t.Fatalf("ready %v", ready)
	}
	sessionID := int64(ready["session_id"].(float64))
	stream := e.devs.stream(t)
	ctx := context.Background()

	const keystrokes = "typed-by-hand hunter2\n"
	if err := conn.Write(ctx, websocket.MessageBinary, []byte(keystrokes)); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return stream.typed() == keystrokes })
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":9999,"rows":1}`)); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return stream.lastResize() == [2]int{edgeproto.TermMaxCols, edgeproto.TermMinRows} })
	// Anything else in a text frame is ignored.
	_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"nonsense"}`))
	_ = conn.Write(ctx, websocket.MessageText, []byte(`not json`))

	stream.feed("hello world\r\n")
	if typ, data := readFrame(t, conn); typ != websocket.MessageBinary || string(data) != "hello world\r\n" {
		t.Fatalf("output %v %q", typ, data)
	}
	eventually(t, func() bool { return stream.ackedBytes() == len("hello world\r\n") })

	// While it runs: not replayable, listed as active, not endable by an operator.
	e.expect(http.StatusConflict, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d/recording", sessionID), ``, alice)
	got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d", sessionID), ``, alice)
	if got["status"] != "active" || got["can_replay"] != false || got["can_terminate"] != false || got["username"] != "alice" ||
		got["approved_by"] != "bob" || got["login_user"] != "ops" {
		t.Fatalf("session %v", got)
	}

	_ = conn.Close(websocket.StatusNormalClosure, "")
	s := e.waitEnded(sessionID)
	if s.EndReason != reasonClientClosed || s.EndedBy != "alice" || s.RecordingBytes != int64(len("hello world\r\n")) || s.Cols != 100 || s.Rows != 30 {
		t.Fatalf("ended %+v", s)
	}
	if s.ApprovedByID == nil || *s.ApprovedByID != e.userID("bob") {
		t.Fatalf("approved by id %v", s.ApprovedByID)
	}
	eventually(t, func() bool { return stream.isClosed() })
	if status := e.requestStatus(id); status != "succeeded" {
		t.Fatalf("request %s", status)
	}

	lines := e.recordingLines(sessionID)
	if !strings.HasSuffix(lines[0], `,"r","100x30"]`) || !strings.Contains(strings.Join(lines, "\n"), `"r","500x5"`) {
		t.Fatalf("recording %v", lines)
	}
	if shown := shownOutput(t, lines); shown != "hello world\r\n" {
		t.Fatalf("shown %q", shown)
	}
	// The keystrokes are nowhere: not in the recording, not in the audit log, not in the session row.
	everything := strings.Join(lines, "\n")
	rows, err := testPool.Query(ctx, `SELECT detail::text FROM audit_log`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			t.Fatal(err)
		}
		everything += detail
	}
	rows.Close()
	for _, needle := range []string{"hunter2", base64.StdEncoding.EncodeToString([]byte(keystrokes)), base64.StdEncoding.EncodeToString([]byte("hunter2"))} {
		if strings.Contains(everything, needle) {
			t.Fatalf("keystrokes leaked as %q", needle)
		}
	}

	opened, ended := e.audit("terminal.open"), e.audit("terminal.end")
	if len(opened) != 1 || opened[0].actor != "alice" || opened[0].target != fmt.Sprintf("terminal_session:%d", sessionID) ||
		opened[0].detail["approved_by"] != "bob" || opened[0].detail["device"] != "edge-demo-01" || opened[0].detail["login_user"] != "ops" {
		t.Fatalf("open audit %+v", opened)
	}
	if len(ended) != 1 || ended[0].actor != "alice" || ended[0].detail["reason"] != reasonClientClosed || ended[0].detail["request_id"] != float64(id) {
		t.Fatalf("end audit %+v", ended)
	}

	// One approval, one session.
	e.expectRefused(alice, id, "terminal_not_approved")
}

// A shell that did not start spends nothing: the same approval opens once the machine is ready.
func TestEdgeFailuresDoNotSpendTheApproval(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)

	failures := []struct {
		err            error
		reason, detail string
	}{
		{&devices.TerminalClosed{Reason: edgeproto.TermReasonDisabled}, "edge_refused", "terminal_disabled"},
		{&devices.TerminalClosed{Reason: edgeproto.TermReasonSpawnFailed}, "edge_refused", "spawn_failed"},
		{&devices.TerminalClosed{Reason: edgeproto.TermReasonScopeChanged}, "scope_changed", ""},
		{&devices.TerminalClosed{Reason: edgeproto.TermReasonTooMany}, "too_many_sessions", ""},
		{devices.ErrNotConnected, "device_offline", ""},
		{devices.ErrDisconnected, "edge_disconnected", ""},
		{context.DeadlineExceeded, "edge_refused", "no_answer"},
	}
	for _, c := range failures {
		e.devs.setOpenErr(c.err)
		if end := expectEnd(t, e.connect(alice, id)); end["reason"] != c.reason || end["detail"] != c.detail {
			t.Fatalf("%v: end %v", c.err, end)
		}
	}
	var sessions int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM terminal_sessions`).Scan(&sessions); err != nil || sessions != 0 || e.requestStatus(id) != "approved" {
		t.Fatalf("sessions %d (%v), request %s", sessions, err, e.requestStatus(id))
	}
	if got := len(e.audit("terminal.open_failed")); got != len(failures) {
		t.Fatalf("%d refusals traced", got)
	}

	e.devs.setOpenErr(nil)
	conn := e.connect(alice, id)
	ready := readText(t, conn)
	code := 3
	e.devs.stream(t).end(&devices.TerminalClosed{Reason: edgeproto.TermReasonExit, ExitCode: &code})
	if end := expectEnd(t, conn); end["reason"] != "exit" || end["detail"] != "3" {
		t.Fatalf("end %v", end)
	}
	s := e.waitEnded(int64(ready["session_id"].(float64)))
	if s.EndReason != "exit" || s.EndDetail != "3" || s.EndedBy != "alice" || e.requestStatus(id) != "succeeded" {
		t.Fatalf("ended %+v", s)
	}
}

// Two connections race for one approval: one shell is kept, the other is closed at once.
func TestOnlyOneConnectionKeepsTheApproval(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	first, second := e.connect(alice, id), e.connect(alice, id)

	results := make(chan map[string]any, 2)
	for _, conn := range []*websocket.Conn{first, second} {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, data, err := conn.Read(ctx)
			var frame map[string]any
			if err == nil {
				_ = json.Unmarshal(data, &frame)
			}
			results <- frame
		}()
	}
	a, b := <-results, <-results
	if a["type"] == b["type"] {
		t.Fatalf("both got %v and %v", a, b)
	}
	if lost := map[bool]map[string]any{true: a, false: b}[a["type"] == "end"]; lost["reason"] != "terminal_not_approved" {
		t.Fatalf("loser %v", lost)
	}
	eventually(t, func() bool { return e.devs.running() == 1 })
	var sessions int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM terminal_sessions`).Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("sessions %d %v", sessions, err)
	}
}

func TestIdleTimeout(t *testing.T) {
	e := newEnv(t, Options{IdleTimeout: 300 * time.Millisecond})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	conn := e.connect(alice, e.approved(alice, bob))
	ready := readText(t, conn)
	if ready["idle_timeout_seconds"] != float64(0) { // rounds down; the test limit is below a second
		t.Fatalf("ready %v", ready)
	}
	stream := e.devs.stream(t)
	// Output does not count as activity; only keystrokes do.
	stream.feed("tick\r\n")
	if end := expectEnd(t, conn); end["reason"] != "idle_timeout" {
		t.Fatalf("end %v", end)
	}
	s := e.waitEnded(int64(ready["session_id"].(float64)))
	if s.EndReason != "idle_timeout" || s.EndedBy != "system" {
		t.Fatalf("ended %+v", s)
	}
	if !stream.isClosed() {
		t.Fatal("the shell was not told to close")
	}
}

func TestSessionEndsWhenItsOwnerLosesAccess(t *testing.T) {
	for name, change := range map[string]string{
		"disabled": `UPDATE users SET disabled = TRUE WHERE username = 'alice'`,
		"demoted":  `UPDATE users SET role = 'viewer' WHERE username = 'alice'`,
		"deleted":  `DELETE FROM users WHERE username = 'alice'`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, Options{})
			alice := e.login("alice", "operator")
			bob := e.login("bob", "operator")
			conn := e.connect(alice, e.approved(alice, bob))
			ready := readText(t, conn)
			if _, err := testPool.Exec(context.Background(), change); err != nil {
				t.Fatal(err)
			}
			if end := expectEnd(t, conn); end["reason"] != "user_revoked" {
				t.Fatalf("end %v", end)
			}
			if s := e.waitEnded(int64(ready["session_id"].(float64))); s.EndedBy != "system" {
				t.Fatalf("ended %+v", s)
			}
		})
	}
}

func TestAdministratorTerminates(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	root := e.login("root", "admin")
	conn := e.connect(alice, e.approved(alice, bob))
	ready := readText(t, conn)
	sessionID := int64(ready["session_id"].(float64))
	path := fmt.Sprintf("/api/v1/terminal/sessions/%d/terminate", sessionID)

	e.expect(http.StatusForbidden, "POST", path, ``, bob)
	e.expect(http.StatusForbidden, "POST", path, ``, alice)
	got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d", sessionID), ``, root)
	if got["can_terminate"] != true {
		t.Fatalf("session %v", got)
	}
	got = e.expect(http.StatusOK, "POST", path, ``, root)
	if got["status"] != "ended" || got["end_reason"] != "terminated" || got["ended_by"] != "root" || got["can_terminate"] != false {
		t.Fatalf("terminated %v", got)
	}
	if end := expectEnd(t, conn); end["reason"] != "terminated" {
		t.Fatalf("end %v", end)
	}
	rows := e.audit("terminal.terminate")
	if len(rows) != 1 || rows[0].actor != "root" || rows[0].detail["reason"] != "terminated" {
		t.Fatalf("audit %+v", rows)
	}
	if len(e.audit("terminal.end")) != 0 {
		t.Fatal("a terminated session is audited once, as terminate")
	}
	e.expect(http.StatusConflict, "POST", path, ``, root)
	e.expect(http.StatusNotFound, "POST", "/api/v1/terminal/sessions/9999/terminate", ``, root)
}

func TestRecordingAccessAndPurge(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	carol := e.login("carol", "operator")
	root := e.login("root", "admin")
	viewer := e.login("vic", "viewer")
	s := e.ranSession(alice, bob, "token=abc123\r\n")
	path := fmt.Sprintf("/api/v1/terminal/sessions/%d/recording", s.ID)

	// Whoever has nothing to do with the session cannot tell it exists.
	e.expect(http.StatusForbidden, "GET", path, ``, viewer)
	for _, p := range []string{"", "/recording"} {
		if got := e.expect(http.StatusNotFound, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d%s", s.ID, p), ``, carol); got["code"] != "terminal.not_found" {
			t.Fatalf("%v", got)
		}
	}
	if len(e.audit("terminal.replay")) != 0 {
		t.Fatal("a refused read must not be audited as a replay")
	}

	// The approver, the owner and an administrator may replay; each read is audited.
	for _, who := range []string{bob, alice, root} {
		req, _ := http.NewRequest("GET", e.srv.URL+path, nil)
		req.Header.Set("Cookie", who)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/x-ndjson" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("replay %d %v", resp.StatusCode, resp.Header)
		}
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		var header map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &header); err != nil || header["version"] != float64(1) || header["cols"] != float64(100) ||
			header["rows"] != float64(30) || header["duration_ms"] == nil || header["started_at"] == nil {
			t.Fatalf("header %q", lines[0])
		}
		if shown := shownOutput(t, lines[1:]); shown != "token=abc123\r\n" {
			t.Fatalf("shown %q", shown)
		}
	}
	replays := e.audit("terminal.replay")
	if len(replays) != 3 || replays[0].actor != "bob" || replays[1].actor != "alice" || replays[2].actor != "root" ||
		replays[0].detail["username"] != "alice" || replays[0].detail["device"] != "edge-demo-01" {
		t.Fatalf("replay audit %+v", replays)
	}

	// The list says who may replay what.
	if list := e.expect(http.StatusOK, "GET", "/api/v1/terminal/sessions", ``, carol); list["total"] != float64(0) || len(list["items"].([]any)) != 0 {
		t.Fatalf("carol sees %v", list)
	}
	list := e.expect(http.StatusOK, "GET", "/api/v1/terminal/sessions", ``, root)
	if list["total"] != float64(1) {
		t.Fatalf("admin sees %v", list)
	}
	// The approver is known by id: a rename keeps the right, a new account with the old name has none.
	if _, err := testPool.Exec(context.Background(), `UPDATE users SET username = 'bobby' WHERE username = 'bob'`); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, "GET", path, ``, bob)
	e.expect(http.StatusNotFound, "GET", path, ``, e.login("bob", "operator"))
	list = e.expect(http.StatusOK, "GET", "/api/v1/terminal/sessions", ``, bob)
	if list["items"].([]any)[0].(map[string]any)["can_replay"] != true {
		t.Fatalf("list %v", list)
	}
	e.expect(http.StatusOK, "GET", "/api/v1/terminal/sessions?status=active", ``, bob)
	e.expect(http.StatusBadRequest, "GET", "/api/v1/terminal/sessions?status=other", ``, bob)

	// Within the retention period nothing is purged; after it the recording is gone, the session stays.
	if err := e.m.purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(e.recordingLines(s.ID)) == 0 {
		t.Fatal("purged too early")
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE terminal_sessions SET ended_at = now() - interval '91 days'`); err != nil {
		t.Fatal(err)
	}
	if err := e.m.purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(e.recordingLines(s.ID)) != 0 {
		t.Fatal("chunks were not deleted")
	}
	if got := e.session(s.ID); got.RecordingPurgedAt == nil || got.Status != statusEnded {
		t.Fatalf("session %+v", got)
	}
	purges := e.audit("terminal.recording.purge")
	if len(purges) != 1 || purges[0].actor != "system" || purges[0].target != fmt.Sprintf("terminal_session:%d", s.ID) {
		t.Fatalf("purge audit %+v", purges)
	}
	if got := e.expect(http.StatusGone, "GET", path, ``, bob); got["code"] != "terminal.recording_purged" {
		t.Fatalf("%v", got)
	}
	if err := e.m.purge(context.Background()); err != nil || len(e.audit("terminal.recording.purge")) != 1 {
		t.Fatalf("purge again: %v", err)
	}
	detail := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d", s.ID), ``, bob)
	if detail["can_replay"] != false {
		t.Fatalf("detail %v", detail)
	}
}

func TestRecordingLimitEndsTheSession(t *testing.T) {
	e := newEnv(t, Options{RecordingMaxBytes: 10})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	conn := e.connect(alice, e.approved(alice, bob))
	ready := readText(t, conn)
	stream := e.devs.stream(t)
	stream.feed("12345")
	if typ, data := readFrame(t, conn); typ != websocket.MessageBinary || string(data) != "12345" {
		t.Fatalf("output %v %q", typ, data)
	}
	stream.feed("678901234") // takes it past 10 bytes: not recorded, not shown
	if end := expectEnd(t, conn); end["reason"] != "recording_limit" {
		t.Fatalf("end %v", end)
	}
	s := e.waitEnded(int64(ready["session_id"].(float64)))
	if s.EndedBy != "system" || s.RecordingBytes != 5 {
		t.Fatalf("ended %+v", s)
	}
	if shown := shownOutput(t, e.recordingLines(s.ID)); shown != "12345" {
		t.Fatalf("shown %q", shown)
	}
}

func TestStopEndsSessions(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	conn := e.connect(alice, e.approved(alice, bob))
	ready := readText(t, conn)
	stream := e.devs.stream(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		e.m.Stop(ctx)
		close(stopped)
	}()
	if end := expectEnd(t, conn); end["reason"] != "server_stopped" {
		t.Fatalf("end %v", end)
	}
	drain(conn) // answers the close handshake, which Stop waits for
	<-stopped
	s := e.session(int64(ready["session_id"].(float64)))
	if s.Status != statusEnded || s.EndReason != "server_stopped" || s.EndedBy != "system" || !stream.isClosed() {
		t.Fatalf("ended %+v", s)
	}
	// A stopped module takes no new session, and does not spend the approval.
	id := e.approved(alice, bob)
	conn2, _, err := e.dial(alice, id, e.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.CloseNow()
	if end := expectEnd(t, conn2); end["reason"] != "server_stopped" {
		t.Fatalf("end %v", end)
	}
	if status := e.requestStatus(id); status != "approved" {
		t.Fatalf("status %s", status)
	}
}

func TestInterruptedSessions(t *testing.T) {
	e := newEnv(t, Options{})
	root := e.login("root", "admin")
	ctx := context.Background()
	insert := func(requestID int64) int64 {
		var id int64
		if err := testPool.QueryRow(ctx, `INSERT INTO terminal_sessions (request_id, device_id, device_name, username, user_id, cols, rows, max_seconds, status)
			VALUES ($1, 3, 'edge-demo-01', 'alice', 1, 80, 24, 300, 'active') RETURNING id`, requestID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	left, orphan := insert(101), insert(102)

	// An administrator can end a session no goroutine owns (a previous process left it).
	got := e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/terminal/sessions/%d/terminate", orphan), ``, root)
	if got["status"] != "ended" || got["end_reason"] != "terminated" || got["ended_by"] != "root" {
		t.Fatalf("terminated %v", got)
	}
	if rows := e.audit("terminal.terminate"); len(rows) != 1 || rows[0].actor != "root" {
		t.Fatalf("audit %+v", rows)
	}

	if err := e.m.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	if s := e.session(left); s.Status != statusEnded || s.EndReason != "server_stopped" || s.EndedBy != "system" {
		t.Fatalf("left %+v", s)
	}
	if s := e.session(orphan); s.EndReason != "terminated" {
		t.Fatalf("orphan %+v", s)
	}
	if rows := e.audit("terminal.end"); len(rows) != 1 || rows[0].actor != "system" || rows[0].detail["reason"] != "server_stopped" {
		t.Fatalf("audit %+v", rows)
	}
}
