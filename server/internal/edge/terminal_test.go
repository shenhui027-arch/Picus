package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

const testPasswd = `root:x:0:0:root:/root:/bin/bash
# a comment
daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin
alice:x:1000:1000:Alice:/home/alice:/bin/bash
bob:x:1001:1001::/home/bob:/bin/false
broken:x:abc:1002::/home/broken:/bin/sh
carol:x:1003:1003::/home/carol:/bin/sh
dave:x:1004:0::/home/dave:/bin/sh
erin:x:1005:10::/home/erin:/bin/sh
`

const testShells = `# /etc/shells: valid login shells
/bin/sh
/bin/bash
/usr/bin/bash
`

const testGroup = `root:x:0:
alice:x:1000:
audio:x:29:bob,alice
video:x:44:alice
docker:x:999:carol
wheel:x:10:
sudo:x:27:
staff:x:50:alicex
`

func TestResolveTerminalScope(t *testing.T) {
	cfg, err := resolveTerminalScope("alice", "", false, testPasswd, testShells, testGroup)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.User != "alice" || cfg.Shell != "/bin/bash" || cfg.uid != 1000 || cfg.gid != 1000 || cfg.home != "/home/alice" {
		t.Errorf("cfg = %+v", cfg)
	}
	if got := cfg.groups; len(got) != 3 || got[0] != 1000 || got[1] != 29 || got[2] != 44 {
		t.Errorf("groups = %v, want [1000 29 44] (staff lists alicex, not alice)", got)
	}
	if cfg.Privileged() || cfg.scope().Privileged {
		t.Error("alice reported privileged")
	}
	if cfg, err := resolveTerminalScope("alice", "/bin/sh", false, testPasswd, testShells, testGroup); err != nil || cfg.Shell != "/bin/sh" {
		t.Errorf("explicit shell: %+v, %v", cfg, err)
	}
	// Root is never the terminal user: root is granted per approval (--terminal-allow-root).
	for _, allowRoot := range []bool{false, true} {
		if _, err := resolveTerminalScope("root", "", allowRoot, testPasswd, testShells, testGroup); err == nil {
			t.Errorf("root accepted as the terminal user (allow-root %v)", allowRoot)
		}
	}
	// Members of groups that amount to root need --terminal-allow-root and are reported as
	// privileged.
	for _, user := range []string{"carol", "dave", "erin"} {
		if _, err := resolveTerminalScope(user, "", false, testPasswd, testShells, testGroup); err == nil {
			t.Errorf("%s accepted without allow-root", user)
		}
		cfg, err := resolveTerminalScope(user, "", true, testPasswd, testShells, testGroup)
		if err != nil || !cfg.Privileged() || !cfg.Root {
			t.Errorf("%s with allow-root: %+v, %v", user, cfg, err)
		}
	}

	for name, c := range map[string]struct {
		user, shell string
		allowRoot   bool
	}{
		"no user":                    {"", "", false},
		"unknown user":               {"mallory", "", false},
		"user is a prefix":           {"ali", "", false},
		"root without allow-root":    {"root", "", false},
		"nologin login shell":        {"daemon", "", false},
		"false login shell":          {"bob", "", false},
		"shell not in /etc/shells":   {"alice", "/usr/bin/python3", false},
		"relative shell":             {"alice", "bash", false},
		"unclean shell path":         {"alice", "/bin/../bin/sh", false},
		"shell listed only as a dir": {"alice", "/bin", false},
		"bad uid":                    {"broken", "", false},
		"colon in user":              {"alice:x", "", false},
	} {
		if cfg, err := resolveTerminalScope(c.user, c.shell, c.allowRoot, testPasswd, testShells, testGroup); err == nil {
			t.Errorf("%s: accepted, cfg = %+v", name, cfg)
		}
	}
}

