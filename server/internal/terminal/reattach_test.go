package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

func TestReplayOffsets(t *testing.T) {
	var r replay
	checkReplay(t, &r, 0, "", 0, false)
	p := []byte("abc")
	r.add(p)
	p[0] = 'x'
	r.add([]byte("def"))
	r.add(nil)
	if r.end != 6 {
		t.Fatalf("end=%d, want 6", r.end)
	}
	checkReplay(t, &r, 0, "abcdef", 0, false)
	checkReplay(t, &r, 2, "cdef", 2, false)
	checkReplay(t, &r, r.end, "", r.end, false)
	checkReplay(t, &r, -1, "abcdef", 0, true)
	checkReplay(t, &r, r.end+1, "abcdef", 0, true)
}

func TestReplayKeepsTail(t *testing.T) {
	var r replay
	r.add([]byte(strings.Repeat("a", replayBytes-2)))
	r.add([]byte("bcd"))
	want := strings.Repeat("a", replayBytes-3) + "bcd"
	if r.end != replayBytes+1 {
		t.Fatalf("end=%d, want %d", r.end, replayBytes+1)
	}
	checkReplay(t, &r, 0, want, 1, true)
	checkReplay(t, &r, 1, want, 1, false)
	checkReplay(t, &r, r.end-2, "cd", r.end-2, false)
	checkReplay(t, &r, r.end, "", r.end, false)
	checkReplay(t, &r, -1, want, 1, true)
	checkReplay(t, &r, r.end+1, want, 1, true)
}

func TestReplayOversizedInput(t *testing.T) {
	var r replay
	r.add([]byte("old"))
	p := []byte(strings.Repeat("x", replayBytes*3) + "last")
	r.add(p)
	p[len(p)-1] = 'X'
	want := strings.Repeat("x", replayBytes-4) + "last"
	end := int64(len("old") + len(p))
	if r.end != end || cap(r.buf) > 2*replayBytes {
		t.Fatalf("end=%d, want %d and bounded capacity, got cap=%d", r.end, end, cap(r.buf))
	}
	checkReplay(t, &r, end-replayBytes-1, want, end-replayBytes, true)
	r.add([]byte("!"))
	checkReplay(t, &r, end-replayBytes+1, want[1:]+"!", end-replayBytes+1, false)
}

func checkReplay(t *testing.T, r *replay, received int64, want string, wantOffset int64, wantGap bool) {
	t.Helper()
	tail, offset, gap := r.from(received)
	if string(tail) != want || offset != wantOffset || gap != wantGap {
		t.Fatalf("from(%d) len=%d offset=%d gap=%t, want len=%d offset=%d gap=%t (tail equal: %t)",
			received, len(tail), offset, gap, len(want), wantOffset, wantGap, string(tail) == want)
	}
}

// detachLog lets tests wait for the session loop to drop the browser before feeding output.
type detachLog chan time.Time

func (l detachLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("terminal browser lost, waiting")) {
		select {
		case l <- time.Now():
		default:
		}
	}
	return len(p), nil
}

func dropBrowser(t *testing.T, conn *websocket.Conn, detached detachLog) time.Time {
	t.Helper()
	if err := conn.CloseNow(); err != nil {
		t.Fatal(err)
	}
	select {
	case at := <-detached:
		return at
	case <-time.After(5 * time.Second):
		t.Fatal("browser did not detach")
		return time.Time{}
	}
}

func (s *memStream) ackHistory() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ackCalls)
}

func resumeQuery(sessionID int64, received int) string {
	return fmt.Sprintf("resume=%d&received=%d&cols=100&rows=30", sessionID, received)
}

