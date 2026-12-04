package terminal

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changes"
	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// Why a session ended (terminal_sessions.end_reason, and "reason" of the end frame), and why the
// browser got no session at all.
const (
	reasonExit             = "exit"
	reasonClientClosed     = "client_closed"
	reasonIdleTimeout      = "idle_timeout"
	reasonWindowExpired    = "window_expired"
	reasonWindowEnded      = "window_ended" // the window was ended early; the detail says why
	reasonTerminated       = "terminated"
	reasonEdgeClosed       = "edge_closed"
	reasonEdgeDisconnected = "edge_disconnected"
	reasonEdgeRefused      = "edge_refused"
	reasonRecordingLimit   = "recording_limit"
	reasonRecordingFailed  = "recording_failed"
	reasonServerStopped    = "server_stopped"
	reasonInternal         = "internal"

	reasonNotFound        = "not_found"
	reasonNotRequester    = "terminal_not_requester"
	reasonWindowNotActive = "window_not_active"
	reasonDeviceOffline   = "device_offline"
	reasonRequestNotSent  = "request_not_sent"
	reasonEdgeOutdated    = "edge_outdated"   // the Edge cannot open terminals; nothing was sent
	reasonServerOutdated  = "server_outdated" // no protocol version in common; nothing was sent
	reasonNotEnabled      = "not_enabled_on_device"
	reasonScopeChanged    = "scope_changed"
	reasonWindowFull      = "window_full"
	reasonTooMany         = "too_many_sessions"

	actorSystem = "system"
)

const (
	readLimit    = 64 << 10 // largest frame the browser may send
	writeTimeout = 10 * time.Second
)

// session is one terminal, from the Edge's shell to the stored end. Its connection handler's
// goroutine runs everything; two helper goroutines only read (the browser's frames, the shell's
// output) and hand what they read over, so the handler is the only writer to the stream.
type session struct {
	m    *Module
	conn *websocket.Conn
	user auth.User
	win  Window

	id         int64
	startedAt  time.Time
	loginUser  string
	shell      string
	cols, rows int

	lw  *liveWindow
	ls  *liveSession
	rec *recorder // nil when the window is not recorded
	// broadcasting and broadcastMarks: see broadcast.go.
	broadcasting   bool
	broadcastMarks int
	stream         devices.TerminalStream
	capture        func([]byte) // nil input closes the capture and drains pending writes

	// Reattaching (reattach.go). conn is nil while no browser is attached; tail is the end of the
	// output for a browser that comes back; held counts output the Edge was not yet told about,
	// which keeps a detached shell from running further than the tail reaches.
	tail       replay
	held       int
	detachedAt time.Time
	lost       *websocket.Conn // the connection let go of last, while detached
}

type inMsg struct {
	conn   *websocket.Conn // the connection it was read from
	binary bool
	data   []byte
	err    error
}

type outMsg struct {
	data []byte
	err  error
}

// serve runs one connection: it refuses it with an end frame or runs a session to its end.
func (m *Module) serve(ctx context.Context, conn *websocket.Conn, user auth.User, windowID int64, cols, rows int) {
	if !m.enter() {
		deny(conn, reasonServerStopped, "")
		return
	}
	defer m.wg.Done()
	s := m.start(ctx, conn, user, windowID, cols, rows)
	if s == nil {
		return
	}
	if s.announce(ctx) {
		s.run(ctx)
	}
}

