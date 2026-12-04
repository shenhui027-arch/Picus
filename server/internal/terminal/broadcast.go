package terminal

import (
	"context"
	"strconv"

	"picus/internal/auth"
)

// # Broadcast input
//
// In the console a tab may send what is typed in one pane to all its panes. Each pane is its own
// session here, so nothing changes about who may type where: every keystroke still arrives on the
// socket of a session its requester opened in an approved window. What the platform adds is a
// trace. The console tells each session of the tab when broadcasting starts and stops, with a
// text frame
//
//	{"type":"broadcast","on":true,"panes":3}
//
// and the session keeps it twice: a line in its recording (see recording.go), so a replay shows
// which stretch of output answered keys typed for several shells at once, and a row in the audit
// log, which is there whether or not the window is recorded.
//
// The frame is the console's word. It widens nothing and is not relied on for anything but the
// trace, so a client that leaves it out gains nothing it could not do by typing fast.

const (
	auditBroadcast = "terminal.broadcast"
	// maxBroadcastMarks is how many changes of one session are kept. Past it the session's trace
	// stops growing: the console sends one frame per toggle, so only a client gone wrong gets here.
	maxBroadcastMarks = 64
	// maxBroadcastPanes is the most panes a frame may claim (a window holds edgeproto.TermMaxPerWindow
	// shells; a tab may later span windows). A larger or non-positive count is recorded as 0: unknown.
	maxBroadcastPanes = 64
)

// markBroadcast is called for a "broadcast" frame of the session's browser. on is nil when the
// frame did not say.
//
// It keeps a change of state and ignores everything else: a frame without "on", a frame that
// repeats the current state (a session starts with broadcast off), and any frame after
// maxBroadcastMarks changes. For a change it
//   - remembers the new state and counts the change,
//   - adds the recording line (recorder.broadcast; a nil recorder keeps nothing),
//   - writes the audit row: action auditBroadcast, actor the session's user, target
//     windowTarget(s.win.ID), detail {"session": s.id, "on": on, "panes": panes} with panes
//     clamped as maxBroadcastPanes says.
//
// The audit row is written with its own short deadline (endTimeout, detached from ctx like
// traceRefusal) and a failure is logged, never returned: the trace must not end a shell.
// markBroadcast runs on the session's own goroutine (fromBrowser), so it needs no lock.
func (s *session) markBroadcast(ctx context.Context, on *bool, panes int) {
	if on == nil || *on == s.broadcasting || s.broadcastMarks >= maxBroadcastMarks {
		return
	}
	s.broadcasting = *on
	s.broadcastMarks++
	s.rec.broadcast(*on)
	if panes < 1 || panes > maxBroadcastPanes {
		panes = 0
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if err := auth.AuditDetailIn(ctx, s.m.pool, s.user.Username, auditBroadcast, windowTarget(s.win.ID),
		map[string]any{"session": s.id, "on": *on, "panes": panes}); err != nil {
		s.m.log.Error("audit terminal broadcast", "session", s.id, "error", err)
	}
}

// broadcast adds the line of a change: [<ms>,"b","on"] or [<ms>,"b","off"]. Like resize it does
// not count against the recording's size limit and is flushed with the next chunk.
func (r *recorder) broadcast(on bool) {
	if r == nil {
		return
	}
	state := "off"
	if on {
		state = "on"
	}
	r.buf = append(r.buf, '[')
	r.buf = strconv.AppendInt(r.buf, r.offset(), 10)
	r.buf = append(r.buf, `,"b","`...)
	r.buf = append(r.buf, state...)
	r.buf = append(r.buf, '"', ']', '\n')
}