func TestResolveTerminalNeedsTheSwitch(t *testing.T) {
	def := DefaultTransferOptions()
	if cfg, err := ResolveTerminal(false, "", "", false, def); err != nil || cfg.Enabled {
		t.Fatalf("off: %+v, %v", cfg, err)
	}
	up, down := def, def
	up.Upload, down.Download = true, true
	for _, c := range []struct {
		user, shell string
		root        bool
		files       TransferOptions
	}{{"alice", "", false, def}, {"", "/bin/sh", false, def}, {"", "", true, def}, {"", "", false, up}, {"", "", false, down}} {
		if _, err := ResolveTerminal(false, c.user, c.shell, c.root, c.files); err == nil {
			t.Errorf("terminal flags %+v without --allow-terminal were accepted", c)
		}
	}
	for _, files := range []TransferOptions{{MaxFileBytes: 0, MaxWindowBytes: 1}, {MaxFileBytes: 1, MaxWindowBytes: -1}} {
		if _, err := ResolveTerminal(false, "", "", false, files); err == nil {
			t.Errorf("limits %+v accepted", files)
		}
	}
}

func TestMissingCaps(t *testing.T) {
	if missing := missingCaps(0xe0); len(missing) != 0 {
		t.Errorf("all three: %v", missing)
	}
	if missing := missingCaps(0xc0); len(missing) != 1 || missing[0] != "CAP_KILL" {
		t.Errorf("no CAP_KILL: %v", missing)
	}
	if missing := missingCaps(0); len(missing) != 3 {
		t.Errorf("none: %v", missing)
	}
}

// fakeShell stands in for a pty: Read hands out what the test puts in out, Write records input.
type fakeShell struct {
	out        chan []byte
	exited     chan struct{}
	terminated chan struct{}
	block      bool // Write never returns, like a shell that stops reading its terminal

	mu    sync.Mutex
	input []byte
	sizes [][2]int
	once  sync.Once
}

func newFakeShell() *fakeShell {
	return &fakeShell{out: make(chan []byte, 64), exited: make(chan struct{}), terminated: make(chan struct{})}
}

func (f *fakeShell) Read(b []byte) (int, error) {
	select {
	case data := <-f.out:
		return copy(b, data), nil
	case <-f.terminated:
		return 0, io.EOF
	}
}

func (f *fakeShell) Write(b []byte) (int, error) {
	if f.block {
		<-f.terminated
		return 0, io.ErrClosedPipe
	}
	f.mu.Lock()
	f.input = append(f.input, b...)
	f.mu.Unlock()
	return len(b), nil
}

func (f *fakeShell) Resize(cols, rows int) error {
	f.mu.Lock()
	f.sizes = append(f.sizes, [2]int{cols, rows})
	f.mu.Unlock()
	return nil
}

func (f *fakeShell) Exited() <-chan struct{} { return f.exited }
func (f *fakeShell) Terminate() int {
	f.once.Do(func() { close(f.terminated) })
	return 3
}

// termTunnel is the server's side of a tunnel in these tests.
type termTunnel struct {
	t      *testing.T
	ctx    context.Context
	c      *websocket.Conn
	facts  edgeproto.HostFacts
	frames chan edgeproto.Envelope // term.* frames from the Edge
}

func (tt *termTunnel) send(typ, id string, payload any) {
	tt.t.Helper()
	frame, err := edgeproto.Encode(typ, id, payload)
	if err != nil {
		tt.t.Fatal(err)
	}
	if err := tt.c.Write(tt.ctx, websocket.MessageText, frame); err != nil {
		tt.t.Errorf("write %s: %v", typ, err)
	}
}

// next returns the next term.* frame, failing the test after a few seconds.
func (tt *termTunnel) next() edgeproto.Envelope {
	tt.t.Helper()
	select {
	case env := <-tt.frames:
		return env
	case <-time.After(5 * time.Second):
		tt.t.Fatal("no terminal frame from the Edge")
		return edgeproto.Envelope{}
	}
}

