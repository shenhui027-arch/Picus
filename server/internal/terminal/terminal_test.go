package terminal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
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
	"picus/internal/changes"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/store"
)

var (
	testPool *pgxpool.Pool
	testBase string // the server's URL, without a database
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	flushEvery, checkEvery = 50*time.Millisecond, 50*time.Millisecond
	testBase = os.Getenv("PICUS_TEST_DATABASE_URL")
	if testBase == "" {
		return m.Run() // tests skip themselves
	}
	ctx := context.Background()
	dbURL, err := freshDatabase(ctx, "picus_test_terminal")
	if err != nil {
		panic(err)
	}
	testPool, err = store.Open(ctx, dbURL)
	if err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

// freshDatabase creates an empty database and returns its URL.
func freshDatabase(ctx context.Context, name string) (string, error) {
	admin, err := pgxpool.New(ctx, testBase)
	if err != nil {
		return "", err
	}
	defer admin.Close()
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			return "", err
		}
	}
	parsed, err := url.Parse(testBase)
	if err != nil {
		return "", err
	}
	parsed.Path = "/" + name
	return parsed.String(), nil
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

// memFile is a file stream in memory. A download sends content in chunks and ends "done" with
// the content's size and SHA-256 (or a wrong one); with hold it stops after the first chunk until
// it is closed. An upload keeps what it is sent; with hold it takes nothing.
type memFile struct {
	open   edgeproto.FileOpen
	closed chan struct{}
	once   sync.Once

	mu      sync.Mutex
	chunks  [][]byte
	sent    int
	total   int64
	sum     string
	hold    bool
	written bytes.Buffer
	// finishGate, when set, holds Finish (signalling finishing) until it is closed or ctx ends.
	finishGate chan struct{}
	finishing  chan struct{}
	finishErr  error // what Finish answers instead of "done"
}

func (f *memFile) Read(ctx context.Context) ([]byte, error) {
	for {
		f.mu.Lock()
		switch {
		case f.isClosed():
			f.mu.Unlock()
			return nil, &devices.FileClosed{Reason: edgeproto.FileReasonCancelled}
		case len(f.chunks) > 0 && (!f.hold || f.sent == 0):
			data := f.chunks[0]
			f.chunks = f.chunks[1:]
			f.sent++
			f.mu.Unlock()
			return data, nil
		case len(f.chunks) == 0 && !f.hold:
			f.mu.Unlock()
			return nil, &devices.FileClosed{Reason: edgeproto.FileReasonDone, Bytes: f.total, SHA256: f.sum}
		}
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.closed:
		}
	}
}

// Ack fails like the real stream does once the Edge has sent everything and closed: the bytes already
// queued are still to be read, so an acknowledgement that finds the stream over must not end a transfer.
func (f *memFile) Ack(context.Context, int) error {
	return &devices.FileClosed{Reason: edgeproto.FileReasonDone}
}