// start checks the window and reserves the session's row, asks the Edge for the shell, and returns
// the running session. It answers a refusal or an end itself and returns nil.
//
// The order is what keeps a shell from running unaccounted for: the row (status opening) commits
// before term.open is sent, under the window's row lock, which ending a window takes too. So a
// window ended first refuses the reservation, and a reservation made first is seen by the end,
// which cancels the opening; every term.open that leaves the server has a row, and is ended
// through it whatever the Edge answers.
func (m *Module) start(ctx context.Context, conn *websocket.Conn, user auth.User, windowID int64, cols, rows int) *session {
	win, err := getWindow(ctx, m.pool, windowID)
	switch {
	case errors.Is(err, errNoWindow) || (err == nil && !mayView(win, user)):
		deny(conn, reasonNotFound, "")
		return nil
	case err != nil:
		m.log.Error("read terminal window", "window", windowID, "error", err)
		deny(conn, reasonInternal, "")
		return nil
	case win.UserID != user.ID:
		deny(conn, reasonNotRequester, "")
		return nil
	case !win.active():
		deny(conn, reasonWindowNotActive, "")
		return nil
	}
	// From here on the requester asked for an active window. A refusal is traced in the audit log.
	refuse := func(reason, detail string) *session {
		m.traceRefusal(ctx, user, windowID, reason, map[string]any{"detail": detail})
		deny(conn, reason, detail)
		return nil
	}
	s := &session{m: m, conn: conn, user: user, win: win, loginUser: win.LoginUser, shell: win.Shell, cols: cols, rows: rows}
	why, err := m.reserve(ctx, s)
	if err != nil {
		m.log.Error("reserve terminal session", "window", windowID, "error", err)
		return refuse(reasonInternal, "")
	}
	if why != "" {
		if why == reasonScopeChanged || why == reasonNotEnabled {
			// What the approver saw is what runs: a machine reconfigured since needs a new approval.
			m.voidQuietly(ctx, windowID, windowScopeChanged)
		}
		return refuse(why, "")
	}
	if win.Recorded {
		s.rec = newRecorder(m.pool, s.id, m.opts.RecordingMaxBytes, cols, rows)
	}
	if !s.open(ctx) {
		return nil
	}
	return s
}

// reserve checks, under the window's row lock and the device's lock, that the window may take one
// more session now, and stores its row as opening and registers it. "" when it did, else the
// refusal; nothing is stored then.
func (m *Module) reserve(ctx context.Context, s *session) (string, error) {
	// What other modules know is read first, outside the transaction.
	users, err := m.users.Users(ctx)
	if err != nil {
		return "", err
	}
	devs, err := m.devs.Devices(ctx)
	if err != nil {
		return "", err
	}
	// The request is approved and in time; an end after this look is caught by the window's row,
	// which the transaction locks (and which uses no other connection while it holds the lock).
	usable := true
	if _, err := m.acts.TerminalWindow(ctx, s.win.ID, s.user); err != nil {
		var refusal *actions.Error
		if !errors.As(err, &refusal) {
			return "", err
		}
		usable = false
	}
	win, why := s.win, ""
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		active, _, _, err := transferAllowance(ctx, tx, win.ID) // takes the row lock
		if err != nil {
			return err
		}
		if !active {
			why = reasonWindowNotActive
			return nil
		}
		// Two windows of one device must not both take its last place.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('picus.terminal.device', $1))`, win.DeviceID); err != nil {
			return fmt.Errorf("lock device: %w", err)
		}
		if !usable {
			why = reasonWindowNotActive
			return nil
		}
		if !userMayUse(users, s.user.ID) {
			why = reasonWindowNotActive // the watcher ends the window
			return nil
		}
		dev, found := findDevice(devs, win.DeviceID)
		if !found || dev.Status != "online" {
			why = reasonDeviceOffline
			return nil
		}
		if why = scopeProblem(win, dev.Facts.Terminal); why != "" {
			return nil
		}
		remaining := int(math.Ceil(time.Until(win.ExpiresAt).Seconds()))
		if remaining <= 0 {
			why = reasonWindowNotActive
			return nil
		}
		inWindow, onDevice, err := sessionCounts(ctx, tx, win.ID, win.DeviceID)
		if err != nil {
			return err
		}
		switch {
		case inWindow >= edgeproto.TermMaxPerWindow:
			why = reasonWindowFull
			return nil
		case onDevice >= edgeproto.TermMaxSessions:
			why = reasonTooMany
			return nil
		}
		if s.id, s.startedAt, err = insertSession(ctx, tx, newSession{
			requestID: win.ID, deviceID: win.DeviceID, userID: s.user.ID, maxSeconds: int64(remaining),
			deviceName: win.DeviceName, username: s.user.Username, displayName: s.user.DisplayName,
			approvedBy: win.ApprovedBy, approvedByID: win.ApprovedByID, reason: win.Reason,
			loginUser: win.LoginUser, shell: win.Shell, cols: s.cols, rows: s.rows,
		}); err != nil {
			return err
		}
		s.lw, s.ls, why = m.registerSession(win, s.id)
		if why != "" {
			return errRefused // rolls the row back
		}
		return nil
	})
	if errors.Is(err, errRefused) {
		return why, nil
	}
	if err != nil && s.ls != nil {
		m.sessionGone(s.lw, s.id)
		s.lw, s.ls = nil, nil
	}
	return why, err
}