// quiet reports whether no term.* frame arrives within d.
func (tt *termTunnel) quiet(d time.Duration) bool {
	select {
	case env := <-tt.frames:
		tt.frames <- env // keep it for the caller... order is lost, so only use quiet before reading on
		return false
	case <-time.After(d):
		return true
	}
}

func (tt *termTunnel) expectClose(id, reason string) edgeproto.TermClose {
	tt.t.Helper()
	env := tt.next()
	var closed edgeproto.TermClose
	_ = json.Unmarshal(env.Payload, &closed)
	if env.Type != edgeproto.TypeTermClose || env.ID != id || closed.Reason != reason {
		tt.t.Fatalf("got %s %s %s, want term.close %s %s", env.Type, env.ID, env.Payload, id, reason)
	}
	return closed
}

func (tt *termTunnel) expectOpened(id string) edgeproto.TermOpened {
	tt.t.Helper()
	env := tt.next()
	var opened edgeproto.TermOpened
	_ = json.Unmarshal(env.Payload, &opened)
	if env.Type != edgeproto.TypeTermOpened || env.ID != id {
		tt.t.Fatalf("got %s %s %s, want term.opened %s", env.Type, env.ID, env.Payload, id)
	}
	return opened
}

// termScript runs an agent with the given terminal switch and shell starter against a
// one-connection test server, and calls script once the opening frames have been read. The agent
// is stopped, and its terminals torn down, before termScript returns.
func termScript(t *testing.T, cfg TerminalConfig, spawn spawnFunc, script func(tt *termTunnel)) {
	t.Helper()
	tunnelScripts(t, func(a *Agent) { a.Terminal = cfg; a.spawn = spawn }, script)
}

// tunnelScripts runs an agent prepared by setup against a test server and plays scripts[i] on its
// i-th tunnel; a script returning closes that tunnel, and the agent reconnects for the next one.
// Frames of streams (term.*, file.*) and responses reach the script through tt.frames.
func tunnelScripts(t *testing.T, setup func(a *Agent), scripts ...func(tt *termTunnel)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	done := make(chan struct{})
	var served atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		c.SetReadLimit(1 << 20)
		i := int(served.Add(1)) - 1
		if i >= len(scripts) {
			return
		}
		if i == len(scripts)-1 {
			defer close(done)
		}
		tt := &termTunnel{t: t, ctx: ctx, c: c, frames: make(chan edgeproto.Envelope, 4096)}
		for _, want := range []string{edgeproto.TypeHello, edgeproto.TypeFacts, edgeproto.TypeHeartbeat} {
			env, ok := readEnvelope(ctx, t, c)
			if !ok || env.Type != want {
				t.Errorf("got %q, want %s", env.Type, want)
				return
			}
			if env.Type == edgeproto.TypeFacts {
				_ = json.Unmarshal(env.Payload, &tt.facts)
			}
		}
		readCtx, stopRead := context.WithCancel(ctx)
		defer stopRead()
		go func() {
			for {
				_, data, err := c.Read(readCtx)
				if err != nil {
					return
				}
				var env edgeproto.Envelope
				if json.Unmarshal(data, &env) == nil && (strings.HasPrefix(env.Type, "term.") ||
					strings.HasPrefix(env.Type, "file.") || env.Type == edgeproto.TypeResponse) {
					tt.frames <- env
				}
			}
		}()
		scripts[i](tt)
	}))
	defer srv.Close()

	a := testAgent(srv.URL)
	setup(a)
	runCtx, stop := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- a.Run(runCtx) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Error("script did not finish")
	}
	stop()
	if err := <-errc; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

var testTerminal = TerminalConfig{Enabled: true, User: "alice", Shell: "/bin/sh"}

// fakeSpawner hands out fake shells and remembers them in order.
type fakeSpawner struct {
	mu     sync.Mutex
	shells []*fakeShell
	sizes  [][2]int
	err    error
	setup  func(*fakeShell)
}

