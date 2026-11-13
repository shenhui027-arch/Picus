package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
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

	lw     *liveWindow
	ls     *liveSession
	rec    *recorder // nil when the window is not recorded
	stream devices.TerminalStream
}

type inMsg struct {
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

// start checks the window, the device and the limits, gets the Edge to start the shell, and only
// then stores the session. It answers a refusal itself and returns nil.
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
	// From here on the requester asked for an active window. A refusal gives back the place the
	// session would have taken before it is told (closing waits for the browser), and is traced
	// in the audit log.
	var lw *liveWindow
	release := func() {
		if lw != nil {
			m.releaseReservation(lw)
			lw = nil
		}
	}
	refuse := func(reason, detail string) *session {
		release()
		m.traceRefusal(ctx, user, windowID, reason, detail)
		deny(conn, reason, detail)
		return nil
	}
	if _, err := m.acts.TerminalWindow(ctx, windowID, user); err != nil {
		var refusal *actions.Error
		if errors.As(err, &refusal) {
			return refuse(reasonWindowNotActive, "")
		}
		m.log.Error("read terminal request", "window", windowID, "error", err)
		return refuse(reasonInternal, "")
	}
	held, why := m.reserveSession(win)
	if held == nil {
		return refuse(why, "")
	}
	lw = held
	list, err := m.devs.Devices(ctx)
	if err != nil {
		m.log.Error("list devices for terminal", "window", windowID, "error", err)
		return refuse(reasonInternal, "")
	}
	dev, found := findDevice(list, win.DeviceID)
	if !found || dev.Status != "online" {
		return refuse(reasonDeviceOffline, "")
	}
	// What the approver saw is what runs: a machine reconfigured since needs a new approval.
	if problem := scopeProblem(win, dev.Facts.Terminal); problem != "" {
		m.voidQuietly(ctx, windowID, windowScopeChanged)
		return refuse(problem, "")
	}
	remaining := int(math.Ceil(time.Until(win.ExpiresAt).Seconds()))
	if remaining <= 0 {
		return refuse(reasonWindowNotActive, "")
	}

	s := &session{m: m, conn: conn, user: user, win: win, lw: held, loginUser: win.LoginUser, shell: win.Shell, cols: cols, rows: rows}
	openCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	opening := make(chan struct{})
	go func() { // a stopping server or an ending window does not wait out the Edge's answer
		select {
		case <-m.stop:
			cancel()
		case <-held.ended:
			cancel()
		case <-opening:
		}
	}()
	stream, started, err := m.devs.OpenTerminal(openCtx, win.DeviceID, edgeproto.TermOpen{
		Cols: cols, Rows: rows, Window: strconv.FormatInt(windowID, 10), RemainingSeconds: remaining,
		User: win.LoginUser, Shell: win.Shell})
	close(opening)
	if err != nil {
		e := m.openFailure(s, err)
		if e.reason == reasonScopeChanged {
			m.voidQuietly(ctx, windowID, windowScopeChanged)
		}
		return refuse(e.reason, e.detail)
	}
	s.stream = stream
	if started.User != "" {
		s.loginUser = started.User
	}
	if started.Shell != "" {
		s.shell = started.Shell
	}

	// The row commits only while the window is still active; the session is registered right
	// after, and an end of the window in between is seen by the session's first look at lw.ended.
	writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancelWrite()
	active := false
	err = pgx.BeginFunc(writeCtx, m.pool, func(tx pgx.Tx) error {
		var err error
		if active, err = lockActiveWindow(writeCtx, tx, windowID); err != nil || !active {
			return err
		}
		s.id, s.startedAt, err = insertSession(writeCtx, tx, newSession{
			requestID: windowID, deviceID: win.DeviceID, userID: user.ID, maxSeconds: int64(remaining),
			deviceName: win.DeviceName, username: user.Username, displayName: user.DisplayName,
			approvedBy: win.ApprovedBy, approvedByID: win.ApprovedByID, reason: win.Reason,
			loginUser: s.loginUser, shell: s.shell, cols: cols, rows: rows,
		})
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(writeCtx, tx, user.Username, "terminal.open", target(s.id), map[string]any{
			"device": win.DeviceName, "device_id": win.DeviceID, "window_id": windowID, "approved_by": win.ApprovedBy,
			"login_user": s.loginUser, "recorded": win.Recorded,
		})
	})
	if err != nil || !active {
		stream.Close()
		release()
		if err != nil {
			m.log.Error("open terminal session", "window", windowID, "error", err)
			deny(conn, reasonInternal, "")
			return nil
		}
		deny(conn, reasonWindowNotActive, "")
		return nil
	}
	lw = nil // the place is the session's now
	s.ls = m.sessionOpened(held, s.id)
	if win.Recorded {
		s.rec = newRecorder(m.pool, s.id, m.opts.RecordingMaxBytes, cols, rows)
	}
	return s
}

// traceRefusal leaves a mark that a person tried to open an approved terminal and why it did not
// work; no session exists for it.
func (m *Module) traceRefusal(ctx context.Context, user auth.User, windowID int64, reason, detail string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	info := map[string]any{"reason": reason}
	if detail != "" {
		info["detail"] = detail
	}
	if err := auth.AuditDetailIn(ctx, m.pool, user.Username, "terminal.open_failed", windowTarget(windowID), info); err != nil {
		m.log.Error("audit terminal refusal", "window", windowID, "error", err)
	}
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
	})
	if err := s.send(websocket.MessageText, ready); err != nil {
		s.stream.Close()
		s.finish(ctx, ended{reason: reasonClientClosed})
		return false
	}
	return true
}