func dialResume(t *testing.T, e *env, cookie string, windowID int64, query string) *websocket.Conn {
	t.Helper()
	conn, _, err := e.dial(cookie, windowID, e.srv.URL, query)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func expectResumeReady(t *testing.T, conn *websocket.Conn, windowID, sessionID int64, offset, seconds int, gap bool) {
	t.Helper()
	got := readText(t, conn)
	win, _ := got["window"].(map[string]any)
	if got["type"] != "ready" || got["resumed"] != true || got["session_id"] != float64(sessionID) ||
		got["offset"] != float64(offset) || got["gap"] != gap || got["resume_seconds"] != float64(seconds) ||
		got["idle_timeout_seconds"] != float64(600) || win["id"] != float64(windowID) || win["can_use"] != true {
		t.Fatalf("resumed ready frame: %v", got)
	}
}

func expectResumeRefused(t *testing.T, e *env, cookie string, windowID int64, query string) {
	t.Helper()
	conn := dialResume(t, e, cookie, windowID, query)
	if end := readText(t, conn); end["type"] != "end" || end["reason"] != reasonResumeGone || end["detail"] != "" {
		t.Fatalf("want resume_gone, got %v", end)
	}
}

func expectTerminalOutput(t *testing.T, conn *websocket.Conn, want string) {
	t.Helper()
	typ, data := readFrame(t, conn)
	if typ != websocket.MessageBinary || string(data) != want {
		t.Fatalf("frame type=%v length=%d, want binary length=%d (output equal: %t)", typ, len(data), len(want), string(data) == want)
	}
}

func typeInTerminal(t *testing.T, conn *websocket.Conn, stream *memStream, input string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, []byte(input)); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return stream.typed() == input })
}

func expectResumeAudit(e *env, windowID, sessionID int64, replayed int, gap, replaced bool) float64 {
	e.t.Helper()
	rows := e.audit(auditResume)
	if len(rows) != 1 {
		e.t.Fatalf("want one terminal.resume row, got %+v", rows)
	}
	a := rows[0]
	seconds, ok := a.detail["detached_seconds"].(float64)
	if a.actor != "alice" || a.target != target(sessionID) || a.detail["window_id"] != float64(windowID) ||
		a.detail["device"] != "edge-demo-01" || a.detail["device_id"] != float64(3) || a.detail["gap"] != gap ||
		a.detail["replayed_bytes"] != float64(replayed) || a.detail["replaced"] != replaced || !ok {
		e.t.Fatalf("resume audit: %+v", a)
	}
	return seconds
}

func TestReattachAfterDrop(t *testing.T) {
	detached := make(detachLog, 1)
	e := newEnv(t, Options{ReattachGrace: 23 * time.Second}, detached)
	alice := e.login("alice", "operator")
	windowID := e.approved(alice, e.login("bob", "operator"))
	conn, sessionID := e.open(alice, windowID)
	stream := e.devs.stream(t)

	prefix := "already seen\n"
	stream.feed(prefix)
	expectTerminalOutput(t, conn, prefix)
	eventually(t, func() bool { return stream.ackedBytes() == len(prefix) })
	closingAt := time.Now()
	detachedAt := dropBrowser(t, conn, detached)
	first := strings.Repeat("a", edgeproto.TermMaxChunk)
	second := strings.Repeat("b", edgeproto.TermMaxChunk)
	last := "last while detached\n"
	stream.feed(first)
	stream.feed(second)
	stream.feed(last)
	missed := first + second + last
	eventually(t, func() bool { return shownOutput(t, e.recordingLines(sessionID)) == prefix+missed })
	if s := e.session(sessionID); s.Status != statusActive || stream.isClosed() {
		t.Fatalf("after disconnect: status=%q stream closed=%t", s.Status, stream.isClosed())
	}
	if got := stream.ackHistory(); !slices.Equal(got, []int{len(prefix)}) {
		t.Fatalf("Ack calls while detached: %v", got)
	}

	// Measure a nonzero detached duration, allowing the time the WebSocket upgrade takes.
	time.Sleep(time.Until(detachedAt.Add(time.Second)))
	resumingAt := time.Now()
	query := fmt.Sprintf("resume=%d&received=%d&cols=132&rows=42", sessionID, len(prefix))
	resumed := dialResume(t, e, alice, windowID, query)
	expectResumeReady(t, resumed, windowID, sessionID, len(prefix), 23, false)
	readyAt := time.Now()
	expectTerminalOutput(t, resumed, missed[:replayChunk])
	expectTerminalOutput(t, resumed, missed[replayChunk:])
	typeInTerminal(t, resumed, stream, "whoami\n")
	if got := stream.ackHistory(); !slices.Equal(got, []int{len(prefix), len(missed)}) {
		t.Fatalf("want one Ack of %d replayed bytes, got calls %v", len(missed), got)
	}
	if got := stream.lastResize(); got != [2]int{132, 42} {
		t.Fatalf("resume resize: %v", got)
	}
	seconds := expectResumeAudit(e, windowID, sessionID, len(missed), false, false)
	if seconds < float64(int(resumingAt.Sub(detachedAt).Seconds())) || seconds > float64(int(readyAt.Sub(closingAt).Seconds())) {
		t.Fatalf("detached_seconds=%v, close to ready took %s", seconds, readyAt.Sub(closingAt))
	}
	newOutput := "ops\n"
	stream.feed(newOutput)
	expectTerminalOutput(t, resumed, newOutput)
	eventually(t, func() bool { return stream.ackedBytes() == len(prefix)+len(missed)+len(newOutput) })
	if err := resumed.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(sessionID)
	lines := e.recordingLines(sessionID)
	if got := shownOutput(t, lines); got != prefix+missed+newOutput {
		t.Fatalf("recording output length=%d, want %d with no repeated replay output", len(got), len(prefix)+len(missed)+len(newOutput))
	}
	var sizes []string
	for _, line := range lines {
		var event []any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event[1] == "r" {
			sizes = append(sizes, event[2].(string))
		}
	}
	if !slices.Equal(sizes, []string{"100x30", "132x42"}) {
		t.Fatalf("recorded sizes: %v", sizes)
	}
}