var errRefused = errors.New("refused")

// open asks the Edge for the shell of a reserved session. True when it runs; otherwise the session
// was ended and the browser told.
func (s *session) open(ctx context.Context) bool {
	m := s.m
	// A window that ended, ran out or a server that stops before term.open goes out takes the
	// session with it, unsent.
	if e, over := s.overBeforeShell(); over {
		s.finish(ctx, e)
		return false
	}
	openCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	opening := make(chan struct{})
	go func() { // nor does it wait out the Edge's answer
		select {
		case <-m.stop:
			cancel()
		case <-s.lw.ended:
			cancel()
		case <-opening:
		}
	}()
	req := edgeproto.TermOpen{
		Cols: s.cols, Rows: s.rows, Window: strconv.FormatInt(s.win.ID, 10),
		RemainingSeconds: max(int(math.Ceil(time.Until(s.win.ExpiresAt).Seconds())), 1),
		User:             s.win.LoginUser, Shell: s.win.Shell,
	}
	if s.win.changeID != nil && m.changes != nil {
		req.CaptureNonce = rand.Text()
	}
	if s.win.Root {
		req.Root = &edgeproto.RootGrant{
			Window:    req.Window,
			Session:   strconv.FormatInt(s.id, 10),
			Requester: s.user.Username,
			ExpiresAt: s.win.ExpiresAt.Unix(),
		}
	}
	stream, started, err := m.devs.OpenTerminal(openCtx, s.win.DeviceID, req)
	close(opening)

	var closed *devices.TerminalClosed
	switch {
	case err == nil:
	case errors.Is(err, devices.ErrEdgeOutdated):
		s.refused(ctx, ended{reason: reasonEdgeOutdated})
		return false
	case errors.Is(err, devices.ErrServerOutdated):
		s.refused(ctx, ended{reason: reasonServerOutdated})
		return false
	case errors.Is(err, devices.ErrRequestNotSent):
		e := ended{reason: reasonRequestNotSent}
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			e.detail = "timeout"
		case errors.Is(err, context.Canceled):
			e.detail = "cancelled"
		}
		s.refused(ctx, e)
		return false
	case errors.As(err, &closed) || errors.Is(err, devices.ErrNotConnected):
		// The Edge said no, or the frame never left: no shell started, the place is free again.
		s.refused(ctx, m.refusal(closed))
		return false
	default:
		// A shell may have started; the devices module told the Edge to close it where it could.
		s.finish(ctx, s.uncertain(err))
		return false
	}
	s.stream = stream
	if req.CaptureNonce != "" {
		nonce := ""
		if started.Capture == "bash" {
			nonce = req.CaptureNonce
		}
		s.capture = s.changeCapture(ctx, nonce)
	}
	if s.win.Root && !started.Root {
		stream.Close()
		s.finish(ctx, ended{reason: reasonEdgeRefused, detail: edgeproto.TermReasonRootUnavailable})
		return false
	}
	if e, over := s.overBeforeShell(); over { // the end came while the Edge answered
		stream.Close()
		s.finish(ctx, e)
		return false
	}
	if started.User != "" {
		s.loginUser = started.User
	}
	if started.Shell != "" {
		s.shell = started.Shell
	}
	writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancelWrite()
	activated := false
	err = pgx.BeginFunc(writeCtx, m.pool, func(tx pgx.Tx) error {
		var err error
		if activated, err = activateSession(writeCtx, tx, s.id, s.loginUser, s.shell); err != nil || !activated {
			return err
		}
		return auth.AuditDetailIn(writeCtx, tx, s.user.Username, "terminal.open", target(s.id), map[string]any{
			"device": s.win.DeviceName, "device_id": s.win.DeviceID, "window_id": s.win.ID, "approved_by": s.win.ApprovedBy,
			"login_user": s.loginUser, "recorded": s.win.Recorded,
		})
	})
	if err != nil || !activated {
		if err != nil {
			m.log.Error("store opened terminal session", "session", s.id, "error", err)
		}
		stream.Close()
		s.finish(ctx, ended{reason: reasonInternal})
		return false
	}
	return true
}

