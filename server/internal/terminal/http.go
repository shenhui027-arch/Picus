package terminal

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changes"
	"picus/internal/httpapi"
)

const terminateWait = 5 * time.Second // how long an ending request waits for the sessions to end

func (m *Module) Register(r *httpapi.Router) {
	handle := func(pattern, role string, originRequired bool, h func(http.ResponseWriter, *http.Request, auth.User)) {
		r.Handle(pattern, role, sameOrigin(originRequired, h))
	}
	handle("POST /api/v1/terminal/requests", "operator", true, m.request)
	handle("GET /api/v1/terminal/windows", "operator", false, m.listWindowsHTTP)
	handle("GET /api/v1/terminal/windows/{id}", "operator", false, m.windowDetailHTTP)
	handle("POST /api/v1/terminal/windows/{id}/end", "operator", true, m.endWindowHTTP)
	handle("GET /api/v1/terminal/windows/{id}/connect", "operator", true, m.connect)
	handle("GET /api/v1/terminal/windows/{id}/files", "operator", false, m.files)
	handle("GET /api/v1/terminal/windows/{id}/download", "operator", false, m.download)
	handle("POST /api/v1/terminal/windows/{id}/upload", "operator", true, m.upload)
	handle("GET /api/v1/terminal/sessions/{id}", "operator", false, m.detail)
	handle("GET /api/v1/terminal/sessions/{id}/recording", "operator", false, m.recording)
	handle("POST /api/v1/terminal/sessions/{id}/terminate", "admin", true, m.terminate)
}

// sameOrigin lets through only requests a page of this server could have made. The cookie travels
// with a request from any page the user visits, so a page of another site must not be able to open
// a shell, move a file or read what a terminal printed with it. A present Origin must name the host
// the request was sent to (and must be present when required: the WebSocket and every POST); a
// present Sec-Fetch-Site must say same-origin.
func sameOrigin(required bool, next func(http.ResponseWriter, *http.Request, auth.User)) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, user auth.User) {
		ok := true
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			ok = err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
		} else if required {
			ok = false
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			ok = false
		}
		if !ok {
			httpapi.WriteErrorCode(w, http.StatusForbidden, "terminal.origin_rejected", "请求来源不被允许")
			return
		}
		next(w, r, user)
	}
}

// request files a request for a terminal window on a device whose owner opened it to terminals,
// and allows root and file transfer as asked for.
func (m *Module) request(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		DeviceID int64  `json:"device_id"`
		Reason   string `json:"reason"`
		Minutes  int    `json:"minutes"`
		Root     bool   `json:"root"`
		Upload   bool   `json:"upload"`
		Download bool   `json:"download"`
		ChangeID *int64 `json:"change_id"`
	}
	if !httpapi.ReadJSON(w, r, &body) {
		return
	}
	list, err := m.devs.Devices(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	dev, found := findDevice(list, body.DeviceID)
	if !found {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.device_not_found", "设备不存在")
		return
	}
	scope := dev.Facts.Terminal
	if body.Root && (scope == nil || !scope.Root) {
		httpapi.WriteErrorCode(w, http.StatusConflict, "terminal.root_unavailable", "这台主机没有开放 root 会话")
		return
	}
	if scope == nil || !scope.Enabled {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.not_enabled_on_device", "这台机器未开放终端")
		return
	}
	if scope.Unavailable != "" {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "terminal.unavailable_on_device", "这台主机的终端不可用："+scope.Unavailable, map[string]any{"reason": scope.Unavailable})
		return
	}
	if (body.Upload && !scope.Upload) || (body.Download && !scope.Download) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.transfer_not_enabled", "这台机器未开放这个方向的文件传输")
		return
	}
	var changeID int64
	if body.ChangeID != nil {
		changeID = *body.ChangeID
		if changeID <= 0 || m.changes == nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "change.invalid_id", "变更编号无效")
			return
		}
		err := m.changes.CanLink(r.Context(), changeID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			httpapi.WriteErrorCode(w, http.StatusNotFound, "change.not_found", "变更不存在")
			return
		case errors.Is(err, changes.ErrClosed):
			httpapi.WriteErrorCode(w, http.StatusConflict, "change.closed", "变更已关闭")
			return
		case err != nil:
			httpapi.Fail(m.log, w, r, err)
			return
		}
	}
	req, err := m.acts.RequestTerminal(r.Context(), user, actions.TerminalProposal{
		DeviceID: dev.ID, DeviceName: dev.Name, Minutes: body.Minutes, Reason: body.Reason, Root: body.Root,
		LoginUser: scope.User, Shell: scope.Shell, Privileged: scope.Privileged, Upload: body.Upload, Download: body.Download}, changeID)
	if err != nil {
		m.writeActionsError(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, m.acts.View(r.Context(), req, user))
}

// connect upgrades to the WebSocket of a new session in a window. Everything after the upgrade is
// told to the browser as frames (session.go); only what is wrong with the request itself is a JSON
// error.
func (m *Module) connect(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	cols, rows := 80, 24
	if n, err := strconv.Atoi(r.URL.Query().Get("cols")); err == nil {
		cols = n
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("rows")); err == nil {
		rows = n
	}
	cols, rows = clampSize(cols, rows)
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		m.log.Warn("terminal upgrade failed", "window", id, "error", err)
		return
	}
	conn.SetReadLimit(readLimit)
	// resume=<session>&received=<bytes>: take a running session over instead of starting a shell.
	if raw := r.URL.Query().Get("resume"); raw != "" {
		sessionID, err := strconv.ParseInt(raw, 10, 64)
		received, err2 := strconv.ParseInt(r.URL.Query().Get("received"), 10, 64)
		if err != nil || err2 != nil || sessionID <= 0 || received < 0 {
			deny(conn, reasonResumeGone, "")
			return
		}
		m.resume(r.Context(), conn, user, id, sessionID, received, cols, rows)
		return
	}
	m.serve(r.Context(), conn, user, id, cols, rows)
}