func (f *memFile) Write(ctx context.Context, data []byte) error {
	f.mu.Lock()
	hold := f.hold
	f.mu.Unlock()
	if hold {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.closed:
			return &devices.FileClosed{Reason: edgeproto.FileReasonCancelled}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written.Write(data)
	return nil
}

func (f *memFile) Finish(ctx context.Context) (devices.FileClosed, error) {
	if f.finishGate != nil { // the Edge takes its time to put the file in place
		select {
		case f.finishing <- struct{}{}:
		default:
		}
		select {
		case <-f.finishGate:
		case <-ctx.Done():
			return devices.FileClosed{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finishErr != nil {
		return devices.FileClosed{}, f.finishErr
	}
	sum := sha256.Sum256(f.written.Bytes())
	digest := hex.EncodeToString(sum[:])
	if f.sum != "" {
		digest = f.sum
	}
	return devices.FileClosed{Reason: edgeproto.FileReasonDone, Bytes: int64(f.written.Len()), SHA256: digest}, nil
}

func (f *memFile) Close() { f.once.Do(func() { close(f.closed) }) }

func (f *memFile) isClosed() bool {
	select {
	case <-f.closed:
		return true
	default:
		return false
	}
}

func (f *memFile) received() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return bytes.Clone(f.written.Bytes())
}

// fakeDevices has one device, 3, unless it was removed.
type fakeDevices struct {
	mu      sync.Mutex
	scope   *edgeproto.TerminalScope
	online  bool
	removed bool
	openErr error
	streams []*memStream
	opens   []edgeproto.TermOpen
	// rootShells: the Edge answers a root grant with a root shell; otherwise it opens an
	// ordinary one, as an Edge that does not know the grant would.
	rootShells bool
	// calls counts every OpenTerminal; with gate set each waits for it (or, unless ignoreCtx, for
	// its context) before answering.
	calls     int
	gate      chan struct{}
	ignoreCtx bool

	fileErr error
	content []byte // what a download sends
	badSum  bool   // the Edge reports a SHA-256 of other bytes
	hold    bool
	listing []edgeproto.FileEntry
	files   []*memFile

	finishGate chan struct{}
	finishing  chan struct{}
	finishErr  error
	// onDevices runs once, at the next Devices: between a file request's checks and its place.
	onDevices func()
}

func (f *fakeDevices) Devices(context.Context) ([]devices.Device, error) {
	f.mu.Lock()
	hook := f.onDevices
	f.onDevices = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.removed {
		return nil, nil
	}
	status := "offline"
	if f.online {
		status = "online"
	}
	var scope *edgeproto.TerminalScope
	if f.scope != nil {
		copied := *f.scope
		scope = &copied
	}
	return []devices.Device{{ID: 3, Name: "edge-demo-01", Status: status, Facts: edgeproto.HostFacts{Terminal: scope}}}, nil
}

func (f *fakeDevices) set(change func(f *fakeDevices)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeDevices) setOnline(v bool) { f.set(func(f *fakeDevices) { f.online = v }) }
func (f *fakeDevices) setScope(v *edgeproto.TerminalScope) {
	f.set(func(f *fakeDevices) { f.scope = v })
}
func (f *fakeDevices) setOpenErr(err error) { f.set(func(f *fakeDevices) { f.openErr = err }) }

func (f *fakeDevices) Call(context.Context, int64, string, any) (json.RawMessage, error) {
	return nil, errors.New("unexpected call")
}

func (f *fakeDevices) OpenTerminal(ctx context.Context, deviceID int64, open edgeproto.TermOpen) (devices.TerminalStream, edgeproto.TermOpened, error) {
	f.mu.Lock()
	f.calls++
	gate, ignoreCtx := f.gate, f.ignoreCtx
	f.mu.Unlock()
	if gate != nil { // the Edge takes its time
		if ignoreCtx {
			<-gate
		} else {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, edgeproto.TermOpened{}, ctx.Err()
			}
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return nil, edgeproto.TermOpened{}, f.openErr
	}
	if deviceID != 3 || open.Window == "" || open.RemainingSeconds <= 0 || open.Cols != 100 || open.Rows != 30 || open.User != "ops" || open.Shell != "/bin/bash" {
		return nil, edgeproto.TermOpened{}, fmt.Errorf("unexpected open %d %+v", deviceID, open)
	}
	s := newMemStream()
	f.streams = append(f.streams, s)
	f.opens = append(f.opens, open)
	if open.Root != nil && f.rootShells {
		return s, edgeproto.TermOpened{User: "root", Shell: "/bin/bash", Root: true}, nil
	}
	if open.CaptureNonce != "" {
		return s, edgeproto.TermOpened{User: "ops", Shell: "/bin/bash", Capture: "bash"}, nil
	}
	return s, edgeproto.TermOpened{User: "ops", Shell: "/bin/bash"}, nil
}

func (f *fakeDevices) OpenFile(_ context.Context, deviceID int64, open edgeproto.FileOpen) (devices.FileStream, edgeproto.FileOpened, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fileErr != nil {
		return nil, edgeproto.FileOpened{}, f.fileErr
	}
	if deviceID != 3 || open.Window == "" || open.RemainingSeconds <= 0 || open.User != "ops" || open.Shell != "/bin/bash" {
		return nil, edgeproto.FileOpened{}, fmt.Errorf("unexpected open %d %+v", deviceID, open)
	}
	file := &memFile{open: open, closed: make(chan struct{}), hold: f.hold, finishGate: f.finishGate, finishing: f.finishing, finishErr: f.finishErr}
	opened := edgeproto.FileOpened{Path: open.Path, PathRaw: open.PathRaw}
	switch open.Op {
	case edgeproto.FileOpDownload:
		for rest := f.content; len(rest) > 0; {
			n := min(len(rest), edgeproto.FileMaxChunk)
			file.chunks, rest = append(file.chunks, rest[:n]), rest[n:]
		}
		sum := sha256.Sum256(f.content)
		if f.badSum {
			sum = sha256.Sum256([]byte("other"))
		}
		file.total, file.sum, opened.Size = int64(len(f.content)), hex.EncodeToString(sum[:]), int64(len(f.content))
	case edgeproto.FileOpUpload:
		if f.badSum {
			file.sum = strings.Repeat("0", 64)
		}
	case edgeproto.FileOpList:
		var lines []byte
		for _, entry := range f.listing {
			line, _ := json.Marshal(entry)
			lines = append(append(lines, line...), '\n')
		}
		file.chunks = [][]byte{lines}
		if open.Path == "" {
			opened.Path = "/home/ops"
		}
	}
	f.files = append(f.files, file)
	return file, opened, nil
}

func (f *fakeDevices) lastFile(t *testing.T) *memFile {
	t.Helper()
	var file *memFile
	eventually(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.files) > 0 {
			file = f.files[len(f.files)-1]
		}
		return file != nil
	})
	return file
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
	t       *testing.T
	m       *Module
	devs    *fakeDevices
	srv     *httptest.Server
	cookies map[string]string // by username
}

// withoutWatcher keeps the module of the next newEnv from voiding windows on its own, for tests
// that change the device while they look at something else.
func withoutWatcher(t *testing.T) {
	saved := checkEvery
	checkEvery = time.Hour
	t.Cleanup(func() { checkEvery = saved })
}

var fullScope = edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash", Upload: true, Download: true,
	MaxFileBytes: 1 << 20, MaxWindowBytes: 4 << 20}