// overBeforeShell says whether the session must end before its shell runs, and how.
func (s *session) overBeforeShell() (ended, bool) {
	select {
	case <-s.lw.ended:
		return ended{reason: reasonWindowEnded, detail: s.lw.reason, by: s.lw.by}, true
	case <-s.m.stop:
		return ended{reason: reasonServerStopped}, true
	default:
	}
	if !time.Now().Before(s.win.ExpiresAt) {
		return ended{reason: reasonWindowExpired}, true
	}
	return ended{}, false
}

// refusal names an Edge's refusal (closed nil: no tunnel) with the codes the browser has words
// for; the others are edge_refused with the Edge's code as the detail.
func (m *Module) refusal(closed *devices.TerminalClosed) ended {
	if closed == nil {
		return ended{reason: reasonDeviceOffline}
	}
	switch closed.Reason {
	case edgeproto.TermReasonScopeChanged:
		return ended{reason: reasonScopeChanged}
	case edgeproto.TermReasonTooMany:
		return ended{reason: reasonTooMany}
	case edgeproto.TermReasonWindowFull:
		return ended{reason: reasonWindowFull}
	case edgeproto.TermReasonWindowExpired, edgeproto.TermReasonRootExpired:
		return ended{reason: reasonWindowNotActive}
	}
	return ended{reason: reasonEdgeRefused, detail: closed.Reason}
}

// uncertain names an opening that ended without the Edge's answer.
func (s *session) uncertain(err error) ended {
	switch {
	case errors.Is(err, context.Canceled):
		if e, over := s.overBeforeShell(); over {
			return e
		}
		return ended{reason: reasonServerStopped}
	case errors.Is(err, context.DeadlineExceeded):
		return ended{reason: reasonEdgeRefused, detail: "no_answer"}
	case errors.Is(err, devices.ErrDisconnected):
		return ended{reason: reasonEdgeDisconnected}
	}
	s.m.log.Warn("open terminal on device", "device", s.win.DeviceID, "error", err)
	return ended{reason: reasonEdgeRefused, detail: "error"}
}

// refused ends a reserved session whose shell did not start and records the failed opening.
// An Edge that says the scope changed ends the window too.
func (s *session) refused(ctx context.Context, e ended) {
	m := s.m
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	e.by = actorSystem
	err := pgx.BeginFunc(writeCtx, m.pool, func(tx pgx.Tx) error {
		if _, _, err := endSession(writeCtx, tx, s.id, e); err != nil {
			return err
		}
		return auth.AuditDetailIn(writeCtx, tx, s.user.Username, "terminal.open_failed", windowTarget(s.win.ID),
			refusalDetail(e.reason, map[string]any{"detail": e.detail, "session_id": s.id}))
	})
	if err != nil {
		m.log.Error("store refused terminal session", "session", s.id, "error", err)
	}
	m.sessionGone(s.lw, s.id)
	if e.reason == reasonScopeChanged {
		m.voidQuietly(ctx, s.win.ID, windowScopeChanged)
	}
	deny(s.conn, e.reason, e.detail)
}

