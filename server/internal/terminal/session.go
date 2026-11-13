package terminal

import (
	"context"
	"encoding/json"
	"errors"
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

// Why a session ended (terminal_sessions.end_reason, and "reason" of the end frame). Refusals before a
// session exists use the codes of actions.Error, plus device_offline and not_enabled_on_device.
const (
	reasonExit             = "exit"
	reasonClientClosed     = "client_closed"
	reasonIdleTimeout      = "idle_timeout"
	reasonMaxDuration      = "max_duration"
	reasonUserRevoked      = "user_revoked"
	reasonTerminated       = "terminated"
	reasonEdgeClosed       = "edge_closed"
	reasonEdgeDisconnected = "edge_disconnected"
	reasonEdgeRefused      = "edge_refused"
	reasonRecordingLimit   = "recording_limit"
	reasonRecordingFailed  = "recording_failed"
	reasonServerStopped    = "server_stopped"
	reasonDeviceOffline    = "device_offline"
	reasonNotEnabled       = "not_enabled_on_device"
	reasonScopeChanged     = "scope_changed"
	reasonTooMany          = "too_many_sessions"
	reasonInternal         = "internal"

	actorSystem = "system"
)

const (
	readLimit    = 64 << 10 // largest frame the browser may send
	writeTimeout = 10 * time.Second
	checkTimeout = 5 * time.Second
)

// session is one terminal, from the spent approval to the stored end. Its connection handler's
// goroutine runs everything; two helper goroutines only read (the browser's frames, the shell's
// output) and hand what they read over, so the handler is the only writer to the stream.
type session struct {
	m    *Module
	conn *websocket.Conn
	user auth.User

	id, reqID  int64
	deviceID   int64
	deviceName string
	startedAt  time.Time
	maxSeconds int
	loginUser  string
	shell      string
	cols, rows int

	lv     *liveSession
	rec    *recorder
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
func (m *Module) serve(ctx context.Context, conn *websocket.Conn, user auth.User, reqID int64, cols, rows int) {
	if !m.enter() {
		deny(conn, reasonServerStopped, "")
		return
	}
	defer m.wg.Done()
	s := m.start(ctx, conn, user, reqID, cols, rows)
	if s == nil {
		return
	}
	if s.announce(ctx) {
		s.run(ctx)
	}
}

// start checks what can be checked without spending the approval, gets the Edge to start the
// shell, and only then spends the approval and stores the session: an approval is gone only when a
// shell really ran. It answers a refusal itself and returns nil.
func (m *Module) start(ctx context.Context, conn *websocket.Conn, user auth.User, reqID int64, cols, rows int) *session {
	req, err := m.acts.Request(ctx, reqID)
	switch {
	case errors.Is(err, actions.ErrNotFound) || (err == nil && req.Action != actions.ActionTerminal):
		deny(conn, "not_found", "")
		return nil
	case err != nil:
		m.log.Error("read terminal request", "request", reqID, "error", err)
		deny(conn, reasonInternal, "")
		return nil
	// Not the claim's own checks (those decide), but they keep a stranger from learning which
	// machines are online.
	case req.RequestedByID == nil || *req.RequestedByID != user.ID:
		deny(conn, "terminal_not_requester", "")
		return nil
	case req.Status != actions.StatusApproved:
		deny(conn, "terminal_not_approved", "")
		return nil
	}
	// From here on the caller asked for this approved request. A refusal leaves the approval
	// usable (until its time is up) and is traced in the audit log.
	refuse := func(reason, detail string) *session {
		m.traceRefusal(ctx, user, reqID, reason, detail)
		deny(conn, reason, detail)
		return nil
	}
	if req.ExecuteBy == nil || !req.ExecuteBy.After(time.Now()) {
		return refuse("expired", "")
	}
	list, err := m.devs.Devices(ctx)
	if err != nil {
		m.log.Error("list devices for terminal", "request", reqID, "error", err)
		return refuse(reasonInternal, "")
	}
	var dev devices.Device
	found := false
	for _, d := range list {
		if d.ID == req.DeviceID {
			dev, found = d, true
			break
		}
	}
	if !found || dev.Status != "online" {
		return refuse(reasonDeviceOffline, "")
	}
	scope := dev.Facts.Terminal
	if scope == nil || !scope.Enabled {
		return refuse(reasonNotEnabled, "")
	}
	// What the approver saw is what runs: a machine reconfigured since needs a new approval.
	if scope.User != req.Params["user"] || scope.Shell != req.Params["shell"] || scope.Privileged != (req.Params["privileged"] == "true") {
		return refuse(reasonScopeChanged, "")
	}
	var active int
	if err := m.pool.QueryRow(ctx, `SELECT count(*) FROM terminal_sessions WHERE device_id = $1 AND status = 'active'`, req.DeviceID).Scan(&active); err != nil {
		m.log.Error("count terminal sessions", "request", reqID, "error", err)
		return refuse(reasonInternal, "")
	}
	if active >= edgeproto.TermMaxSessions {
		return refuse(reasonTooMany, "")
	}

	minutes := actions.TerminalMinutes(req)
	if minutes < 1 {
		minutes = actions.TerminalDefaultMinutes
	}
	s := &session{m: m, conn: conn, user: user, reqID: reqID, deviceID: req.DeviceID, deviceName: req.DeviceName,
		maxSeconds: minutes * 60, loginUser: scope.User, shell: scope.Shell, cols: cols, rows: rows}

	openCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	opening := make(chan struct{})
	go func() { // a stopping server does not wait out the Edge's answer
		select {
		case <-m.stop:
			cancel()
		case <-opening:
		}
	}()
	stream, opened, err := m.devs.OpenTerminal(openCtx, req.DeviceID, edgeproto.TermOpen{
		Cols: cols, Rows: rows, MaxSeconds: s.maxSeconds, User: req.Params["user"], Shell: req.Params["shell"]})
	close(opening)
	if err != nil {
		e := m.openFailure(s, err)
		return refuse(e.reason, e.detail)
	}
	s.stream = stream
	if opened.User != "" {
		s.loginUser = opened.User
	}
	if opened.Shell != "" {
		s.shell = opened.Shell
	}

	// The claim and the session row commit together. The session is registered before the commit,
	// so an administrator who can see the row can also reach the goroutine that owns it.
	claimCtx, cancelClaim := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancelClaim()
	err = pgx.BeginFunc(claimCtx, m.pool, func(tx pgx.Tx) error {
		claimed, err := actions.ClaimTerminal(claimCtx, tx, reqID, user)
		if err != nil {
			return err
		}
		s.id, s.startedAt, err = insertSession(claimCtx, tx, newSession{
			requestID: reqID, deviceID: claimed.DeviceID, userID: user.ID, maxSeconds: int64(s.maxSeconds),
			deviceName: claimed.DeviceName, username: user.Username, displayName: user.DisplayName,
			approvedBy: claimed.DecidedBy, approvedByID: claimed.DecidedByID, reason: claimed.Reason,
			loginUser: s.loginUser, shell: s.shell, cols: cols, rows: rows,
		})
		if err != nil {
			return err
		}
		s.lv = m.register(s.id)
		return auth.AuditDetailIn(claimCtx, tx, user.Username, "terminal.open", target(s.id), map[string]any{
			"device": claimed.DeviceName, "device_id": claimed.DeviceID, "request_id": reqID, "approved_by": claimed.DecidedBy,
			"login_user": s.loginUser, "max_minutes": minutes,
		})
	})
	if err != nil {
		// Someone else spent the approval first (or the database failed): the shell is not wanted.
		stream.Close()
		if s.lv != nil {
			m.unregister(s.id)
		}
		var refusal *actions.Error
		if errors.As(err, &refusal) {
			deny(conn, refusal.Code, "")
			return nil
		}
		m.log.Error("open terminal session", "request", reqID, "error", err)
		deny(conn, reasonInternal, "")
		return nil
	}
	s.rec = newRecorder(m.pool, s.id, m.opts.RecordingMaxBytes, cols, rows)
	return s
}

// traceRefusal leaves a mark that a person tried to open an approved terminal and why it did not
// work; no session exists for it.
func (m *Module) traceRefusal(ctx context.Context, user auth.User, reqID int64, reason, detail string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	info := map[string]any{"reason": reason}
	if detail != "" {
		info["detail"] = detail
	}
	if err := auth.AuditDetailIn(ctx, m.pool, user.Username, "terminal.open_failed", "action_request:"+strconv.FormatInt(reqID, 10), info); err != nil {
		m.log.Error("audit terminal refusal", "request", reqID, "error", err)
	}
}

// announce tells the browser the shell runs. False when the session ended instead.
func (s *session) announce(ctx context.Context) bool {
	ready, _ := json.Marshal(map[string]any{
		"type": "ready", "session_id": s.id, "device_name": s.deviceName, "login_user": s.loginUser, "shell": s.shell,
		"expires_at":           s.startedAt.Add(time.Duration(s.maxSeconds) * time.Second).UTC().Format(time.RFC3339),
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
		}
		return ended{reason: reasonEdgeRefused, detail: closed.Reason}
	case errors.Is(err, context.Canceled):
		return ended{reason: reasonServerStopped}
	case errors.Is(err, devices.ErrNotConnected):
		return ended{reason: reasonDeviceOffline}
	case errors.Is(err, context.DeadlineExceeded):
		return ended{reason: reasonEdgeRefused, detail: "no_answer"}
	case errors.Is(err, devices.ErrDisconnected):
		return ended{reason: reasonEdgeDisconnected}
	}
	m.log.Warn("open terminal on device", "device", s.deviceID, "error", err)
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
	maxTimer := time.NewTimer(time.Duration(s.maxSeconds) * time.Second)
	defer maxTimer.Stop()
	idle := time.NewTimer(m.opts.IdleTimeout)
	defer idle.Stop()
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()
	check := time.NewTicker(checkEvery)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done(): // the server's request context ends at shutdown, before Stop is called
			return ended{reason: reasonServerStopped}
		case <-m.stop:
			return ended{reason: reasonServerStopped}
		case by := <-s.lv.terminate:
			return ended{reason: reasonTerminated, by: by}
		case <-maxTimer.C:
			return ended{reason: reasonMaxDuration}
		case <-idle.C:
			return ended{reason: reasonIdleTimeout}
		case <-check.C:
			if !s.ownerMayUse(ctx) {
				return ended{reason: reasonUserRevoked}
			}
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
	if err := s.stream.Ack(ctx, len(msg.data)); err != nil {
		return s.streamEnd(ctx, err), true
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
		case edgeproto.TermReasonMaxDuration:
			return ended{reason: reasonMaxDuration}
		}
		return ended{reason: reasonEdgeClosed, detail: closed.Reason}
	case errors.Is(err, devices.ErrDisconnected):
		return ended{reason: reasonEdgeDisconnected}
	}
	return ended{reason: reasonEdgeClosed, detail: "error"}
}

// ownerMayUse reports whether the session's owner still is an enabled user with at least the
// operator role. A failed lookup does not end the session: recording would fail the same way.
func (s *session) ownerMayUse(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	list, err := s.m.users.Users(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.m.log.Warn("check terminal user", "session", s.id, "error", err)
		}
		return true
	}
	for _, u := range list {
		if u.ID == s.user.ID {
			return !u.Disabled && u.Can("operator")
		}
	}
	return false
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
	e.recordingBytes = s.rec.bytes
	e.loginUser, e.shell = s.loginUser, s.shell
	err := pgx.BeginFunc(ctx, s.m.pool, func(tx pgx.Tx) error {
		return finishIn(ctx, tx, s.id, s.reqID, s.deviceID, s.deviceName, s.user.Username, e)
	})
	if err != nil {
		// The row stays active until the next start marks it interrupted.
		s.m.log.Error("store end of terminal session", "session", s.id, "reason", e.reason, "error", err)
	}
	s.m.unregister(s.id)
	deny(s.conn, e.reason, e.detail)
}

// finishIn ends a session inside tx: its row, its request and the audit row. When the session was
// not active any more (someone else ended it) it does nothing.
func finishIn(ctx context.Context, tx pgx.Tx, id, reqID, deviceID int64, deviceName, username string, e ended) error {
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
	if err := actions.FinishTerminal(ctx, tx, reqID); err != nil {
		return err
	}
	detail := map[string]any{"device": deviceName, "device_id": deviceID, "request_id": reqID, "requested_by": username,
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
