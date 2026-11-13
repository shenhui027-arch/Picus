package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

func (f *fakeDevices) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// firstFrame dials a window and returns the first frame's type ("ready" or "end") and reason.
func (e *env) firstFrame(cookie string, id int64) (string, string) {
	conn, _, err := e.dial(cookie, id, e.srv.URL)
	if err != nil {
		return "dial", err.Error()
	}
	e.t.Cleanup(func() { _ = conn.CloseNow() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		return "read", err.Error()
	}
	var frame map[string]any
	_ = json.Unmarshal(data, &frame)
	reason, _ := frame["reason"].(string)
	typ, _ := frame["type"].(string)
	if typ == "end" {
		go drain(conn) // answers the close handshake
	}
	return typ, reason
}

// connectMany dials n times at once and counts the first frames by type/reason.
func (e *env) connectMany(cookie string, ids ...int64) map[string]int {
	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			typ, reason := e.firstFrame(cookie, id)
			mu.Lock()
			defer mu.Unlock()
			got[typ+"/"+reason]++
		}()
	}
	wg.Wait()
	return got
}

func repeat(id int64, n int) []int64 {
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = id
	}
	return ids
}

// Every term.open that reaches the Edge has its row, and the limits hold under racing connects.
func TestConcurrentOpensKeepTheLimits(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)

	got := e.connectMany(alice, repeat(id, 10)...)
	if got["ready/"] != edgeproto.TermMaxPerWindow || got["end/window_full"] != 10-edgeproto.TermMaxPerWindow {
		t.Fatalf("frames %v", got)
	}
	if calls, rows := e.devs.callCount(), e.count(`SELECT count(*) FROM terminal_sessions WHERE request_id = $1`, id); calls != edgeproto.TermMaxPerWindow || rows != calls {
		t.Fatalf("%d opens reached the Edge, %d rows", calls, rows)
	}
	if w := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", id), ``, alice); w["active_sessions"] != float64(edgeproto.TermMaxPerWindow) {
		t.Fatalf("window %v", w)
	}

	// Two windows of one device race for its places: never more than TermMaxSessions in all.
	first, second := e.approved(alice, bob), e.approved(alice, bob)
	before := e.devs.callCount()
	e.connectMany(alice, append(repeat(first, 5), repeat(second, 5)...)...)
	open := e.count(`SELECT count(*) FROM terminal_sessions WHERE status IN ('opening', 'active')`)
	if open != edgeproto.TermMaxSessions || e.devs.callCount()-before != edgeproto.TermMaxSessions-edgeproto.TermMaxPerWindow {
		t.Fatalf("%d sessions on the device, %d new opens", open, e.devs.callCount()-before)
	}
}