// traceRefusal leaves a mark that a person tried to open a terminal in their window and why it did
// not work.
func (m *Module) traceRefusal(ctx context.Context, user auth.User, windowID int64, reason string, extra map[string]any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if err := auth.AuditDetailIn(ctx, m.pool, user.Username, "terminal.open_failed", windowTarget(windowID), refusalDetail(reason, extra)); err != nil {
		m.log.Error("audit terminal refusal", "window", windowID, "error", err)
	}
}

func refusalDetail(reason string, extra map[string]any) map[string]any {
	info := map[string]any{"reason": reason}
	for k, v := range extra {
		if v != "" {
			info[k] = v
		}
	}
	return info
}

// announce tells the browser the shell runs. False when the session ended instead.
func (s *session) announce(ctx context.Context) bool {
	win, err := getWindow(ctx, s.m.pool, s.win.ID)
	if err != nil {
		win = s.win
	}
	ready, _ := json.Marshal(map[string]any{
		"type": "ready", "session_id": s.id, "window": s.m.present(ctx, win, s.user),
		"idle_timeout_seconds": int(s.m.opts.IdleTimeout.Seconds()),
		"resume_seconds":       s.m.resumeSeconds(),
	})
	if err := s.send(websocket.MessageText, ready); err != nil {
		s.stream.Close()
		s.finish(ctx, ended{reason: reasonClientClosed})
		return false
	}
	return true
}