func TestReattachReplayGap(t *testing.T) {
	detached := make(detachLog, 1)
	e := newEnv(t, Options{}, detached)
	alice := e.login("alice", "operator")
	windowID := e.approved(alice, e.login("bob", "operator"))
	conn, sessionID := e.open(alice, windowID)
	stream := e.devs.stream(t)

	old := "outside the tail\n"
	const pattern = "0123456789\n"
	tail := strings.Repeat(pattern, replayBytes/len(pattern)+1)[:replayBytes]
	output := old + tail
	for at := 0; at < len(output); at += edgeproto.TermMaxChunk {
		chunk := output[at:min(at+edgeproto.TermMaxChunk, len(output))]
		stream.feed(chunk)
		expectTerminalOutput(t, conn, chunk)
	}
	eventually(t, func() bool { return stream.ackedBytes() == len(output) })
	dropBrowser(t, conn, detached)
	resumed := dialResume(t, e, alice, windowID, resumeQuery(sessionID, 0))
	expectResumeReady(t, resumed, windowID, sessionID, len(old), 60, true)
	for at := 0; at < len(tail); at += replayChunk {
		expectTerminalOutput(t, resumed, tail[at:min(at+replayChunk, len(tail))])
	}
	typeInTerminal(t, resumed, stream, "x")
	expectResumeAudit(e, windowID, sessionID, len(tail), true, false)
}

func TestReattachReplacesAttached(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	windowID := e.approved(alice, e.login("bob", "operator"))
	conn, sessionID := e.open(alice, windowID)
	stream := e.devs.stream(t)
	const output = "already seen\n"
	const received = len("already ")
	stream.feed(output)
	expectTerminalOutput(t, conn, output)

	resumed := dialResume(t, e, alice, windowID, resumeQuery(sessionID, received))
	if end := expectEnd(t, conn); end["reason"] != reasonReplaced {
		t.Fatalf("old connection end: %v", end)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("old connection did not close normally: %v", err)
	}
	expectResumeReady(t, resumed, windowID, sessionID, received, 60, false)
	expectTerminalOutput(t, resumed, output[received:])
	typeInTerminal(t, resumed, stream, "echo alive\n")
	stream.feed("alive\n")
	expectTerminalOutput(t, resumed, "alive\n")
	if got := expectResumeAudit(e, windowID, sessionID, len(output)-received, false, true); got != 0 {
		t.Fatalf("replacing an attached browser: detached_seconds=%v", got)
	}
}