// openFailure says why the Edge did not give a shell. Reasons the browser has words for stand
// alone; the Edge's other refusals are edge_refused with its code as the detail.
func (m *Module) openFailure(s *session, err error) ended {
	var closed *devices.TerminalClosed
	switch {
	case errors.As(err, &closed):
		switch closed.Reason {
		case edgeproto.TermReasonScopeChanged:
			return ended{reason: reasonScopeChanged}
		case edgeproto.TermReasonTooMany:
			return ended{reason: reasonTooMany}
		case edgeproto.TermReasonWindowFull:
			return ended{reason: reasonWindowFull}
		case edgeproto.TermReasonWindowExpired:
			return ended{reason: reasonWindowNotActive}
		}
		return ended{reason: reasonEdgeRefused, detail: closed.Reason}
	case errors.Is(err, context.Canceled):
		if s.lw.isEnded() {
			return ended{reason: reasonWindowNotActive}
		}
		return ended{reason: reasonServerStopped}
	case errors.Is(err, devices.ErrNotConnected):
		return ended{reason: reasonDeviceOffline}
	case errors.Is(err, context.DeadlineExceeded):
		return ended{reason: reasonEdgeRefused, detail: "no_answer"}
	case errors.Is(err, devices.ErrDisconnected):
		return ended{reason: reasonEdgeDisconnected}
	}
	m.log.Warn("open terminal on device", "device", s.win.DeviceID, "error", err)
	return ended{reason: reasonEdgeRefused, detail: "error"}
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
	readers.Add(2)
	go func() {
		defer readers.Done()
		for {
			typ, data, err := s.conn.Read(rctx)
			select {
			case in <- inMsg{binary: typ == websocket.MessageBinary, data: data, err: err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
		}
	}()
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

	e := s.loop(sctx, in, out)
	close(quit)
	cancel()
	s.stream.Close()
	s.finish(ctx, e)
	readers.Wait()
}

// loop returns how the session ended: the first of its causes to happen.
func (s *session) loop(ctx context.Context, in <-chan inMsg, out <-chan outMsg) ended {
	m := s.m
	expiry := time.NewTimer(time.Until(s.win.ExpiresAt))
	defer expiry.Stop()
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
		case msg := <-in:
			if e, done := s.fromBrowser(ctx, msg, idle); done {
				return e
			}
		case msg := <-out:
			if e, done := s.fromStream(ctx, msg); done {
				return e
			}
		}
	}
}

// fromBrowser handles one frame: binary is keystrokes, text may be a resize. Keystrokes go to the
// shell and nowhere else.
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
		Type string `json:"type"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	if json.Unmarshal(msg.data, &frame) != nil || frame.Type != "resize" || frame.Cols <= 0 || frame.Rows <= 0 {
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
func (s *session) fromStream(ctx context.Context, msg outMsg) (ended, bool) {
	if msg.err != nil {
		return s.streamEnd(ctx, msg.err), true
	}
	if len(msg.data) == 0 {
		return ended{}, false
	}
	if !s.rec.output(msg.data) {
		return ended{reason: reasonRecordingLimit}, true
	}
	if err := s.send(websocket.MessageBinary, msg.data); err != nil {
		return ended{reason: reasonClientClosed}, true
	}
	// An acknowledgement fails once the Edge closed the stream (the shell exited); the output it sent
	// before that is still queued, and the next Read says how the stream ended.
	_ = s.stream.Ack(ctx, len(msg.data))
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
		case edgeproto.TermReasonWindowExpired:
			return ended{reason: reasonWindowExpired}
		}
		return ended{reason: reasonEdgeClosed, detail: closed.Reason}
	case errors.Is(err, devices.ErrDisconnected):
		return ended{reason: reasonEdgeDisconnected}
	}
	return ended{reason: reasonEdgeClosed, detail: "error"}
}

func (s *session) send(typ websocket.MessageType, data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return s.conn.Write(ctx, typ, data)
}

// finish stores the end of the session, then tells the browser and closes the connection. It runs
// after the connection may be gone, so the writes do not depend on the request's context.
func (s *session) finish(ctx context.Context, e ended) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if err := s.rec.flush(ctx); err != nil {
		s.m.log.Error("store terminal recording", "session", s.id, "error", err)
	}
	e.recordingBytes = s.rec.size()
	e.loginUser, e.shell = s.loginUser, s.shell
	err := pgx.BeginFunc(ctx, s.m.pool, func(tx pgx.Tx) error {
		return finishIn(ctx, tx, s.id, s.win.ID, s.win.DeviceID, s.win.DeviceName, s.user.Username, e)
	})
	if err != nil {
		// The row stays active until the next start marks it interrupted.
		s.m.log.Error("store end of terminal session", "session", s.id, "reason", e.reason, "error", err)
	}
	s.m.sessionGone(s.lw, s.id)
	deny(s.conn, e.reason, e.detail)
}

// finishIn ends a session inside tx: its row and the audit row. Its window goes on. When the
// session was not active any more (someone else ended it) it does nothing.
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
	msg, _ := json.Marshal(map[string]string{"type": "end", "reason": reason, "detail": detail})
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	_ = conn.Write(ctx, websocket.MessageText, msg) // nothing to do if the browser is gone
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

func clampSize(cols, rows int) (int, int) {
	return min(max(cols, edgeproto.TermMinCols), edgeproto.TermMaxCols), min(max(rows, edgeproto.TermMinRows), edgeproto.TermMaxRows)
}