func (s *fakeSpawner) spawn(cfg TerminalConfig, cols, rows int) (shellProcess, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	f := newFakeShell()
	if s.setup != nil {
		s.setup(f)
	}
	s.shells = append(s.shells, f)
	s.sizes = append(s.sizes, [2]int{cols, rows})
	return f, nil
}

func (s *fakeSpawner) shell(i int) *fakeShell {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shells[i]
}

// open is a term.open for testTerminal in window "w1".
func open(cols, rows, seconds int) edgeproto.TermOpen {
	return openIn("w1", cols, rows, seconds)
}

func openIn(window string, cols, rows, seconds int) edgeproto.TermOpen {
	return edgeproto.TermOpen{Cols: cols, Rows: rows, Window: window, RemainingSeconds: seconds, User: testTerminal.User, Shell: testTerminal.Shell}
}

// openAs is a term.open for cfg's user and shell.
func openAs(cfg TerminalConfig) edgeproto.TermOpen {
	return edgeproto.TermOpen{Cols: 80, Rows: 24, Window: "w1", RemainingSeconds: 60, User: cfg.User, Shell: cfg.Shell}
}

func TestTerminalDisabledByDefault(t *testing.T) {
	sp := &fakeSpawner{}
	termScript(t, TerminalConfig{}, sp.spawn, func(tt *termTunnel) {
		if tt.facts.Terminal == nil || tt.facts.Terminal.Enabled || tt.facts.Terminal.User != "" {
			t.Errorf("facts.terminal = %+v, want a disabled scope", tt.facts.Terminal)
		}
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
		tt.expectClose("t1", edgeproto.TermReasonDisabled)
	})
	if len(sp.shells) != 0 {
		t.Fatal("a shell was started with terminals off")
	}
}

func TestTerminalRefusesBadOpens(t *testing.T) {
	sp := &fakeSpawner{}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		if s := tt.facts.Terminal; s == nil || !s.Enabled || s.User != "alice" || s.Shell != "/bin/sh" {
			t.Errorf("facts.terminal = %+v", s)
		}
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 0))
		tt.expectClose("t1", edgeproto.TermReasonBadRequest)
		tt.send(edgeproto.TypeTermOpen, "t2", open(80, 24, -5))
		tt.expectClose("t2", edgeproto.TermReasonBadRequest)
		tt.send(edgeproto.TypeTermOpen, "t3", "not an object")
		tt.expectClose("t3", edgeproto.TermReasonBadRequest)
		tt.send(edgeproto.TypeTermOpen, "", open(80, 24, 60))
		tt.expectClose("", edgeproto.TermReasonBadRequest)
		tt.send(edgeproto.TypeTermOpen, "t4", openIn("", 80, 24, 60))
		tt.expectClose("t4", edgeproto.TermReasonBadRequest)
		// User and Shell are required in an open request.
		noUser, noShell := open(80, 24, 60), open(80, 24, 60)
		noUser.User, noShell.Shell = "", ""
		tt.send(edgeproto.TypeTermOpen, "t5", noUser)
		tt.expectClose("t5", edgeproto.TermReasonBadRequest)
		tt.send(edgeproto.TypeTermOpen, "t6", noShell)
		tt.expectClose("t6", edgeproto.TermReasonBadRequest)
	})
	if len(sp.shells) != 0 {
		t.Fatalf("%d shells started for refused opens", len(sp.shells))
	}
}

