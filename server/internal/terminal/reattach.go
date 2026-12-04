package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/coder/websocket"

	"picus/internal/auth"
)

// # Reattaching after the browser's connection drops
//
// A shell belongs to its session, not to the socket the browser happened to open. When that socket
// is lost (the laptop slept, the Wi-Fi changed, a proxy cut an idle connection) the session stays:
// it lets go of the dead connection ("detaches") and waits up to Options.ReattachGrace for the same
// person to come back with
//
//	GET /api/v1/terminal/windows/{id}/connect?resume=<session id>&received=<bytes>&cols=&rows=
//
// where received is how many bytes of output the browser has got from this session so far. The
// session takes the new connection over, answers
//
//	{"type":"ready","session_id":7,"resumed":true,"offset":18234,"gap":false,"window":{...},
//	 "idle_timeout_seconds":600,"resume_seconds":60}
//
// and sends again whatever output the browser missed, from the tail it keeps (replay). "offset" is
// where in the session's output the replay starts; "gap" is true when the browser is further
// behind than the tail reaches: it then gets the whole tail, and offset tells it where that is.
//
// What does not change: who may type. Only the session's requester can take it over, through the
// same authenticated route as the first connection, into a window that is still active (a window
// that ends takes its sessions with it, attached or not). A connection that comes while another is
// still attached replaces it: the server often learns of a dead socket later than the browser does.
// Every takeover leaves an audit row.
//
// A browser that closes on purpose (a normal closure: the pane was closed, the page said goodbye)
// ends its shell at once, as before. A shell that nobody comes back to ends when the grace runs
// out, with reason client_closed and detail "detached".
//
// While detached the session keeps reading, recording and capturing output but does not
// acknowledge it, so the Edge's flow control (edgeproto.TermWindow) stops the shell before it runs
// past the tail. The tunnel between server and Edge is a different leg and is not covered here:
// the Edge still ends the shell when its tunnel drops.

const (
	defaultReattachGrace = 60 * time.Second
	// replayBytes is how much output a session keeps for a browser that comes back: what was on its
	// way to the lost socket plus the window the Edge may still send while nobody is attached.
	replayBytes = 1 << 20
	// replayChunk is the largest frame a replay is sent in.
	replayChunk = 32 << 10

	auditResume = "terminal.resume"

	// reasonResumeGone answers a resume for a session that is not there to take over: it ended, it
	// is another person's, or it is not in this window. One reason for all three, so the answer
	// tells nothing about sessions of others.
	reasonResumeGone = "resume_gone"
	// reasonReplaced is told to a connection whose session another connection took over.
	reasonReplaced = "replaced"
	// detailDetached is the detail of client_closed when the grace ran out.
	detailDetached = "detached"
)

var errNoBrowser = errors.New("no browser attached")

// replay is the tail of a session's output: the last replayBytes of it, and where that tail sits
// in the whole. The zero value is ready to use.
type replay struct {
	buf []byte // the last bytes of the output, at most replayBytes
	end int64  // bytes of output ever added
}

// add appends output, dropping the oldest bytes beyond replayBytes.
func (r *replay) add(p []byte) {
	r.end += int64(len(p))
	p = p[max(0, len(p)-replayBytes):]
	if drop := len(r.buf) + len(p) - replayBytes; drop > 0 {
		r.buf = r.buf[:copy(r.buf, r.buf[drop:])]
	}
	r.buf = append(r.buf, p...)
}

// from returns the output after the first `received` bytes and the offset it starts at. gap is
// true when that point is no longer in the tail (or received is not a count this session could
// have sent: negative, or more than end); the whole tail is returned then, with the offset of its
// first byte. Without a gap the offset is received itself. The result is only valid until the
// next add.
func (r *replay) from(received int64) (tail []byte, offset int64, gap bool) {
	start := r.end - int64(len(r.buf))
	if received < 0 || received < start || received > r.end {
		return r.buf, start, true
	}
	return r.buf[received-start:], received, false
}

// attachReq is a browser connection asking to take a running session over.
type attachReq struct {
	conn       *websocket.Conn
	received   int64 // bytes of output the browser already has
	cols, rows int   // the browser's terminal size now
}

// resumeSeconds is the grace a browser is told in the ready frame; 0 says reattaching is off.
func (m *Module) resumeSeconds() int {
	if m.opts.ReattachGrace <= 0 {
		return 0
	}
	return int(m.opts.ReattachGrace.Seconds())
}

// resume hands a new connection to the running session it asks for. The session's own goroutine
// does the rest (reattach); this returns as soon as it has taken the connection or refused it.
func (m *Module) resume(ctx context.Context, conn *websocket.Conn, user auth.User, windowID, sessionID, received int64, cols, rows int) {
	ls := m.liveSessionOf(sessionID)
	if ls == nil || ls.windowID != windowID || ls.userID != user.ID || m.opts.ReattachGrace <= 0 {
		deny(conn, reasonResumeGone, "")
		return
	}
	wait := time.NewTimer(writeTimeout)
	defer wait.Stop()
	select {
	case ls.attach <- attachReq{conn: conn, received: received, cols: cols, rows: rows}:
	case <-ls.done:
		deny(conn, reasonResumeGone, "")
	case <-wait.C: // still opening, or busy ending
		deny(conn, reasonResumeGone, "")
	case <-ctx.Done():
		_ = conn.CloseNow()
	}
}