// An opening is ended with its window: before term.open goes out it is not sent; when the Edge
// answers after the end, the shell is closed.
func TestEndingAWindowWhileAShellOpens(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	root := e.login("root", "admin")
	id := e.approved(alice, bob)
	gate := make(chan struct{})
	e.devs.set(func(f *fakeDevices) { f.gate, f.ignoreCtx = gate, true })

	conn := e.connect(alice, id)
	eventually(t, func() bool { return e.devs.callCount() == 1 })
	var sessionID int64
	if err := testPool.QueryRow(context.Background(), `SELECT id FROM terminal_sessions WHERE request_id = $1 AND status = 'opening'`, id).Scan(&sessionID); err != nil {
		t.Fatalf("no opening row while the Edge is asked: %v", err)
	}
	if w := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/terminal/windows/%d", id), ``, alice); w["active_sessions"] != float64(1) {
		t.Fatalf("an opening session is not counted: %v", w)
	}
	ended := make(chan map[string]any, 1)
	go func() {
		ended <- e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/terminal/windows/%d/end", id), ``, root)
	}()
	eventually(t, func() bool { return !e.window(id).active() })
	// Attempted after the end: refused, the Edge never hears of it.
	e.expectRefused(alice, id, "window_not_active", "")
	close(gate) // the Edge answers late
	if end := expectEnd(t, conn); end["reason"] != reasonWindowEnded || end["detail"] != windowTerminated {
		t.Fatalf("end %v", end)
	}
	<-ended
	if s := e.waitEnded(sessionID); s.EndReason != reasonWindowEnded || s.EndDetail != windowTerminated || s.EndedBy != "root" {
		t.Fatalf("session %+v", s)
	}
	eventually(t, func() bool { return e.devs.stream(t).isClosed() })
	if calls := e.devs.callCount(); calls != 1 {
		t.Fatalf("%d opens reached the Edge", calls)
	}

	// Ended before the Edge answers, with the Edge honouring the cancel: no shell at all.
	other := e.approved(alice, bob)
	gate = make(chan struct{})
	e.devs.set(func(f *fakeDevices) { f.gate, f.ignoreCtx = gate, false })
	conn = e.connect(alice, other)
	eventually(t, func() bool { return e.devs.callCount() == 2 })
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/terminal/windows/%d/end", other), ``, alice)
	if end := expectEnd(t, conn); end["reason"] != reasonWindowEnded || end["detail"] != windowEndedByUser {
		t.Fatalf("end %v", end)
	}
	close(gate)
	if n := e.count(`SELECT count(*) FROM terminal_sessions WHERE request_id = $1 AND end_reason = 'window_ended'`, other); n != 1 {
		t.Fatalf("%d ended rows", n)
	}
}

// What the Edge answers decides how a reserved session ends: a refusal frees its place, an
// answer that never came ends it as a session that may have run.
func TestOpeningOutcomes(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	for range edgeproto.TermMaxPerWindow - 1 {
		e.open(alice, id)
	}
	// The last place: refused by the Edge, then free again.
	e.devs.setOpenErr(&devices.TerminalClosed{Reason: edgeproto.TermReasonSpawnFailed})
	e.expectRefused(alice, id, "edge_refused", "spawn_failed")
	e.devs.setOpenErr(nil)
	_, last := e.open(alice, id)
	if s := e.session(last); s.Status != statusActive {
		t.Fatalf("the freed place %+v", s)
	}
	if traces := e.audit("terminal.open_failed"); len(traces) != 1 || traces[0].detail["detail"] != "spawn_failed" {
		t.Fatalf("traces %+v", traces)
	}

	// No answer: the shell may run, so the session is ended as one, not undone.
	for _, c := range []struct {
		err            error
		reason, detail string
	}{
		{devices.ErrDisconnected, reasonEdgeDisconnected, ""},
		{context.DeadlineExceeded, reasonEdgeRefused, "no_answer"},
	} {
		other := e.approved(alice, bob)
		e.devs.setOpenErr(c.err)
		e.expectRefused(alice, other, c.reason, c.detail)
		sessions, _ := windowSessions(context.Background(), testPool, other)
		if len(sessions) != 1 || sessions[0].Status != statusEnded || sessions[0].EndReason != c.reason || sessions[0].EndDetail != c.detail {
			t.Fatalf("%v: rows %+v", c.err, sessions)
		}
		ends := e.audit("terminal.end")
		if last := ends[len(ends)-1]; last.target != fmt.Sprintf("terminal_session:%d", sessions[0].ID) || last.detail["reason"] != c.reason {
			t.Fatalf("%v: audit %+v", c.err, last)
		}
	}
	if n := len(e.audit("terminal.open_failed")); n != 1 {
		t.Fatalf("an uncertain opening was traced as refused (%d)", n)
	}
	e.devs.setOpenErr(nil)

	// Left opening by a previous run: ended at startup.
	e.exec(`UPDATE terminal_sessions SET status = 'opening' WHERE id = $1`, last)
	if err := e.m.MarkInterrupted(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := e.session(last); s.Status != statusEnded || s.EndReason != reasonServerStopped {
		t.Fatalf("left opening %+v", s)
	}
}