func TestTerminalSessionLimitAndReuse(t *testing.T) {
	sp := &fakeSpawner{}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "a0", open(1, 1, 60))
		if got := tt.expectOpened("a0"); got.User != "alice" || got.Shell != "/bin/sh" {
			t.Errorf("opened = %+v", got)
		}
		tt.send(edgeproto.TypeTermOpen, "a1", open(9999, 9999, 60))
		tt.expectOpened("a1")
		for i := 2; i < edgeproto.TermMaxPerWindow; i++ {
			id := "a" + strconv.Itoa(i)
			tt.send(edgeproto.TypeTermOpen, id, open(80, 24, 60))
			tt.expectOpened(id)
		}
		tt.send(edgeproto.TypeTermOpen, "full", open(80, 24, 60))
		tt.expectClose("full", edgeproto.TermReasonWindowFull)
		// Other windows fill the Edge up to its total.
		for i := edgeproto.TermMaxPerWindow; i < edgeproto.TermMaxSessions; i++ {
			id := "b" + strconv.Itoa(i)
			tt.send(edgeproto.TypeTermOpen, id, openIn("w2", 80, 24, 60))
			tt.expectOpened(id)
		}
		tt.send(edgeproto.TypeTermOpen, "many", openIn("w3", 80, 24, 60))
		tt.expectClose("many", edgeproto.TermReasonTooMany)

		// The server closing a stream gets no answer, and frees a place.
		tt.send(edgeproto.TypeTermClose, "a0", edgeproto.TermClose{Reason: edgeproto.TermReasonClosed})
		select {
		case <-sp.shell(0).terminated:
		case <-time.After(5 * time.Second):
			t.Fatal("closed shell was not terminated")
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			tt.send(edgeproto.TypeTermOpen, "t4", open(80, 24, 60))
			env := tt.next()
			if env.Type == edgeproto.TypeTermOpened && env.ID == "t4" {
				break
			}
			if env.ID == "a0" {
				t.Fatalf("server-initiated close was answered: %s", env.Payload)
			}
			if time.Now().After(deadline) {
				t.Fatalf("t4 never opened, last %s %s", env.Type, env.Payload)
			}
			time.Sleep(20 * time.Millisecond)
		}

		// A live stream id opened again ends that stream.
		tt.send(edgeproto.TypeTermOpen, "a1", open(80, 24, 60))
		tt.expectClose("a1", edgeproto.TermReasonBadRequest)
	})
	if sp.sizes[0] != [2]int{edgeproto.TermMinCols, edgeproto.TermMinRows} || sp.sizes[1] != [2]int{edgeproto.TermMaxCols, edgeproto.TermMaxRows} {
		t.Errorf("sizes = %v, want clamped", sp.sizes)
	}
	for i, f := range sp.shells {
		select {
		case <-f.terminated:
		default:
			t.Errorf("shell %d outlived the tunnel", i)
		}
	}
}

func TestTerminalSpawnFailure(t *testing.T) {
	sp := &fakeSpawner{err: errors.New("fork/exec /bin/sh: permission denied")}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
		closed := tt.expectClose("t1", edgeproto.TermReasonSpawnFailed)
		if closed.ExitCode != nil {
			t.Errorf("exit code on a refusal: %v", *closed.ExitCode)
		}
	})
}

func TestTerminalInputOutputAndExit(t *testing.T) {
	sp := &fakeSpawner{}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
		tt.expectOpened("t1")
		f := sp.shell(0)
		tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("ls\r")})
		tt.send(edgeproto.TypeTermResize, "t1", edgeproto.TermResize{Cols: 132, Rows: 3})
		f.out <- []byte("hello")
		env := tt.next()
		var data edgeproto.TermData
		_ = json.Unmarshal(env.Payload, &data)
		if env.Type != edgeproto.TypeTermData || string(data.Data) != "hello" {
			t.Fatalf("got %s %s", env.Type, env.Payload)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			f.mu.Lock()
			input, sizes := string(f.input), append([][2]int(nil), f.sizes...)
			f.mu.Unlock()
			if input == "ls\r" && len(sizes) == 1 {
				if sizes[0] != [2]int{132, edgeproto.TermMinRows} {
					t.Errorf("resize = %v, want clamped", sizes[0])
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("input %q, sizes %v", input, sizes)
			}
			time.Sleep(10 * time.Millisecond)
		}
		close(f.exited)
		closed := tt.expectClose("t1", edgeproto.TermReasonExit)
		if closed.ExitCode == nil || *closed.ExitCode != 3 {
			t.Errorf("exit code = %v", closed.ExitCode)
		}
	})
}