func newEnv(t *testing.T, opts Options) *env {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(),
		`TRUNCATE terminal_sessions, terminal_windows, terminal_transfers, action_requests, jobs, audit_log, sessions, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scope := fullScope
	devs := &fakeDevices{online: true, scope: &scope}
	queue := jobs.New(testPool, log)
	acts := actions.New(testPool, queue, devs, noIncidents{}, log)
	authService := auth.NewService(testPool)
	changeModule := changes.New(testPool, changes.Options{})
	m := New(testPool, queue, acts, devs, authService, opts, log, changeModule)
	srv := httptest.NewServer(httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, testPool.Ping, acts, m, changeModule))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		m.Stop(ctx)
	})
	return &env{t: t, m: m, devs: devs, srv: srv, cookies: map[string]string{}}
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
	e.cookies[username] = header.Get("Set-Cookie")
	return e.cookies[username]
}

// send makes a request as a page of this server would, with extra headers on top.
func (e *env) send(method, path string, body io.Reader, cookie string, header map[string]string) *http.Response {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", e.srv.URL)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for k, v := range header {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *env) do(method, path, body, cookie string) (int, map[string]any, http.Header) {
	e.t.Helper()
	resp := e.send(method, path, strings.NewReader(body), cookie, nil)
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
	id := e.requested(requester, `"upload":true,"download":true`)
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, approver)
	return id
}

// requested files a terminal request of 30 minutes; extra are more fields of the body.
func (e *env) requested(requester, extra string) int64 {
	e.t.Helper()
	body := `{"device_id":3,"reason":"排查磁盘","minutes":30}`
	if extra != "" {
		body = strings.TrimSuffix(body, "}") + "," + extra + "}"
	}
	created := e.expect(http.StatusCreated, "POST", "/api/v1/terminal/requests", body, requester)
	if created["action"] != "terminal.open" || created["status"] != "pending" {
		e.t.Fatalf("request %v", created)
	}
	return int64(created["id"].(float64))
}

func (e *env) requestStatus(id int64) (status, code string) {
	e.t.Helper()
	if err := testPool.QueryRow(context.Background(), `SELECT status, error_code FROM action_requests WHERE id = $1`, id).Scan(&status, &code); err != nil {
		e.t.Fatal(err)
	}
	return status, code
}

func (e *env) window(id int64) Window {
	e.t.Helper()
	w, err := getWindow(context.Background(), testPool, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return w
}

// dial opens a terminal WebSocket of a window, as a page of this server unless origin says otherwise.
func (e *env) dial(cookie string, id int64, origin string) (*websocket.Conn, *http.Response, error) {
	header := http.Header{"Cookie": {cookie}}
	if origin != "" {
		header.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+fmt.Sprintf("/api/v1/terminal/windows/%d/connect?cols=100&rows=30", id),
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

// open connects and waits for the shell; it returns the connection and the session id.
func (e *env) open(cookie string, id int64) (*websocket.Conn, int64) {
	e.t.Helper()
	conn := e.connect(cookie, id)
	ready := readText(e.t, conn)
	if ready["type"] != "ready" {
		e.t.Fatalf("want ready, got %v", ready)
	}
	return conn, int64(ready["session_id"].(float64))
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

func (e *env) expectRefused(cookie string, id int64, reason, detail string) {
	e.t.Helper()
	conn := e.connect(cookie, id)
	if end := expectEnd(e.t, conn); end["reason"] != reason || end["detail"] != detail {
		e.t.Fatalf("want %s/%s, got %v", reason, detail, end)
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

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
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

// ranSession runs one session in window id: the shell prints output and the browser disconnects.
func (e *env) ranSession(cookie string, id int64, output string) Session {
	e.t.Helper()
	conn, sessionID := e.open(cookie, id)
	e.devs.stream(e.t).feed(output)
	if typ, data := readFrame(e.t, conn); typ != websocket.MessageBinary || string(data) != output {
		e.t.Fatalf("output frame %v %q", typ, data)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	return e.waitEnded(sessionID)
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
		{"a length not offered", alice, `{"device_id":3,"reason":"x","minutes":45}`, "actions.minutes_invalid", on, http.StatusBadRequest},
		{"too long", alice, `{"device_id":3,"reason":"x","minutes":960}`, "actions.minutes_invalid", on, http.StatusBadRequest},
		{"upload not allowed", alice, `{"device_id":3,"reason":"x","upload":true}`, "terminal.transfer_not_enabled", on, http.StatusBadRequest},
		{"download not allowed", alice, `{"device_id":3,"reason":"x","download":true}`, "terminal.transfer_not_enabled", on, http.StatusBadRequest},
		// The recording is the approver's choice; the request has no say in it.
		{"asks not to be recorded", alice, `{"device_id":3,"reason":"x","record":false}`, "request.invalid_json", on, http.StatusBadRequest},
		{"closed by its owner", alice, ok, "terminal.not_enabled_on_device", &edgeproto.TerminalScope{}, http.StatusBadRequest},
		{"an Edge without terminals", alice, ok, "terminal.not_enabled_on_device", nil, http.StatusBadRequest},
		{"no pty on that machine", alice, ok, "terminal.unavailable_on_device", &edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash", Unavailable: "打不开伪终端"}, http.StatusBadRequest},
	} {
		e.devs.setScope(c.scope)
		got := e.expect(c.status, "POST", "/api/v1/terminal/requests", c.body, c.cookie)
		if got["code"] != c.code {
			t.Fatalf("%s: %v", c.name, got)
		}
		if c.code == "actions.minutes_invalid" {
			params, _ := got["params"].(map[string]any)
			if params["choices"] != "30/60/120/240/480" || params["param"] != "minutes" {
				t.Fatalf("%s: %v", c.name, got)
			}
		}
	}
	// Another site cannot file one with the user's cookie.
	resp := e.send("POST", "/api/v1/terminal/requests", strings.NewReader(ok), alice, map[string]string{"Origin": "http://evil.example"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site request: %d", resp.StatusCode)
	}

	// The request records who the shell would be, for the approver to see and for the window to check.
	e.devs.setScope(&edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/bash", Privileged: true, Download: true})
	id := e.requested(alice, `"download":true`)
	var params map[string]string
	if err := testPool.QueryRow(context.Background(), `SELECT params FROM action_requests WHERE id = $1`, id).Scan(&params); err != nil ||
		params["user"] != "ops" || params["shell"] != "/bin/bash" || params["privileged"] != "true" || params["minutes"] != "30" ||
		params["download"] != "true" || params["upload"] != "" {
		t.Fatalf("params %v %v", params, err)
	}
	// The same gate as any request, and no execution job: the platform does not run a terminal.
	if got := e.expect(http.StatusForbidden, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, alice); got["code"] != "actions.self_approval" {
		t.Fatalf("%v", got)
	}
	if e.count(`SELECT count(*) FROM terminal_windows`) != 0 {
		t.Fatal("a window before the approval")
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, bob)
	if n := e.count(`SELECT count(*) FROM jobs WHERE kind = 'action_execute'`); n != 0 {
		t.Fatalf("execute jobs %d", n)
	}
}

func TestRequestNoApproverMatchesDetail(t *testing.T) {
	e := newEnv(t, Options{})
	solo := e.login("solo", "admin")
	check := func(noApprover bool) {
		t.Helper()
		created := e.expect(http.StatusCreated, "POST", "/api/v1/terminal/requests", `{"device_id":3,"reason":"排查磁盘"}`, solo)
		if created["no_approver"] != noApprover || created["can_decide"] != false || created["can_cancel"] != true || created["can_open"] != false {
			t.Fatalf("created with no_approver=%t: %v", noApprover, created)
		}
		id := int64(created["id"].(float64))
		detail := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/approvals/%d", id), "", solo)
		for _, field := range []string{"no_approver", "can_decide", "can_cancel", "can_open"} {
			if detail[field] != created[field] {
				t.Errorf("%s: created %v, detail %v", field, created[field], detail[field])
			}
		}
	}
	check(true)
	e.login("bob", "operator")
	check(false)
}

func TestApprovalStartsTheWindow(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	carol := e.login("carol", "operator")
	root := e.login("root", "admin")
	before := time.Now()
	id := e.approved(alice, bob)

	w := e.window(id)
	if !w.active() || w.UserID != e.userID("alice") || w.ApprovedBy != "bob" || w.LoginUser != "ops" || !w.Upload || !w.Download || !w.Recorded {
		t.Fatalf("window %+v", w)
	}
	if length := w.ExpiresAt.Sub(w.StartsAt); length != 30*time.Minute || w.StartsAt.Before(before.Add(-time.Second)) {
		t.Fatalf("window from %v for %v", w.StartsAt, length)
	}
	path := fmt.Sprintf("/api/v1/terminal/windows/%d", id)
	got := e.expect(http.StatusOK, "GET", path, ``, alice)
	if got["status"] != "active" || got["can_use"] != true || got["can_end"] != true || got["max_file_bytes"] != float64(1<<20) ||
		got["recorded"] != true || got["sessions"] == nil || got["transfers"] == nil {
		t.Fatalf("requester's view %v", got)
	}
	if got := e.expect(http.StatusOK, "GET", path, ``, bob); got["can_use"] != false || got["can_end"] != true {
		t.Fatalf("approver's view %v", got)
	}
	if got := e.expect(http.StatusOK, "GET", path, ``, root); got["can_use"] != false || got["can_end"] != true {
		t.Fatalf("administrator's view %v", got)
	}
	for who, total := range map[string]float64{alice: 1, bob: 1, root: 1, carol: 0} {
		if list := e.expect(http.StatusOK, "GET", "/api/v1/terminal/windows?status=active", ``, who); list["total"] != total {
			t.Fatalf("list %v", list)
		}
	}
	if list := e.expect(http.StatusOK, "GET", "/api/v1/terminal/windows?status=ended", ``, alice); list["total"] != float64(0) {
		t.Fatalf("ended %v", list)
	}
	e.expect(http.StatusBadRequest, "GET", "/api/v1/terminal/windows?status=other", ``, alice)

	// Whoever has nothing to do with it cannot tell it exists.
	for _, p := range []string{"", "/files", "/download?path=/etc/hosts"} {
		if got := e.expect(http.StatusNotFound, "GET", path+p, ``, carol); got["code"] != "terminal.not_found" {
			t.Fatalf("%s: %v", p, got)
		}
	}
	e.expect(http.StatusNotFound, "POST", path+"/upload?path=/tmp/x", ``, carol)
	e.expect(http.StatusNotFound, "POST", path+"/end", ``, carol)
	e.expect(http.StatusNotFound, "GET", "/api/v1/terminal/windows/999", ``, root)
	e.expectRefused(carol, id, "not_found", "")
	e.expectRefused(carol, 999, "not_found", "")
	// Nobody but the requester uses it, not the approver nor an administrator.
	e.expectRefused(bob, id, "terminal_not_requester", "")
	e.expectRefused(root, id, "terminal_not_requester", "")
	// Its approver may take it back, as an administrator may.
	if got := e.expect(http.StatusOK, "POST", path+"/end", ``, bob); got["end_reason"] != windowTerminated || got["ended_by"] != "bob" {
		t.Fatalf("approver ends: %v", got)
	}
	// The sessions list is gone: sessions are read through their window.
	e.expect(http.StatusNotFound, "GET", "/api/v1/terminal/sessions", ``, root)
}

func TestConnectRefusals(t *testing.T) {
	withoutWatcher(t) // the refusals themselves are under test
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)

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

	// Refusals of the device or the Edge leave the window as it was, and are traced.
	failures := []struct {
		setup          func()
		reason, detail string
	}{
		{func() { e.devs.setOnline(false) }, "device_offline", ""},
		{func() { e.devs.setOpenErr(&devices.TerminalClosed{Reason: edgeproto.TermReasonDisabled}) }, "edge_refused", "terminal_disabled"},
		{func() { e.devs.setOpenErr(&devices.TerminalClosed{Reason: edgeproto.TermReasonSpawnFailed}) }, "edge_refused", "spawn_failed"},
		{func() { e.devs.setOpenErr(&devices.TerminalClosed{Reason: edgeproto.TermReasonWindowFull}) }, "window_full", ""},
		{func() { e.devs.setOpenErr(&devices.TerminalClosed{Reason: edgeproto.TermReasonTooMany}) }, "too_many_sessions", ""},
		{func() { e.devs.setOpenErr(devices.ErrNotConnected) }, "device_offline", ""},
	}
	for _, c := range failures {
		e.devs.setOnline(true)
		e.devs.setOpenErr(nil)
		c.setup()
		e.expectRefused(alice, id, c.reason, c.detail)
	}
	e.devs.setOnline(true)
	e.devs.setOpenErr(nil)
	if status, _ := e.requestStatus(id); status != "approved" || !e.window(id).active() {
		t.Fatalf("after refusals: request %s, window %+v", status, e.window(id))
	}
	// Each attempt that reached the Edge had its row; a refusal ended it and freed the place.
	sessions, _ := windowSessions(context.Background(), testPool, id)
	if len(sessions) != len(failures)-1 {
		t.Fatalf("%d rows", len(sessions))
	}
	for i, s := range sessions {
		if s.Status != statusEnded || s.EndReason != failures[i+1].reason || s.EndDetail != failures[i+1].detail || s.EndedBy != "system" {
			t.Fatalf("row %+v", s)
		}
	}
	traces := e.audit("terminal.open_failed")
	if len(traces) != len(failures) || traces[0].actor != "alice" || traces[0].target != fmt.Sprintf("terminal_window:%d", id) || traces[0].detail["reason"] != "device_offline" ||
		traces[1].detail["session_id"] != float64(sessions[0].ID) || len(e.audit("terminal.end")) != 0 {
		t.Fatalf("traces %+v", traces)
	}
	// After all that the window still opens.
	conn, _ := e.open(alice, id)
	_ = conn.Close(websocket.StatusNormalClosure, "")

	// A machine reconfigured since the approval needs a new one: the server's check and the Edge's
	// both end the window.
	for name, change := range map[string]func(){
		"another shell": func() {
			e.devs.setScope(&edgeproto.TerminalScope{Enabled: true, User: "ops", Shell: "/bin/zsh", Upload: true, Download: true})
		},
		"the Edge says so": func() { e.devs.setOpenErr(&devices.TerminalClosed{Reason: edgeproto.TermReasonScopeChanged}) },
	} {
		scope := fullScope
		e.devs.setScope(&scope)
		e.devs.setOpenErr(nil)
		id := e.approved(alice, bob)
		change()
		e.expectRefused(alice, id, "scope_changed", "")
		if w := e.window(id); w.active() || w.EndReason != windowScopeChanged || w.EndedBy != "system" {
			t.Fatalf("%s: window %+v", name, w)
		}
		if status, code := e.requestStatus(id); status != "cancelled" || code != windowScopeChanged {
			t.Fatalf("%s: request %s %s", name, status, code)
		}
		e.devs.setOpenErr(nil)
		e.expectRefused(alice, id, "window_not_active", "")
	}
	// A request nobody approved has no window.
	e.expectRefused(alice, e.requested(alice, ""), "not_found", "")
}

func TestSessionKeepsOutputAndNeverInput(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	conn := e.connect(alice, id)

	ready := readText(t, conn)
	win, _ := ready["window"].(map[string]any)
	if ready["type"] != "ready" || win["login_user"] != "ops" || win["shell"] != "/bin/bash" || win["device_name"] != "edge-demo-01" ||
		win["id"] != float64(id) || win["active_sessions"] != float64(1) || win["can_use"] != true || ready["idle_timeout_seconds"] != float64(600) {
		t.Fatalf("ready %v", ready)
	}
	sessionID := int64(ready["session_id"].(float64))
	stream := e.devs.stream(t)
	if open := e.devs.opens[0]; open.Window != fmt.Sprint(id) || open.RemainingSeconds < 29*60 || open.RemainingSeconds > 30*60 {
		t.Fatalf("open %+v", open)
	}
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

	// While it runs: not replayable, active in its window, not endable by an operator.
	e.expect(http.StatusConflict, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d/recording", sessionID), ``, alice)
	got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d", sessionID), ``, alice)
	if got["status"] != "active" || got["can_replay"] != false || got["can_terminate"] != false || got["username"] != "alice" ||
		got["approved_by"] != "bob" || got["login_user"] != "ops" || got["window_id"] != float64(id) || got["recorded"] != true {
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
	// Closing the browser connection leaves the window open.
	if status, _ := e.requestStatus(id); status != "approved" || !e.window(id).active() {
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
		opened[0].detail["approved_by"] != "bob" || opened[0].detail["device"] != "edge-demo-01" || opened[0].detail["window_id"] != float64(id) {
		t.Fatalf("open audit %+v", opened)
	}
	if len(ended) != 1 || ended[0].actor != "alice" || ended[0].detail["reason"] != reasonClientClosed || ended[0].detail["window_id"] != float64(id) {
		t.Fatalf("end audit %+v", ended)
	}

	// The requester can open another terminal in the same window.
	conn2, second := e.open(alice, id)
	_ = conn2.Close(websocket.StatusNormalClosure, "")
	if s := e.waitEnded(second); s.EndReason != reasonClientClosed || s.EndedBy != "alice" {
		t.Fatalf("second %+v", s)
	}
	detail := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", id), ``, alice)
	if detail["status"] != statusActive || detail["session_count"] != float64(2) ||
		len(detail["sessions"].([]any)) != 2 || detail["active_sessions"] != float64(0) {
		t.Fatalf("window detail %v", detail)
	}
}

func TestShellExitEndsEmptyWindow(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	conn, sid := e.open(alice, id)
	stream := e.devs.stream(t)
	const output = "before exit\r\n"
	stream.feed(output)
	code := 3
	stream.end(&devices.TerminalClosed{Reason: edgeproto.TermReasonExit, ExitCode: &code})
	if end := expectEnd(t, conn); end["reason"] != reasonExit || end["detail"] != "3" {
		t.Fatalf("end %v", end)
	}

	// The window is already ended when the browser receives the end frame.
	detail := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", id), ``, alice)
	if detail["status"] != statusEnded || detail["end_reason"] != windowEndedByUser || detail["ended_by"] != "alice" {
		t.Fatalf("window detail %v", detail)
	}
	if s := e.waitEnded(sid); s.EndReason != reasonExit || s.EndDetail != "3" || s.EndedBy != "alice" {
		t.Fatalf("session %+v", s)
	}
	if status, code := e.requestStatus(id); status != "cancelled" || code != windowEndedByUser {
		t.Fatalf("request %s %s", status, code)
	}
	if audit := e.audit("terminal.window.end"); len(audit) != 1 || audit[0].actor != "alice" ||
		audit[0].target != windowTarget(id) || audit[0].detail["reason"] != windowEndedByUser {
		t.Fatalf("window end audit %+v", audit)
	}
	if shown := shownOutput(t, e.recordingLines(sid)); shown != output {
		t.Fatalf("recorded output %q", shown)
	}
	e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d/recording", sid), ``, alice)
}

func TestLastShellExitEndsWindow(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	first, firstID := e.open(alice, id)
	firstStream := e.devs.stream(t)
	second, secondID := e.open(alice, id)
	secondStream := e.devs.stream(t)
	code := 0

	firstStream.end(&devices.TerminalClosed{Reason: edgeproto.TermReasonExit, ExitCode: &code})
	if end := expectEnd(t, first); end["reason"] != reasonExit {
		t.Fatalf("first end %v", end)
	}
	if s := e.waitEnded(firstID); s.EndReason != reasonExit {
		t.Fatalf("first session %+v", s)
	}
	if w := e.window(id); !w.active() || w.ActiveSessions != 1 {
		t.Fatalf("window after first exit %+v", w)
	}
	if s := e.session(secondID); s.Status != statusActive {
		t.Fatalf("second session %+v", s)
	}

	secondStream.end(&devices.TerminalClosed{Reason: edgeproto.TermReasonExit, ExitCode: &code})
	if end := expectEnd(t, second); end["reason"] != reasonExit {
		t.Fatalf("second end %v", end)
	}
	if w := e.window(id); w.Status != statusEnded || w.EndReason != windowEndedByUser || w.EndedBy != "alice" {
		t.Fatalf("window after last exit %+v", w)
	}
	if s := e.waitEnded(secondID); s.EndReason != reasonExit {
		t.Fatalf("second session %+v", s)
	}
}

func TestSeveralSessionsInAWindow(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	conns := map[int64]*websocket.Conn{}
	var ids []int64
	for range edgeproto.TermMaxPerWindow {
		conn, sid := e.open(alice, id)
		conns[sid] = conn
		ids = append(ids, sid)
	}
	e.expectRefused(alice, id, "window_full", "")
	// Closing one leaves the others running, and makes room.
	_ = conns[ids[0]].Close(websocket.StatusNormalClosure, "")
	e.waitEnded(ids[0])
	for _, sid := range ids[1:] {
		if e.session(sid).Status != statusActive {
			t.Fatalf("session %d ended with another", sid)
		}
	}
	e.open(alice, id)
	if e.devs.running() != edgeproto.TermMaxPerWindow {
		t.Fatalf("%d shells run", e.devs.running())
	}
	// The device takes TermMaxSessions in all, over its windows.
	other := e.approved(alice, bob)
	for range edgeproto.TermMaxSessions - edgeproto.TermMaxPerWindow {
		e.open(alice, other)
	}
	e.expectRefused(alice, other, "too_many_sessions", "")
}

func TestIdleTimeoutEndsOnlyItsSession(t *testing.T) {
	e := newEnv(t, Options{IdleTimeout: 300 * time.Millisecond})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	idle, idleID := e.open(alice, id)
	busy, busyID := e.open(alice, id)
	stream := e.devs.stream(t)
	// Output does not count as activity; only keystrokes do.
	stream.feed("tick\r\n")
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
				_ = busy.Write(context.Background(), websocket.MessageBinary, []byte("x"))
			}
		}
	}()
	if end := expectEnd(t, idle); end["reason"] != "idle_timeout" {
		t.Fatalf("end %v", end)
	}
	close(done)
	if s := e.waitEnded(idleID); s.EndReason != "idle_timeout" || s.EndedBy != "system" {
		t.Fatalf("ended %+v", s)
	}
	if e.session(busyID).Status != statusActive || !e.window(id).active() {
		t.Fatal("the idle session took the other one with it")
	}
}

func TestAdministratorTerminatesOneSession(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	root := e.login("root", "admin")
	id := e.approved(alice, bob)
	conn, sessionID := e.open(alice, id)
	_, otherID := e.open(alice, id)
	path := fmt.Sprintf("/api/v1/terminal/sessions/%d/terminate", sessionID)

	e.expect(http.StatusForbidden, "POST", path, ``, bob)
	e.expect(http.StatusForbidden, "POST", path, ``, alice)
	if got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d", sessionID), ``, root); got["can_terminate"] != true {
		t.Fatalf("session %v", got)
	}
	got := e.expect(http.StatusOK, "POST", path, ``, root)
	if got["status"] != "ended" || got["end_reason"] != "terminated" || got["ended_by"] != "root" || got["can_terminate"] != false {
		t.Fatalf("terminated %v", got)
	}
	if end := expectEnd(t, conn); end["reason"] != "terminated" {
		t.Fatalf("end %v", end)
	}
	if rows := e.audit("terminal.terminate"); len(rows) != 1 || rows[0].actor != "root" || rows[0].detail["reason"] != "terminated" {
		t.Fatalf("audit %+v", rows)
	}
	if len(e.audit("terminal.end")) != 0 {
		t.Fatal("a terminated session is audited once, as terminate")
	}
	if e.session(otherID).Status != statusActive || !e.window(id).active() {
		t.Fatal("terminating one session ended more")
	}
	e.expect(http.StatusConflict, "POST", path, ``, root)
	e.expect(http.StatusNotFound, "POST", "/api/v1/terminal/sessions/9999/terminate", ``, root)
}

// A window that is voided takes its sessions and transfers with it, and closes its request.
func TestEndingAWindowEndsEverythingInIt(t *testing.T) {
	cases := []struct {
		name, reason, by string
		end              func(e *env, id int64)
	}{
		{"requester disabled", windowUserRevoked, "system", func(e *env, id int64) {
			e.exec(`UPDATE users SET disabled = TRUE WHERE username = 'alice'`)
		}},
		{"requester demoted", windowUserRevoked, "system", func(e *env, id int64) {
			e.exec(`UPDATE users SET role = 'viewer' WHERE username = 'alice'`)
		}},
		{"requester password reset", windowUserRevoked, "system", func(e *env, id int64) {
			e.exec(`UPDATE users SET must_change_password = TRUE WHERE username = 'alice'`)
		}},
		// The reset ends the window in its own transaction: the flag cleared again before the watcher
		// looks (the password changed at once) does not bring the window back.
		{"requester password reset and changed back", windowUserRevoked, "root", func(e *env, id int64) {
			ctx := context.Background()
			tx, err := testPool.Begin(ctx)
			if err != nil {
				e.t.Fatal(err)
			}
			var alice int64
			if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username = 'alice'`).Scan(&alice); err != nil {
				e.t.Fatal(err)
			}
			if err := e.m.VoidWindowsOf(ctx, tx, "root", alice, "alice"); err != nil {
				e.t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				e.t.Fatal(err)
			}
			e.exec(`UPDATE users SET must_change_password = FALSE WHERE username = 'alice'`)
		}},
		{"administrator", windowTerminated, "root", func(e *env, id int64) {
			got := e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/terminal/windows/%d/end", id), ``, e.cookies["root"])
			if got["status"] != "ended" || got["end_reason"] != windowTerminated || got["active_sessions"] != float64(0) {
				e.t.Fatalf("ended %v", got)
			}
		}},
		{"requester", windowEndedByUser, "alice", func(e *env, id int64) {
			e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/terminal/windows/%d/end", id), ``, e.cookies["alice"])
		}},
		{"shell changed", windowScopeChanged, "system", func(e *env, id int64) {
			scope := fullScope
			scope.Shell = "/bin/zsh"
			e.devs.setScope(&scope)
		}},
		{"download switched off", windowScopeChanged, "system", func(e *env, id int64) {
			scope := fullScope
			scope.Download = false
			e.devs.setScope(&scope)
		}},
		{"device removed", windowDeviceRemoved, "system", func(e *env, id int64) {
			e.devs.set(func(f *fakeDevices) { f.removed = true })
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, Options{})
			alice := e.login("alice", "operator")
			bob := e.login("bob", "operator")
			e.login("root", "admin")
			id := e.approved(alice, bob)
			conns := []*websocket.Conn{}
			for range 2 {
				conn, _ := e.open(alice, id)
				conns = append(conns, conn)
			}
			e.devs.set(func(f *fakeDevices) { f.content, f.hold = bytes.Repeat([]byte("a"), 100<<10), true })
			download := e.startDownload(alice, id, "/var/log/big.log")
			e.devs.lastFile(t)

			c.end(e, id)
			for _, conn := range conns {
				if end := expectEnd(t, conn); end["reason"] != reasonWindowEnded || end["detail"] != c.reason {
					t.Fatalf("end %v", end)
				}
			}
			if _, err := io.ReadAll(download.Body); err == nil {
				t.Fatal("the download looked complete")
			}
			download.Body.Close()
			eventually(t, func() bool { return e.count(`SELECT count(*) FROM terminal_transfers WHERE result = 'cancelled'`) == 1 })
			eventually(t, func() bool { return e.count(`SELECT count(*) FROM terminal_sessions WHERE status = 'active'`) == 0 })
			sessions, _ := windowSessions(context.Background(), testPool, id)
			for _, s := range sessions {
				if s.EndReason != reasonWindowEnded || s.EndDetail != c.reason || s.EndedBy != c.by {
					t.Fatalf("session %+v", s)
				}
			}
			if w := e.window(id); w.active() || w.EndReason != c.reason || w.EndedBy != c.by {
				t.Fatalf("window %+v", w)
			}
			if status, code := e.requestStatus(id); status != "cancelled" || code != c.reason {
				t.Fatalf("request %s %s", status, code)
			}
			if rows := e.audit("terminal.window.end"); len(rows) != 1 || rows[0].actor != c.by || rows[0].detail["reason"] != c.reason {
				t.Fatalf("audit %+v", rows)
			}
			// Over is over.
			e.expect(http.StatusConflict, "POST", fmt.Sprintf("/api/v1/terminal/windows/%d/end", id), ``, e.cookies["root"])
		})
	}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := testPool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