// run is the session: it waits for whatever happens first and ends the session with that.
func (s *session) run(ctx context.Context) {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The browser's reads end when the connection closes, not by a context: cancelling one would
	// drop the connection before the end frame is sent.
	rctx := context.WithoutCancel(ctx)
	in := make(chan inMsg)
	out := make(chan outMsg)
	quit := make(chan struct{})
	var readers sync.WaitGroup
	// One reader per browser connection: the first one's, and each that takes the session over
	// later. It is always started from this goroutine, which is also the one that waits for them.
	readBrowser := func(conn *websocket.Conn) {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				typ, data, err := conn.Read(rctx)
				select {
				case in <- inMsg{conn: conn, binary: typ == websocket.MessageBinary, data: data, err: err}:
				case <-quit:
					return
				}
				if err != nil {
					return
				}
			}
		}()
	}
	readBrowser(s.conn)
	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			data, err := s.stream.Read(sctx)
			select {
			case out <- outMsg{data: data, err: err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	e := s.loop(sctx, in, out, readBrowser)
	close(quit)
	cancel()
	s.stream.Close()
	s.finish(ctx, e)
	readers.Wait()
}

// loop returns how the session ended: the first of its causes to happen.
func (s *session) loop(ctx context.Context, in <-chan inMsg, out <-chan outMsg, readBrowser func(*websocket.Conn)) ended {
	m := s.m
	expiry := time.NewTimer(time.Until(s.win.ExpiresAt))
	defer expiry.Stop()
	// Runs only while no browser is attached (detach starts it, reattach stops it).
	grace := time.NewTimer(time.Hour)
	grace.Stop()
	defer grace.Stop()
	idle := time.NewTimer(m.opts.IdleTimeout)
	defer idle.Stop()
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()
	for {
		select {
		case <-ctx.Done(): // the server's request context ends at shutdown, before Stop is called
			return ended{reason: reasonServerStopped}
		case <-m.stop:
			return ended{reason: reasonServerStopped}
		case <-s.lw.ended:
			return ended{reason: reasonWindowEnded, detail: s.lw.reason, by: s.lw.by}
		case by := <-s.ls.terminate:
			return ended{reason: reasonTerminated, by: by}
		case <-expiry.C:
			return ended{reason: reasonWindowExpired}
		case <-idle.C:
			return ended{reason: reasonIdleTimeout}
		case <-flush.C:
			if err := s.rec.flush(ctx); err != nil {
				m.log.Error("store terminal recording", "session", s.id, "error", err)
				return ended{reason: reasonRecordingFailed}
			}
		case <-grace.C:
			return ended{reason: reasonClientClosed, detail: detailDetached}
		case req := <-s.ls.attach:
			// A session that is being ended is not taken over first.
			select {
			case <-s.lw.ended:
				deny(req.conn, reasonResumeGone, "")
				return ended{reason: reasonWindowEnded, detail: s.lw.reason, by: s.lw.by}
			case by := <-s.ls.terminate:
				deny(req.conn, reasonResumeGone, "")
				return ended{reason: reasonTerminated, by: by}
			default:
			}
			if s.reattach(ctx, req, grace) {
				readBrowser(req.conn)
			}
		case msg := <-in:
			if msg.conn != s.conn {
				// Read from a connection the session has let go of. One case still counts: a write
				// failed first and the session detached, then the read says the browser had closed
				// on purpose. Nobody is coming back to that shell.
				if s.conn == nil && msg.conn == s.lost && msg.err != nil && websocket.CloseStatus(msg.err) == websocket.StatusNormalClosure {
					return ended{reason: reasonClientClosed}
				}
				continue
			}
			if msg.err != nil && s.lostNotLeft(msg.err) {
				s.detach(grace)
				continue
			}
			if e, done := s.fromBrowser(ctx, msg, idle); done {
				return e
			}
		case msg := <-out:
			if e, done := s.fromStream(ctx, msg, grace); done {
				return e
			}
		}
	}
}

// fromBrowser handles one frame: binary is keystrokes, text may be a resize or a broadcast mark
// (broadcast.go). Keystrokes go to the shell and nowhere else.
func (s *session) fromBrowser(ctx context.Context, msg inMsg, idle *time.Timer) (ended, bool) {
	if msg.err != nil {
		return ended{reason: reasonClientClosed}, true
	}
	if msg.binary {
		if len(msg.data) == 0 {
			return ended{}, false
		}
		idle.Reset(s.m.opts.IdleTimeout)
		if err := s.stream.Write(ctx, msg.data); err != nil {
			return s.streamEnd(ctx, err), true
		}
		return ended{}, false
	}
	var frame struct {
		Type  string `json:"type"`
		Cols  int    `json:"cols"`
		Rows  int    `json:"rows"`
		On    *bool  `json:"on"`
		Panes int    `json:"panes"`
	}
	if json.Unmarshal(msg.data, &frame) != nil {
		return ended{}, false
	}
	if frame.Type == "broadcast" {
		s.markBroadcast(ctx, frame.On, frame.Panes)
		return ended{}, false
	}
	if frame.Type != "resize" || frame.Cols <= 0 || frame.Rows <= 0 {
		return ended{}, false
	}
	cols, rows := clampSize(frame.Cols, frame.Rows)
	if cols == s.cols && rows == s.rows {
		return ended{}, false
	}
	if err := s.stream.Resize(ctx, cols, rows); err != nil {
		return s.streamEnd(ctx, err), true
	}
	s.cols, s.rows = cols, rows
	s.rec.resize(cols, rows)
	return ended{}, false
}

// fromStream handles output: recorded first, then shown, and only then acknowledged, so a browser
// that reads slowly slows the Edge down instead of piling output up here.
//
// With no browser attached the output is still recorded and kept in the tail, but not acknowledged:
// the Edge stops after edgeproto.TermWindow bytes, so the shell waits for the browser to come back
// instead of running past what the tail can replay.
func (s *session) fromStream(ctx context.Context, msg outMsg, grace *time.Timer) (ended, bool) {
	if msg.err != nil {
		return s.streamEnd(ctx, msg.err), true
	}
	if len(msg.data) == 0 {
		return ended{}, false
	}
	if !s.rec.output(msg.data) {
		return ended{reason: reasonRecordingLimit}, true
	}
	if s.capture != nil {
		s.capture(msg.data)
	}
	s.tail.add(msg.data)
	if s.conn != nil {
		if err := s.send(websocket.MessageBinary, msg.data); err != nil {
			if s.m.opts.ReattachGrace <= 0 {
				return ended{reason: reasonClientClosed}, true
			}
			s.detach(grace) // a write that fails is a lost connection too
		}
	}
	if s.conn == nil {
		s.held += len(msg.data)
	} else {
		// An acknowledgement fails once the Edge closed the stream (the shell exited); the output it
		// sent before that is still queued, and the next Read says how the stream ended.
		_ = s.stream.Ack(ctx, len(msg.data))
	}
	if s.rec.full() {
		if err := s.rec.flush(ctx); err != nil {
			s.m.log.Error("store terminal recording", "session", s.id, "error", err)
			return ended{reason: reasonRecordingFailed}, true
		}
	}
	return ended{}, false
}

// streamEnd turns an error of the stream into the end of the session.
func (s *session) streamEnd(ctx context.Context, err error) ended {
	var closed *devices.TerminalClosed
	switch {
	case ctx.Err() != nil:
		return ended{reason: reasonServerStopped}
	case errors.As(err, &closed):
		switch closed.Reason {
		case edgeproto.TermReasonExit:
			e := ended{reason: reasonExit}
			if closed.ExitCode != nil {
				e.detail = strconv.Itoa(*closed.ExitCode)
			}
			return e
		case edgeproto.TermReasonWindowExpired, edgeproto.TermReasonRootExpired:
			return ended{reason: reasonWindowExpired}
		}
		return ended{reason: reasonEdgeClosed, detail: closed.Reason}
	case errors.Is(err, devices.ErrDisconnected):
		return ended{reason: reasonEdgeDisconnected}
	}
	return ended{reason: reasonEdgeClosed, detail: "error"}
}

func (s *session) send(typ websocket.MessageType, data []byte) error {
	if s.conn == nil {
		return errNoBrowser
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return s.conn.Write(ctx, typ, data)
}

// finish stores the session's end and, after a shell exits, ends its window if empty. It then
// tells the browser and closes the connection. The writes can outlive the request's context.
func (s *session) finish(ctx context.Context, e ended) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if err := s.rec.flush(writeCtx); err != nil {
		s.m.log.Error("store terminal recording", "session", s.id, "error", err)
	}
	e.recordingBytes = s.rec.size()
	e.loginUser, e.shell = s.loginUser, s.shell
	err := pgx.BeginFunc(writeCtx, s.m.pool, func(tx pgx.Tx) error {
		return finishIn(writeCtx, tx, s.id, s.win.ID, s.win.DeviceID, s.win.DeviceName, s.user.Username, e)
	})
	if err != nil {
		// The row stays active until the next start marks it interrupted.
		s.m.log.Error("store end of terminal session", "session", s.id, "reason", e.reason, "error", err)
	}
	if s.capture != nil {
		s.capture(nil)
	}
	s.m.sessionGone(s.lw, s.id)
	if err == nil && e.reason == reasonExit {
		s.m.endWindowWhenEmpty(ctx, s.win.ID, s.user.Username)
	}
	deny(s.conn, e.reason, e.detail)
}

func (s *session) changeCapture(ctx context.Context, nonce string) func([]byte) {
	changeID := *s.win.changeID
	return s.captureChanges(ctx, nonce, endTimeout, func(ctx context.Context, events []changes.Event) error {
		return s.m.changes.Append(ctx, changeID, s.win.ID, s.id, s.win.DeviceID, events)
	})
}

// captureChanges runs database writes off the terminal output path. Feed emits at most
// MaxEventsPerSession+1 events and Close at most one more, so enqueuing cannot block.
func (s *session) captureChanges(ctx context.Context, nonce string, flushTimeout time.Duration, write func(context.Context, []changes.Event) error) func([]byte) {
	parser := changes.NewParser(nonce)
	pending := make(chan []changes.Event, changes.MaxEventsPerSession+2)
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	changeID := *s.win.changeID
	retry := func(ctx context.Context, events []changes.Event) error {
		var err error
		for attempt := range 3 {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(attempt) * 20 * time.Millisecond):
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			writeCtx, stop := context.WithTimeout(ctx, endTimeout)
			err = write(writeCtx, events)
			stop()
			if err == nil {
				return nil
			}
		}
		return err
	}
	// A final gap write may outlive the session handler after the flush deadline.
	s.m.wg.Add(1)
	go func() {
		defer s.m.wg.Done()
		defer close(done)
		var gaps []changes.Event
		for events := range pending {
			for n := len(pending); n > 0; n-- {
				events = append(events, (<-pending)...)
			}
			batch := events
			if len(gaps) > 0 {
				batch = append(gaps, events...)
			}
			err := retry(ctx, batch)
			if err == nil {
				gaps = nil
				continue
			}
			reason := changes.GapWriteFailed
			if ctx.Err() != nil {
				// The in-flight write may have committed. Use a separate marker for the
				// queued tail so a conflict on the in-flight seq cannot hide that loss.
				reason = changes.GapFlushTimeout
			}
			first, last := events[0], events[len(events)-1]
			end := last.StartedAt
			if last.EndedAt != nil {
				end = *last.EndedAt
			}
			gaps = append(gaps, changes.Event{Seq: first.Seq, Kind: changes.KindGap, Gap: reason, StartedAt: first.StartedAt, EndedAt: &end})
			s.m.log.Error("terminal change capture gap", "session", s.id, "change", changeID, "gap", reason,
				"first_seq", first.Seq, "last_seq", last.Seq, "started_at", first.StartedAt, "ended_at", end, "error", err)
		}
		if len(gaps) > 0 {
			finalCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
			defer stop()
			if err := retry(finalCtx, gaps); err != nil {
				// If the database is still unavailable, only the logs can record the loss.
				s.m.log.Error("store final terminal change gaps", "session", s.id, "change", changeID, "error", err)
			}
		}
	}()
	return func(data []byte) {
		now := time.Now()
		if data != nil {
			if events := parser.Feed(data, now); len(events) != 0 {
				pending <- events
			}
			return
		}
		if events := parser.Close(now); len(events) != 0 {
			pending <- events
		}
		close(pending)
		timer := time.NewTimer(flushTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
		cancel()
	}
}

// finishIn ends a session inside tx: its row and the audit row. When someone else already ended
// the session it does nothing.
func finishIn(ctx context.Context, tx pgx.Tx, id, windowID, deviceID int64, deviceName, username string, e ended) error {
	if e.by == "" {
		e.by = actorSystem
		if e.reason == reasonExit || e.reason == reasonClientClosed {
			e.by = username
		}
	}
	duration, ok, err := endSession(ctx, tx, id, e)
	if err != nil || !ok {
		return err
	}
	detail := map[string]any{"device": deviceName, "device_id": deviceID, "window_id": windowID, "requested_by": username,
		"reason": e.reason, "duration_seconds": duration, "recording_bytes": e.recordingBytes}
	if e.detail != "" {
		detail["detail"] = e.detail
	}
	action := "terminal.end"
	if e.reason == reasonTerminated {
		action = "terminal.terminate"
	}
	return auth.AuditDetailIn(ctx, tx, e.by, action, "terminal_session:"+strconv.FormatInt(id, 10), detail)
}

// deny tells the browser why there is no (more) terminal, and closes the connection.
func deny(conn *websocket.Conn, reason, detail string) {
	if conn == nil { // the session ended with no browser attached
		return
	}
	msg, _ := json.Marshal(map[string]string{"type": "end", "reason": reason, "detail": detail})
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	_ = conn.Write(ctx, websocket.MessageText, msg) // nothing to do if the browser is gone
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

func clampSize(cols, rows int) (int, int) {
	return min(max(cols, edgeproto.TermMinCols), edgeproto.TermMaxCols), min(max(rows, edgeproto.TermMinRows), edgeproto.TermMaxRows)
}