func TestTerminalWindowExpires(t *testing.T) {
	sp := &fakeSpawner{}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		start := time.Now()
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 1))
		tt.expectOpened("t1")
		// A later open asking for more time does not extend the window.
		tt.send(edgeproto.TypeTermOpen, "t2", open(80, 24, 3600))
		tt.expectOpened("t2")
		seen := map[string]bool{}
		for range 2 {
			env := tt.next()
			var closed edgeproto.TermClose
			_ = json.Unmarshal(env.Payload, &closed)
			if env.Type != edgeproto.TypeTermClose || closed.Reason != edgeproto.TermReasonWindowExpired {
				t.Fatalf("got %s %s %s", env.Type, env.ID, env.Payload)
			}
			seen[env.ID] = true
		}
		if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second || !seen["t1"] || !seen["t2"] {
			t.Errorf("ended after %v: %v", d, seen)
		}
		// The window is over: nothing opens in it any more.
		tt.send(edgeproto.TypeTermOpen, "t3", open(80, 24, 3600))
		tt.expectClose("t3", edgeproto.TermReasonWindowExpired)
	})
}

func TestTerminalInputLimits(t *testing.T) {
	t.Run("oversized frame", func(t *testing.T) {
		sp := &fakeSpawner{}
		termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
			tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
			tt.expectOpened("t1")
			tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: make([]byte, edgeproto.TermMaxChunk+1)})
			tt.expectClose("t1", edgeproto.TermReasonProtocol)
		})
	})
	t.Run("shell not reading", func(t *testing.T) {
		sp := &fakeSpawner{setup: func(f *fakeShell) { f.block = true }}
		termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
			tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
			tt.expectOpened("t1")
			for range edgeproto.TermInputQueue + 2 {
				tt.send(edgeproto.TypeTermData, "t1", edgeproto.TermData{Data: []byte("x")})
			}
			tt.expectClose("t1", edgeproto.TermReasonInputOverflow)
		})
	})
}

func TestTerminalOutputWindow(t *testing.T) {
	const chunk = 10 << 10
	sp := &fakeSpawner{}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
		tt.expectOpened("t1")
		f := sp.shell(0)
		go func() {
			for {
				select {
				case f.out <- make([]byte, chunk):
				case <-f.terminated:
					return
				}
			}
		}()
		received := 0
		for received < edgeproto.TermWindow {
			env := tt.next()
			var data edgeproto.TermData
			_ = json.Unmarshal(env.Payload, &data)
			if env.Type != edgeproto.TypeTermData || len(data.Data) > edgeproto.TermMaxChunk {
				t.Fatalf("got %s with %d bytes", env.Type, len(data.Data))
			}
			received += len(data.Data)
		}
		if received != edgeproto.TermWindow {
			t.Fatalf("received %d bytes unacknowledged, window is %d", received, edgeproto.TermWindow)
		}
		if !tt.quiet(300 * time.Millisecond) {
			t.Fatal("output went on past the window without an ack")
		}
		tt.send(edgeproto.TypeTermAck, "t1", edgeproto.TermAck{Bytes: 3 * chunk})
		more := 0
		for more < 3*chunk {
			env := tt.next()
			var data edgeproto.TermData
			_ = json.Unmarshal(env.Payload, &data)
			more += len(data.Data)
		}
		if more != 3*chunk || !tt.quiet(300*time.Millisecond) {
			t.Fatalf("after an ack of %d: %d bytes, or more kept coming", 3*chunk, more)
		}
	})
}