// When the time is up, everything in the window ends; the window is not written to.
func TestWindowExpiry(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	e.exec(`UPDATE terminal_windows SET expires_at = now() + interval '3 seconds' WHERE request_id = $1`, id)
	e.exec(`UPDATE action_requests SET execute_by = now() + interval '3 seconds' WHERE id = $1`, id)
	conn, sessionID := e.open(alice, id)
	e.devs.set(func(f *fakeDevices) { f.content, f.hold = bytes.Repeat([]byte("a"), 100<<10), true })
	download := e.startDownload(alice, id, "/var/log/big.log")

	if end := expectEnd(t, conn); end["reason"] != reasonWindowExpired {
		t.Fatalf("end %v", end)
	}
	if s := e.waitEnded(sessionID); s.EndedBy != "system" {
		t.Fatalf("session %+v", s)
	}
	if _, err := io.ReadAll(download.Body); err == nil {
		t.Fatal("the download looked complete")
	}
	download.Body.Close()
	eventually(t, func() bool { return len(e.transfers(id)) == 1 })
	if tr := e.transfers(id)[0]; tr.Result != edgeproto.FileReasonExpired {
		t.Fatalf("transfer %+v", tr)
	}
	w := e.window(id)
	if w.active() || w.EndReason != reasonExpired {
		t.Fatalf("window %+v", w)
	}
	if e.count(`SELECT count(*) FROM terminal_windows WHERE ended_at IS NOT NULL`) != 0 {
		t.Fatal("an expired window was written to")
	}
	e.expectRefused(alice, id, "window_not_active", "")
	e.expect(http.StatusConflict, "POST", fmt.Sprintf("/api/v1/terminal/windows/%d/end", id), ``, alice)
}