func TestReattachClose(t *testing.T) {
	for _, tc := range []struct {
		name, detail  string
		grace         time.Duration
		normal        bool
		resumeSeconds int
	}{
		{name: "grace expires", detail: detailDetached, grace: 150 * time.Millisecond},
		{name: "normal close", grace: time.Minute, normal: true, resumeSeconds: 60},
		{name: "resume disabled", grace: -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, Options{ReattachGrace: tc.grace})
			alice := e.login("alice", "operator")
			windowID := e.approved(alice, e.login("bob", "operator"))
			conn := e.connect(alice, windowID)
			ready := readText(t, conn)
			if ready["type"] != "ready" || ready["resume_seconds"] != float64(tc.resumeSeconds) {
				t.Fatalf("opening ready frame: %v", ready)
			}
			sessionID := int64(ready["session_id"].(float64))
			stream := e.devs.stream(t)
			closingAt := time.Now()
			if tc.normal {
				if err := conn.Close(websocket.StatusNormalClosure, ""); err != nil {
					t.Fatal(err)
				}
			} else if err := conn.CloseNow(); err != nil {
				t.Fatal(err)
			}
			if s := e.waitEnded(sessionID); s.EndReason != reasonClientClosed || s.EndDetail != tc.detail || !stream.isClosed() {
				t.Fatalf("session: %+v, stream closed=%t", s, stream.isClosed())
			}
			if tc.detail == detailDetached && time.Since(closingAt) < tc.grace {
				t.Fatalf("session ended before the %s grace elapsed", tc.grace)
			}
			expectResumeRefused(t, e, alice, windowID, resumeQuery(sessionID, 0))
		})
	}
}

func TestReattachRefusesOtherUsersAndInvalidRequests(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	root := e.login("root", "admin")
	windowID := e.approved(alice, bob)
	conn, sessionID := e.open(alice, windowID)
	stream := e.devs.stream(t)

	for _, tc := range []struct {
		name, cookie, query string
		windowID            int64
	}{
		{"other operator", bob, resumeQuery(sessionID, 0), windowID},
		{"administrator", root, resumeQuery(sessionID, 0), windowID},
		{"different window", alice, resumeQuery(sessionID, 0), windowID + 1},
		{"unknown session", alice, resumeQuery(sessionID+1, 0), windowID},
		{"invalid session", alice, "resume=bad&received=0", windowID},
		{"negative session", alice, resumeQuery(-1, 0), windowID},
		{"zero session", alice, resumeQuery(0, 0), windowID},
		{"invalid received", alice, fmt.Sprintf("resume=%d&received=bad", sessionID), windowID},
		{"negative received", alice, resumeQuery(sessionID, -1), windowID},
		{"missing received", alice, fmt.Sprintf("resume=%d", sessionID), windowID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expectResumeRefused(t, e, tc.cookie, tc.windowID, tc.query)
		})
	}
	if s := e.session(sessionID); s.Status != statusActive || stream.isClosed() {
		t.Fatalf("original session: %+v, stream closed=%t", s, stream.isClosed())
	}
	typeInTerminal(t, conn, stream, "still attached\n")
	stream.feed("ok\n")
	expectTerminalOutput(t, conn, "ok\n")
	if rows := e.audit(auditResume); len(rows) != 0 {
		t.Fatalf("refusals produced a resume audit: %+v", rows)
	}
}

func TestReattachAfterAdministrativeEnd(t *testing.T) {
	for _, tc := range []struct {
		name, path, reason, detail string
	}{
		{"window ended", "/api/v1/terminal/windows/%d/end", reasonWindowEnded, windowTerminated},
		{"session terminated", "/api/v1/terminal/sessions/%d/terminate", reasonTerminated, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detached := make(detachLog, 1)
			e := newEnv(t, Options{}, detached)
			alice := e.login("alice", "operator")
			root := e.login("root", "admin")
			windowID := e.approved(alice, e.login("bob", "operator"))
			conn, sessionID := e.open(alice, windowID)
			stream := e.devs.stream(t)
			dropBrowser(t, conn, detached)
			id := windowID
			if tc.reason == reasonTerminated {
				id = sessionID
			}
			e.expect(http.StatusOK, "POST", fmt.Sprintf(tc.path, id), "", root)
			if s := e.waitEnded(sessionID); s.EndReason != tc.reason || s.EndDetail != tc.detail || s.EndedBy != "root" || !stream.isClosed() {
				t.Fatalf("session: %+v, stream closed=%t", s, stream.isClosed())
			}
			expectResumeRefused(t, e, alice, windowID, resumeQuery(sessionID, 0))
		})
	}
}