func TestTerminalDiesWithTheTunnel(t *testing.T) {
	sp := &fakeSpawner{}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		tt.send(edgeproto.TypeTermOpen, "t1", open(80, 24, 60))
		tt.expectOpened("t1")
		_ = tt.c.CloseNow()
		select {
		case <-sp.shell(0).terminated:
		case <-time.After(5 * time.Second):
			t.Fatal("shell outlived its tunnel")
		}
	})
}

// TestMain clears the inherited capabilities first, as the Edge's main does: startShell refuses
// to run otherwise. A cgo build (-race) cannot do that process-wide; the real-shell tests then
// fail if the test runs with ambient or inheritable capabilities.
func TestMain(m *testing.M) {
	// The real-helper tests start this binary as the Edge starts itself.
	if len(os.Args) > 1 && os.Args[1] == FileHelperCommand {
		os.Exit(RunFileHelper(os.Stdin, os.Stdout))
	}
	// The skill tool tests start this binary as the Edge starts its tool helper.
	if len(os.Args) > 4 && os.Args[1] == ToolExecCommand && os.Args[2] == "--" {
		os.Exit(RunToolExec(os.Args[3:]))
	}
	// The connections command, started by its test as another user.
	if len(os.Args) > 1 && os.Args[1] == ConnectionsCommand {
		os.Exit(RunConnections(os.Args[2:], os.Getenv("PICUS_TEST_CONNECTIONS_FILE"), os.Stdin, os.Stdout, os.Stderr))
	}
	// The root shell helper, started by the real-helper test as systemd starts it.
	if len(os.Args) == 2 && os.Args[1] == RootShellCommand {
		os.Exit(RunRootShell(os.Stdin))
	}
	// As main does before anything runs.
	if err := ClearInheritableCaps(); err != nil {
		fmt.Fprintln(os.Stderr, "ClearInheritableCaps:", err)
	}
	if err := SetNoNewPrivs(); err != nil {
		fmt.Fprintln(os.Stderr, "SetNoNewPrivs:", err)
	}
	os.Exit(m.Run())
}

func TestTerminalScopeMustMatch(t *testing.T) {
	sp := &fakeSpawner{}
	termScript(t, testTerminal, sp.spawn, func(tt *termTunnel) {
		other := func(user, shell string) edgeproto.TermOpen {
			o := open(80, 24, 60)
			o.User, o.Shell = user, shell
			return o
		}
		for id, o := range map[string]edgeproto.TermOpen{
			"other user":  other("bob", "/bin/sh"),
			"other shell": other("alice", "/bin/bash"),
		} {
			tt.send(edgeproto.TypeTermOpen, id, o)
			tt.expectClose(id, edgeproto.TermReasonScopeChanged)
		}
		if len(sp.shells) != 0 {
			t.Fatal("a shell was started for a scope that changed")
		}
		tt.send(edgeproto.TypeTermOpen, "same", open(80, 24, 60))
		tt.expectOpened("same")
	})
}

func TestTerminalRefusalFlood(t *testing.T) {
	const n = 500
	termScript(t, TerminalConfig{}, (&fakeSpawner{}).spawn, func(tt *termTunnel) {
		before := runtime.NumGoroutine()
		for i := range n {
			tt.send(edgeproto.TypeTermOpen, "t"+strconv.Itoa(i), open(80, 24, 60))
		}
		if grown := runtime.NumGoroutine() - before; grown > 20 {
			t.Errorf("%d goroutines more while refusing %d opens", grown, n)
		}
		// Some refusals may be dropped; every one sent is a correct one.
		got := 0
		for !tt.quiet(300 * time.Millisecond) {
			env := tt.next()
			var closed edgeproto.TermClose
			_ = json.Unmarshal(env.Payload, &closed)
			if env.Type != edgeproto.TypeTermClose || closed.Reason != edgeproto.TermReasonDisabled {
				t.Fatalf("got %s %s", env.Type, env.Payload)
			}
			got++
		}
		if got == 0 || got > n {
			t.Fatalf("%d refusals for %d opens", got, n)
		}
	})
}