func TestRecordingAccessAndPurge(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	carol := e.login("carol", "operator")
	root := e.login("root", "admin")
	viewer := e.login("vic", "viewer")
	s := e.ranSession(alice, e.approved(alice, bob), "token=abc123\r\n")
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
	// A page of another site cannot read it with the user's cookie.
	resp := e.send("GET", path, nil, bob, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": ""})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site read: %d", resp.StatusCode)
	}

	// The approver, the owner and an administrator may replay; each read is audited.
	for _, who := range []string{bob, alice, root} {
		resp := e.send("GET", path, nil, who, nil)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/x-ndjson" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("replay %d %v", resp.StatusCode, resp.Header)
		}
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		var header map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &header); err != nil || header["version"] != float64(2) || header["cols"] != float64(100) ||
			header["rows"] != float64(30) || header["duration_ms"] == nil || header["started_at"] == nil {
			t.Fatalf("header %q", lines[0])
		}
		// The last line says every stored chunk was read; a replay cut short has none.
		if lines[len(lines)-1] != `{"type":"complete"}` {
			t.Fatalf("no completion line: %q", lines[len(lines)-1])
		}
		if shown := shownOutput(t, lines[1:len(lines)-1]); shown != "token=abc123\r\n" {
			t.Fatalf("shown %q", shown)
		}
	}
	replays := e.audit("terminal.replay")
	if len(replays) != 3 || replays[0].actor != "bob" || replays[1].actor != "alice" || replays[2].actor != "root" ||
		replays[0].detail["username"] != "alice" || replays[0].detail["device"] != "edge-demo-01" {
		t.Fatalf("replay audit %+v", replays)
	}
	// The approver is known by id: a rename keeps the right, a new account with the old name has none.
	e.exec(`UPDATE users SET username = 'bobby' WHERE username = 'bob'`)
	e.expect(http.StatusOK, "GET", path, ``, bob)
	e.expect(http.StatusNotFound, "GET", path, ``, e.login("bob", "operator"))

	// Within the retention period nothing is purged; after it the recording is gone, the session stays.
	if err := e.m.purge(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(e.recordingLines(s.ID)) == 0 {
		t.Fatal("purged too early")
	}
	e.exec(`UPDATE terminal_sessions SET ended_at = now() - interval '91 days'`)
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
	if detail := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d", s.ID), ``, bob); detail["can_replay"] != false {
		t.Fatalf("detail %v", detail)
	}
}