// lostNotLeft says whether a failed read of the browser's connection is a connection that was
// lost, which the session waits out, rather than a browser that closed on purpose.
func (s *session) lostNotLeft(err error) bool {
	return s.m.opts.ReattachGrace > 0 && websocket.CloseStatus(err) != websocket.StatusNormalClosure
}

// detach lets go of the browser's connection and starts the grace. Calling it while detached does
// nothing.
func (s *session) detach(grace *time.Timer) {
	if s.conn == nil {
		return
	}
	_ = s.conn.CloseNow()
	s.lost, s.conn = s.conn, nil
	s.detachedAt = time.Now()
	grace.Reset(s.m.opts.ReattachGrace)
	s.m.log.Info("terminal browser lost, waiting", "session", s.id, "grace", s.m.opts.ReattachGrace)
}

// reattach makes req's connection the session's. It runs on the session's goroutine. True when
// the connection is now the session's and needs a reader; false when it failed on the way, in
// which case the session is detached (again) and the grace runs.
//
// In order:
//  1. A connection still attached is told reasonReplaced and closed (deny); the grace is stopped
//     and detachedAt cleared, remembering for how long the session was detached (0 on a takeover
//     of an attached session).
//  2. s.conn = req.conn. The ready frame is sent: the same fields as announce, plus
//     "resumed": true and "offset", "gap" from s.tail.from(req.received). The window is read
//     again like announce does (getWindow, falling back to s.win).
//  3. The missed output (the tail from step 2) is sent as binary frames of at most replayChunk
//     bytes.
//  4. The output held back while detached is acknowledged in one call (s.stream.Ack(ctx, s.held))
//     and s.held is zeroed. An Ack error is ignored, as in fromStream.
//  5. A size that differs from s.cols, s.rows (after clampSize) is applied as fromBrowser does for
//     a resize frame: stream.Resize, s.cols/s.rows, s.rec.resize. A Resize error is logged and
//     otherwise ignored here: the next read of the stream says how it ended.
//  6. The audit row: action auditResume, actor s.user.Username, target target(s.id), detail
//     {"window_id", "device", "device_id", "detached_seconds" (whole seconds), "gap",
//     "replayed_bytes", "replaced" (true when step 1 closed a connection)}, written with its own
//     endTimeout deadline detached from ctx; a failure is logged, never returned.
//
// If sending in step 2 or 3 fails, the new connection is lost too: s.detach(grace) and return
// false (no audit row, nothing acknowledged; s.held stays).
func (s *session) reattach(ctx context.Context, req attachReq, grace *time.Timer) bool {
	replaced := s.conn != nil
	detachedSeconds := 0
	if replaced {
		deny(s.conn, reasonReplaced, "")
	} else {
		detachedSeconds = int(time.Since(s.detachedAt).Seconds())
	}
	grace.Stop()
	s.detachedAt = time.Time{}
	s.conn, s.lost = req.conn, nil

	tail, offset, gap := s.tail.from(req.received)
	win, err := getWindow(ctx, s.m.pool, s.win.ID)
	if err != nil {
		win = s.win
	}
	ready, _ := json.Marshal(map[string]any{
		"type": "ready", "session_id": s.id, "window": s.m.present(ctx, win, s.user),
		"idle_timeout_seconds": int(s.m.opts.IdleTimeout.Seconds()),
		"resume_seconds":       s.m.resumeSeconds(),
		"resumed":              true, "offset": offset, "gap": gap,
	})
	if err := s.send(websocket.MessageText, ready); err != nil {
		s.detach(grace)
		return false
	}
	for rest := tail; len(rest) > 0; {
		n := min(len(rest), replayChunk)
		if err := s.send(websocket.MessageBinary, rest[:n]); err != nil {
			s.detach(grace)
			return false
		}
		rest = rest[n:]
	}
	if s.held > 0 {
		_ = s.stream.Ack(ctx, s.held)
		s.held = 0
	}
	cols, rows := clampSize(req.cols, req.rows)
	if cols != s.cols || rows != s.rows {
		if err := s.stream.Resize(ctx, cols, rows); err != nil {
			s.m.log.Warn("resize resumed terminal", "session", s.id, "error", err)
		} else {
			s.cols, s.rows = cols, rows
			s.rec.resize(cols, rows)
		}
	}

	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if err := auth.AuditDetailIn(auditCtx, s.m.pool, s.user.Username, auditResume, target(s.id), map[string]any{
		"window_id": s.win.ID, "device": s.win.DeviceName, "device_id": s.win.DeviceID,
		"detached_seconds": detachedSeconds, "gap": gap, "replayed_bytes": len(tail), "replaced": replaced,
	}); err != nil {
		s.m.log.Error("audit terminal resume", "session", s.id, "error", err)
	}
	return true
}