func (m *Module) detail(w http.ResponseWriter, r *http.Request, user auth.User) {
	s, ok := m.sessionOf(w, r, user)
	if !ok {
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, sessionForUser(s, user))
}

// recording serves the replay of an ended session. Only those who may see the session reach this
// far (sessionOf), and they are exactly those who may replay it.
// The read is audited before anything is sent.
func (m *Module) recording(w http.ResponseWriter, r *http.Request, user auth.User) {
	s, ok := m.sessionOf(w, r, user)
	if !ok {
		return
	}
	switch {
	case !s.Recorded:
		httpapi.WriteErrorCode(w, http.StatusConflict, "terminal.not_recorded", "审批人选择不录制这个窗口的会话")
		return
	case s.RecordingPurgedAt != nil:
		httpapi.WriteErrorCode(w, http.StatusGone, "terminal.recording_purged", "这个会话的录制已按保留期限清理")
		return
	case s.Status != statusEnded:
		httpapi.WriteErrorCode(w, http.StatusConflict, "terminal.session_active", "会话还在进行，结束后才能回放")
		return
	}
	err := pgx.BeginFunc(r.Context(), m.pool, func(tx pgx.Tx) error {
		return auth.AuditDetailIn(r.Context(), tx, user.Username, "terminal.replay", target(s.ID),
			map[string]any{"device": s.DeviceName, "username": s.Username})
	})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	flusher := http.NewResponseController(w)
	started := false
	if err := writeRecording(r.Context(), m.pool, w, func() {
		started = true
		_ = flusher.Flush()
	}, s); err != nil {
		if !started {
			httpapi.Fail(m.log, w, r, err)
			return
		}
		m.log.Warn("send terminal recording", "session", s.ID, "error", err)
	}
}

// terminate ends one running session; its window goes on. A session of this process ends through
// its own goroutine, which stores the end; one left active by a previous process has nobody to do
// it, so it is ended here.
func (m *Module) terminate(w http.ResponseWriter, r *http.Request, user auth.User) {
	s, ok := m.sessionOf(w, r, user)
	if !ok {
		return
	}
	if s.Status == statusEnded {
		httpapi.WriteErrorCode(w, http.StatusConflict, "terminal.not_active", "会话已经结束")
		return
	}
	if l := m.liveSessionOf(s.ID); l != nil {
		select {
		case l.terminate <- user.Username:
		default: // already told
		}
		select {
		case <-l.done:
		case <-time.After(terminateWait):
		case <-r.Context().Done():
		}
	} else {
		err := pgx.BeginFunc(r.Context(), m.pool, func(tx pgx.Tx) error {
			e := ended{reason: reasonTerminated, by: user.Username, recordingBytes: s.RecordingBytes}
			return finishIn(r.Context(), tx, s.ID, s.RequestID, s.DeviceID, s.DeviceName, s.Username, e)
		})
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
	}
	s, err := getSession(r.Context(), m.pool, s.ID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, sessionForUser(s, user))
}

// sessionOf reads the session the path names, or answers 404. A session the user may not see
// answers the same 404 as one that does not exist.
func (m *Module) sessionOf(w http.ResponseWriter, r *http.Request, user auth.User) (Session, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return Session{}, false
	}
	s, err := getSession(r.Context(), m.pool, id)
	if err == nil && !mayReplay(s, user) {
		err = errNoSession
	}
	if errors.Is(err, errNoSession) {
		writeNotFound(w)
		return Session{}, false
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return Session{}, false
	}
	return s, true
}

// mayReplay: administrators, the person who ran the session and the person who approved it, by id.
// It is also who may see the session at all.
func mayReplay(s Session, user auth.User) bool {
	return user.Can("admin") || s.UserID == user.ID || (s.ApprovedByID != nil && *s.ApprovedByID == user.ID)
}

// sessionForUser fills in what user may do with the session.
func sessionForUser(s Session, user auth.User) Session {
	s.CanReplay = s.Recorded && s.Status == statusEnded && s.RecordingPurgedAt == nil && mayReplay(s, user)
	s.CanTerminate = s.Status != statusEnded && user.Can("admin")
	return s
}

func target(id int64) string { return "terminal_session:" + strconv.FormatInt(id, 10) }

// writeActionsError answers a refusal of package actions with its code, or 500 for anything else.
func (m *Module) writeActionsError(w http.ResponseWriter, r *http.Request, err error) {
	var e *actions.Error
	if !errors.As(err, &e) {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if params := e.Params(); params != nil {
		httpapi.WriteErrorParams(w, e.Status, "actions."+e.Code, e.Message, params)
		return
	}
	httpapi.WriteErrorCode(w, e.Status, "actions."+e.Code, e.Message)
}

func writeNotFound(w http.ResponseWriter) {
	httpapi.WriteErrorCode(w, http.StatusNotFound, "terminal.not_found", "不存在")
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "terminal.not_found", "不存在")
}