// Every window is recorded now; one approved while recording was still the approver's choice and
// turned off works as usual and keeps nothing.
func TestUnrecordedWindow(t *testing.T) {
	e := newEnv(t, Options{RecordingMaxBytes: 10})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.requested(alice, "")
	e.expect(http.StatusBadRequest, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{"record":false}`, bob)
	if got := e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, bob); got["record"] != true {
		t.Fatalf("approved %v", got)
	}
	e.exec(`UPDATE terminal_windows SET recorded = FALSE WHERE request_id = $1`, id)
	// Past the recording limit too: it applies only to what is recorded.
	s := e.ranSession(alice, id, "secret output longer than ten bytes\r\n")
	if s.EndReason != reasonClientClosed || s.RecordingBytes != 0 || s.Recorded || len(e.recordingLines(s.ID)) != 0 {
		t.Fatalf("session %+v", s)
	}
	detail := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d", s.ID), ``, bob)
	if detail["recorded"] != false || detail["can_replay"] != false {
		t.Fatalf("detail %v", detail)
	}
	if got := e.expect(http.StatusConflict, "GET", fmt.Sprintf("/api/v1/terminal/sessions/%d/recording", s.ID), ``, bob); got["code"] != "terminal.not_recorded" {
		t.Fatalf("%v", got)
	}
	if w := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", id), ``, alice); w["recorded"] != false {
		t.Fatalf("window %v", w)
	}
	if len(e.audit("terminal.open")) != 1 || len(e.audit("terminal.end")) != 1 {
		t.Fatal("an unrecorded session is audited all the same")
	}
}

func TestRecordingLimitEndsTheSession(t *testing.T) {
	e := newEnv(t, Options{RecordingMaxBytes: 10})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	conn, sessionID := e.open(alice, e.approved(alice, bob))
	stream := e.devs.stream(t)
	stream.feed("12345")
	if typ, data := readFrame(t, conn); typ != websocket.MessageBinary || string(data) != "12345" {
		t.Fatalf("output %v %q", typ, data)
	}
	stream.feed("678901234") // takes it past 10 bytes: not recorded, not shown
	if end := expectEnd(t, conn); end["reason"] != "recording_limit" {
		t.Fatalf("end %v", end)
	}
	s := e.waitEnded(sessionID)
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
	id := e.approved(alice, bob)
	conn, sessionID := e.open(alice, id)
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
	s := e.session(sessionID)
	if s.Status != statusEnded || s.EndReason != "server_stopped" || s.EndedBy != "system" || !stream.isClosed() {
		t.Fatalf("ended %+v", s)
	}
	// A stopped module takes no new session; the window stays.
	e.expectRefused(alice, id, "server_stopped", "")
	if status, _ := e.requestStatus(id); status != "approved" || !e.window(id).active() {
		t.Fatalf("status %s", status)
	}
}

func TestInterruptedSessions(t *testing.T) {
	withoutWatcher(t) // it would reclaim the rows this test leaves behind on purpose
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	root := e.login("root", "admin")
	id := e.approved(alice, bob)
	insert := func() int64 {
		var sid int64
		if err := testPool.QueryRow(context.Background(), `INSERT INTO terminal_sessions (request_id, device_id, device_name, username, user_id, cols, rows, max_seconds, status)
			VALUES ($1, 3, 'edge-demo-01', 'alice', $2, 80, 24, 300, 'active') RETURNING id`, id, e.userID("alice")).Scan(&sid); err != nil {
			t.Fatal(err)
		}
		return sid
	}
	left, orphan := insert(), insert()

	// An administrator can end a session no goroutine owns (a previous process left it).
	got := e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/terminal/sessions/%d/terminate", orphan), ``, root)
	if got["status"] != "ended" || got["end_reason"] != "terminated" || got["ended_by"] != "root" {
		t.Fatalf("terminated %v", got)
	}
	if err := e.m.MarkInterrupted(context.Background()); err != nil {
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
	// The window is still there to be used.
	if status, _ := e.requestStatus(id); status != "approved" || !e.window(id).active() {
		t.Fatalf("request %s", status)
	}
	e.open(alice, id)
}

// Root: asked for only where the Edge allows it, granted by the approver, sent with every open of the
// window and taken only from an Edge that says it started a root shell.
func TestRootWindow(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")

	// The device does not grant root sessions.
	if got := e.expect(http.StatusConflict, "POST", "/api/v1/terminal/requests", `{"device_id":3,"reason":"x","root":true}`, alice); got["code"] != "terminal.root_unavailable" {
		t.Fatalf("root on a host without it: %v", got)
	}
	scope := fullScope
	scope.Root = true
	e.devs.setScope(&scope)
	id := e.requested(alice, `"root":true`)
	// The host stops allowing root before the decision: approving as root fails, as an ordinary user it works.
	e.devs.setScope(&fullScope)
	if got := e.expect(http.StatusConflict, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, bob); got["code"] != "actions.root_unavailable" {
		t.Fatalf("approved root on a host without it: %v", got)
	}
	if status, _ := e.requestStatus(id); status != "pending" {
		t.Fatalf("request %s", status)
	}
	e.devs.setScope(&scope)
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, bob)
	w := e.window(id)
	if !w.Root || w.LoginUser != "ops" {
		t.Fatalf("window %+v", w)
	}

	// An Edge that opens an ordinary shell for a root grant is not taken at its word.
	e.expectRefused(alice, id, reasonEdgeRefused, edgeproto.TermReasonRootUnavailable)
	if s := e.devs.stream(t); !s.isClosed() {
		t.Fatal("the ordinary shell was left running")
	}
	e.devs.set(func(f *fakeDevices) { f.rootShells = true })
	conn, sessionID := e.open(alice, id)
	open := e.devs.opens[len(e.devs.opens)-1]
	if open.Root == nil || open.Root.Window != open.Window || open.Root.Session != strconv.FormatInt(sessionID, 10) ||
		open.Root.Requester != "alice" || open.Root.ExpiresAt != w.ExpiresAt.Unix() {
		t.Fatalf("grant %+v of %+v", open.Root, open)
	}
	if s := e.session(sessionID); s.LoginUser != "root" {
		t.Fatalf("session %+v", s)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	e.waitEnded(sessionID)

	// The host takes root back: the window goes, as for any change of scope.
	e.devs.setScope(&fullScope)
	eventually(t, func() bool { return !e.window(id).active() })
	if w := e.window(id); w.EndReason != windowScopeChanged {
		t.Fatalf("window %+v", w)
	}

	// An ordinary window of the same host gets no grant; its approver may end it.
	plain := e.approved(alice, bob)
	_, sessionID = e.open(alice, plain)
	if open := e.devs.opens[len(e.devs.opens)-1]; open.Root != nil {
		t.Fatalf("grant on an ordinary window: %+v", open.Root)
	}
	if got := e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/terminal/windows/%d/end", plain), `{}`, bob); got["status"] != "ended" || got["end_reason"] != windowTerminated {
		t.Fatalf("ended by its approver %v", got)
	}
	e.waitEnded(sessionID)
}
