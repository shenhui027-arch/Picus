package terminal

// File transfer within a window (edgeproto/file.go). The bytes pass through: a download is read
// from the Edge one frame at a time and written to the browser, an upload is read from the request
// body in pieces of at most edgeproto.FileMaxChunk and sent on; each side's acknowledgements pace
// the other, so nothing is held here beyond one piece and nothing touches the disk. The server
// counts the bytes and their SHA-256 itself and compares them with the Edge's at the end.
//
// Every transfer that got past the checks of the request itself (who asks, which window, a
// well-formed path) leaves a row in terminal_transfers and an audit row "terminal.transfer", in
// one transaction when it ends, whether it was refused by a rule here, refused or failed on the
// Edge, cancelled, or done. Listing a directory is neither recorded nor audited.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
)

const (
	directionUpload   = "upload"
	directionDownload = "download"

	resultDone      = "done"
	resultCancelled = "cancelled"
	// Results the server gives on its own, besides the Edge's file.close reasons.
	resultNotApproved      = "not_approved"      // the window was not approved for this direction
	resultLimitReached     = "limit_reached"     // the window's allowance of transfers is used up
	resultDeviceOffline    = "device_offline"    // no tunnel to the device
	resultEdgeDisconnected = "edge_disconnected" // the tunnel dropped during the transfer
	resultNoAnswer         = "no_answer"         // the Edge did not answer the opening in time
	resultEdgeError        = "edge_error"        // anything else that went wrong on the way
	resultCorrupt          = "corrupt"           // the bytes or their SHA-256 differ from the Edge's

	listTimeout  = 30 * time.Second
	maxListBytes = 8 << 20 // what a listing may take in all, FileListMax entries with long names
)

// transferStatus is how a result that is not "done" is answered: its HTTP status and error code.
func transferStatus(result string) (int, string) {
	switch result {
	case edgeproto.FileReasonPermission, edgeproto.FileReasonTransferDisabled, edgeproto.FileReasonDisabled, resultNotApproved, resultLimitReached:
		code := result
		if result == edgeproto.FileReasonDisabled {
			code = edgeproto.FileReasonTransferDisabled
		}
		return http.StatusForbidden, "terminal.transfer_" + strings.TrimPrefix(code, "transfer_")
	case edgeproto.FileReasonNotFound:
		return http.StatusNotFound, "terminal.transfer_not_found"
	case edgeproto.FileReasonExists:
		return http.StatusConflict, "terminal.transfer_exists"
	case edgeproto.FileReasonScopeChanged:
		return http.StatusConflict, "terminal.transfer_scope_changed"
	case edgeproto.FileReasonExpired, reasonWindowNotActive:
		return http.StatusConflict, "terminal.window_not_active"
	case edgeproto.FileReasonTooLarge, edgeproto.FileReasonWindowQuota:
		return http.StatusRequestEntityTooLarge, "terminal.transfer_" + result
	case edgeproto.FileReasonInvalidPath, edgeproto.FileReasonNotRegular, edgeproto.FileReasonBadRequest:
		return http.StatusBadRequest, "terminal.transfer_" + result
	case edgeproto.FileReasonTooMany:
		return http.StatusTooManyRequests, "terminal.transfer_too_many"
	case edgeproto.FileReasonNoSpace:
		return http.StatusInsufficientStorage, "terminal.transfer_no_space"
	case resultCancelled:
		return http.StatusBadRequest, "terminal.transfer_cancelled"
	case reasonServerStopped:
		return http.StatusServiceUnavailable, "terminal.server_stopped"
	}
	// size_mismatch, io_error, protocol, unsupported_platform, corrupt and the tunnel's failures.
	return http.StatusBadGateway, "terminal.transfer_" + result
}

func writeTransferError(w http.ResponseWriter, result string) {
	status, code := transferStatus(result)
	httpapi.WriteErrorParams(w, status, code, "文件传输未完成", map[string]any{"reason": result})
}

// fileWindow reads the window of a file operation and checks what does not depend on the
// operation: only its requester, only while it is active. It answers a refusal itself.
func (m *Module) fileWindow(w http.ResponseWriter, r *http.Request, user auth.User) (Window, bool) {
	win, ok := m.windowOf(w, r, user)
	if !ok {
		return Window{}, false
	}
	if win.UserID != user.ID {
		httpapi.WriteErrorCode(w, http.StatusForbidden, "terminal.not_requester", "只有申请人本人可以使用这个终端窗口")
		return Window{}, false
	}
	if !win.active() {
		httpapi.WriteErrorCode(w, http.StatusConflict, "terminal.window_not_active", "这个终端窗口不在有效期内")
		return Window{}, false
	}
	if _, err := m.acts.TerminalWindow(r.Context(), win.ID, user); err != nil {
		httpapi.WriteErrorCode(w, http.StatusConflict, "terminal.window_not_active", "这个终端窗口不在有效期内")
		return Window{}, false
	}
	return win, true
}

// validPath: absolute, clean, without NUL and not too long; "" (the home directory) only where
// allowed. The Edge checks it again; this only keeps nonsense from reaching it.
func validPath(p string, allowEmpty bool) bool {
	if p == "" {
		return allowEmpty
	}
	return len(p) <= edgeproto.FileMaxPath && !strings.ContainsRune(p, 0) && path.IsAbs(p) && path.Clean(p) == p
}

// deviceScope is the device's current terminal scope, or the result that refuses a transfer.
func (m *Module) deviceScope(ctx context.Context, win Window, direction string) (*edgeproto.TerminalScope, string, error) {
	list, err := m.devs.Devices(ctx)
	if err != nil {
		return nil, "", err
	}
	dev, found := findDevice(list, win.DeviceID)
	if !found || dev.Status != "online" {
		return nil, resultDeviceOffline, nil
	}
	scope := dev.Facts.Terminal
	switch {
	case scope == nil || !scope.Enabled:
		return nil, edgeproto.FileReasonTransferDisabled, nil
	case direction == directionUpload && !scope.Upload, direction == directionDownload && !scope.Download,
		direction == "" && !scope.Upload && !scope.Download:
		return nil, edgeproto.FileReasonTransferDisabled, nil
	}
	return scope, "", nil
}

func remainingSeconds(win Window) int {
	return max(int(math.Ceil(time.Until(win.ExpiresAt).Seconds())), 1)
}

// transferRun is one upload or download from its checks to its record.
type transferRun struct {
	m    *Module
	win  Window
	user auth.User
	t    Transfer
	ctx  context.Context // ends at the window's expiry, its end, Stop, or the client leaving
	h    []func()        // what done undoes
	// release gives the transfer's place back, once; nil until it has one.
	release func()
}

// newTransfer starts the record of a transfer that passed the checks of the request itself.
func (m *Module) newTransfer(r *http.Request, win Window, user auth.User, direction, p string, overwrite bool) *transferRun {
	return &transferRun{m: m, win: win, user: user, ctx: r.Context(), t: Transfer{
		WindowID: win.ID, DeviceID: win.DeviceID, DeviceName: win.DeviceName, Username: user.Username, UserID: user.ID,
		Direction: direction, Path: p, Overwrite: overwrite, StartedAt: time.Now(),
	}}
}

// reserve takes one of the window's transfer places and gives the transfer its context. "" when
// it may go on, else the result that refuses it. The window's row is locked meanwhile, so the
// window is still active once the place is taken (an end afterwards sees the transfer), and the
// transfers done cannot change under the limit's check.
func (tr *transferRun) reserve(r *http.Request) string {
	base, cancel := context.WithCancelCause(r.Context())
	why := ""
	err := pgx.BeginFunc(r.Context(), tr.m.pool, func(tx pgx.Tx) error {
		active, limit, done, err := transferAllowance(r.Context(), tx, tr.win.ID)
		if err != nil {
			return err
		}
		if !active {
			why = reasonWindowNotActive
			return nil
		}
		lw, lt, refused := tr.m.reserveTransfer(tr.win, cancel, limit, done)
		if lw == nil {
			why = refused
			return nil
		}
		var once sync.Once
		tr.release = func() { once.Do(func() { tr.m.transferGone(lw, lt) }) }
		return nil
	})
	if err != nil {
		tr.m.log.Error("reserve terminal transfer", "window", tr.win.ID, "error", err)
		why = resultEdgeError
	}
	if why != "" || tr.release == nil {
		if tr.release != nil {
			tr.release()
		}
		cancel(nil)
		return why
	}
	ctx, cancelDeadline := context.WithDeadline(base, tr.win.ExpiresAt)
	tr.ctx = ctx
	tr.h = append(tr.h, func() {
		cancelDeadline()
		cancel(nil)
		tr.release()
	})
	return ""
}

// done undoes what the transfer set up, last first.
func (tr *transferRun) done() {
	for i := len(tr.h) - 1; i >= 0; i-- {
		tr.h[i]()
	}
	tr.h = nil
}

// failure is the result of a transfer that went wrong with err.
func (tr *transferRun) failure(err error) string {
	if tr.ctx.Err() != nil {
		cause := context.Cause(tr.ctx)
		if errors.Is(cause, context.DeadlineExceeded) && !time.Now().Before(tr.win.ExpiresAt) {
			return edgeproto.FileReasonExpired
		}
		return resultCancelled // the window ended, the server stops, or the client left
	}
	var closed *devices.FileClosed
	switch {
	case errors.As(err, &closed):
		return closed.Reason
	case errors.Is(err, devices.ErrNotConnected):
		return resultDeviceOffline
	case errors.Is(err, devices.ErrDisconnected):
		return resultEdgeDisconnected
	case errors.Is(err, context.DeadlineExceeded):
		return resultNoAnswer
	}
	tr.m.log.Warn("terminal transfer", "window", tr.win.ID, "direction", tr.t.Direction, "error", err)
	return resultEdgeError
}

// record writes the transfer's row and its audit row together. An Edge that says the scope
// changed ends the window.
func (tr *transferRun) record(result string, n int64, sum string) Transfer {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(tr.ctx), endTimeout)
	defer cancel()
	if result == edgeproto.FileReasonScopeChanged {
		tr.m.voidQuietly(ctx, tr.win.ID, windowScopeChanged)
	}
	tr.t.Result, tr.t.Bytes, tr.t.SHA256 = result, n, sum
	out := tr.t
	err := pgx.BeginFunc(ctx, tr.m.pool, func(tx pgx.Tx) error {
		// Under the window's lock, the place is given back as the row lands: a reservation
		// waiting for the lock then counts this transfer once, as done or not at all.
		if _, _, _, err := transferAllowance(ctx, tx, tr.win.ID); err != nil {
			return err
		}
		if tr.release != nil {
			tr.release()
		}
		if tr.t.ID == 0 {
			id, err := nextTransferID(ctx, tx)
			if err != nil {
				return err
			}
			tr.t.ID = id
		}
		var err error
		if out, err = insertTransfer(ctx, tx, tr.t); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, tr.user.Username, "terminal.transfer", "terminal_transfer:"+strconv.FormatInt(out.ID, 10), map[string]any{
			"direction": tr.t.Direction, "path": tr.t.Path, "bytes": n, "sha256": sum, "result": result,
			"device": tr.win.DeviceName, "device_id": tr.win.DeviceID, "window": tr.win.ID, "overwrite": tr.t.Overwrite,
		})
	})
	if err != nil {
		tr.m.log.Error("store terminal transfer", "window", tr.win.ID, "result", result, "error", err)
	}
	return out
}

// refuse records a transfer that does not take place and answers why.
func (tr *transferRun) refuse(w http.ResponseWriter, result string) {
	tr.record(result, 0, "")
	writeTransferError(w, result)
}

// begin is what download and upload share before the Edge is asked: the window, the path, the
// direction, the device. size is the upload's declared size, or -1. It answers a refusal itself.
func (m *Module) begin(w http.ResponseWriter, r *http.Request, user auth.User, direction string, size int64) (*transferRun, *edgeproto.TerminalScope, bool) {
	win, ok := m.fileWindow(w, r, user)
	if !ok {
		return nil, nil, false
	}
	p := r.URL.Query().Get("path")
	if !validPath(p, false) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.transfer_invalid_path", "路径必须是绝对路径")
		return nil, nil, false
	}
	if direction == directionUpload && size < 0 {
		httpapi.WriteErrorCode(w, http.StatusLengthRequired, "terminal.transfer_length_required", "上传必须带 Content-Length")
		return nil, nil, false
	}
	tr := m.newTransfer(r, win, user, direction, p, direction == directionUpload && r.URL.Query().Get("overwrite") == "true")
	if (direction == directionUpload && !win.Upload) || (direction == directionDownload && !win.Download) {
		tr.refuse(w, resultNotApproved)
		return nil, nil, false
	}
	scope, refusal, err := m.deviceScope(r.Context(), win, direction)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return nil, nil, false
	}
	if refusal == "" && size >= 0 {
		refusal = overLimits(r.Context(), m, win, scope, size)
	}
	if refusal == "" {
		refusal = tr.reserve(r)
	}
	if refusal != "" {
		tr.refuse(w, refusal)
		tr.done()
		return nil, nil, false
	}
	return tr, scope, true
}

// overLimits checks one file of size against the device's limits: "" when it fits.
func overLimits(ctx context.Context, m *Module, win Window, scope *edgeproto.TerminalScope, size int64) string {
	if scope.MaxFileBytes > 0 && size > scope.MaxFileBytes {
		return edgeproto.FileReasonTooLarge
	}
	if scope.MaxWindowBytes > 0 {
		moved, err := transferredBytes(ctx, m.pool, win.ID)
		if err != nil {
			m.log.Error("sum terminal transfers", "window", win.ID, "error", err)
			return resultEdgeError
		}
		if moved+size > scope.MaxWindowBytes {
			return edgeproto.FileReasonWindowQuota
		}
	}
	return ""
}

// liftDeadlines keeps the server's read and write deadlines from cutting a long transfer; the
// transfer's context bounds it instead: when it ends, a read of the body or a write to the client
// that is stuck on the network gives up at once.
func (tr *transferRun) liftDeadlines(w http.ResponseWriter) *http.ResponseController {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})  // not every writer supports it; there is nothing to lift then
	_ = rc.SetWriteDeadline(time.Time{}) // likewise
	stop := context.AfterFunc(tr.ctx, func() {
		_ = rc.SetReadDeadline(time.Now())
		_ = rc.SetWriteDeadline(time.Now())
	})
	tr.h = append(tr.h, func() { stop() })
	return rc
}

func (m *Module) download(w http.ResponseWriter, r *http.Request, user auth.User) {
	if !m.enter() {
		writeTransferError(w, reasonServerStopped)
		return
	}
	defer m.wg.Done()
	tr, scope, ok := m.begin(w, r, user, directionDownload, -1)
	if !ok {
		return
	}
	defer tr.done()
	id, err := nextTransferID(r.Context(), m.pool)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	tr.t.ID = id
	stream, opened, err := m.devs.OpenFile(tr.ctx, tr.win.DeviceID, edgeproto.FileOpen{
		Window: strconv.FormatInt(tr.win.ID, 10), RemainingSeconds: remainingSeconds(tr.win), User: tr.win.LoginUser, Shell: tr.win.Shell,
		Op: edgeproto.FileOpDownload, Path: tr.t.Path})
	if err != nil {
		tr.refuse(w, tr.failure(err))
		return
	}
	defer stream.Close()
	if opened.Path != "" {
		tr.t.Path = opened.Path
	}
	if refusal := overLimits(r.Context(), m, tr.win, scope, opened.Size); refusal != "" {
		stream.Close()
		tr.refuse(w, refusal)
		return
	}
	rc := tr.liftDeadlines(w)
	header := w.Header()
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Length", strconv.FormatInt(opened.Size, 10))
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(tr.t.Path)}))
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Picus-Transfer-Id", strconv.FormatInt(id, 10))
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush() // the browser sees the download start while the first bytes are on their way

	sum := sha256.New()
	var n int64
	// abort ends a download whose headers are out: the browser must see a broken download, not
	// a short or wrong file.
	abort := func(result string) {
		stream.Close()
		tr.record(result, n, "")
		panic(http.ErrAbortHandler)
	}
	// The last piece is held back until the Edge confirms the whole file, so a mismatch can still
	// break the download.
	var last []byte
	for {
		data, err := stream.Read(tr.ctx)
		if err != nil {
			var closed *devices.FileClosed
			if !errors.As(err, &closed) || closed.Reason != edgeproto.FileReasonDone {
				abort(tr.failure(err))
			}
			digest := hex.EncodeToString(sum.Sum(nil))
			if n != opened.Size || closed.Bytes != n || !strings.EqualFold(closed.SHA256, digest) {
				abort(resultCorrupt)
			}
			if _, err := w.Write(last); err != nil {
				tr.record(resultCancelled, n, "")
				return
			}
			_ = rc.Flush()
			tr.record(resultDone, n, digest)
			return
		}
		if n+int64(len(data)) > opened.Size {
			abort(edgeproto.FileReasonProtocol)
		}
		sum.Write(data)
		n += int64(len(data))
		if last != nil {
			if _, err := w.Write(last); err != nil {
				abort(resultCancelled)
			}
			if err := rc.Flush(); err != nil {
				abort(resultCancelled)
			}
			// An acknowledgement fails once the Edge has sent everything and closed the stream; what
			// it sent is still queued, and the next Read says how the stream really ended.
			_ = stream.Ack(tr.ctx, len(last))
		}
		last = data
	}
}

func (m *Module) upload(w http.ResponseWriter, r *http.Request, user auth.User) {
	if !m.enter() {
		writeTransferError(w, reasonServerStopped)
		return
	}
	defer m.wg.Done()
	size := r.ContentLength
	tr, _, ok := m.begin(w, r, user, directionUpload, size)
	if !ok {
		return
	}
	defer tr.done()
	// The Edge says whether it takes the file before a byte of the body is read.
	stream, opened, err := m.devs.OpenFile(tr.ctx, tr.win.DeviceID, edgeproto.FileOpen{
		Window: strconv.FormatInt(tr.win.ID, 10), RemainingSeconds: remainingSeconds(tr.win), User: tr.win.LoginUser, Shell: tr.win.Shell,
		Op: edgeproto.FileOpUpload, Path: tr.t.Path, Size: size, Overwrite: tr.t.Overwrite})
	if err != nil {
		tr.refuse(w, tr.failure(err))
		return
	}
	defer stream.Close()
	if opened.Path != "" {
		tr.t.Path = opened.Path
	}
	tr.liftDeadlines(w)

	sum := sha256.New()
	var n int64
	fail := func(result string) {
		stream.Close()
		tr.record(result, n, "")
		writeTransferError(w, result)
	}
	buf := make([]byte, edgeproto.FileMaxChunk)
	for n < size {
		k, err := io.ReadFull(r.Body, buf[:min(int64(len(buf)), size-n)])
		if k > 0 {
			sum.Write(buf[:k])
			if werr := stream.Write(tr.ctx, buf[:k]); werr != nil {
				n += int64(k)
				fail(tr.failure(werr))
				return
			}
			n += int64(k)
		}
		if err != nil {
			fail(resultCancelled) // the client stopped sending
			return
		}
	}
	closed, err := stream.Finish(tr.ctx)
	if err != nil {
		fail(tr.failure(err))
		return
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	if closed.Bytes != n || !strings.EqualFold(closed.SHA256, digest) {
		fail(resultCorrupt)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, tr.record(resultDone, n, digest))
}

// files lists a directory of the device, as the window's user. Not recorded: nothing moves.
func (m *Module) files(w http.ResponseWriter, r *http.Request, user auth.User) {
	win, ok := m.fileWindow(w, r, user)
	if !ok {
		return
	}
	p := r.URL.Query().Get("path")
	if !validPath(p, true) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.transfer_invalid_path", "路径必须是绝对路径")
		return
	}
	if !win.Upload && !win.Download {
		writeTransferError(w, resultNotApproved)
		return
	}
	_, refusal, err := m.deviceScope(r.Context(), win, "")
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if refusal != "" {
		writeTransferError(w, refusal)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), listTimeout)
	defer cancel()
	ctx, cancelDeadline := context.WithDeadline(ctx, win.ExpiresAt)
	defer cancelDeadline()
	tr := &transferRun{m: m, win: win, user: user, ctx: ctx}
	stream, opened, err := m.devs.OpenFile(ctx, win.DeviceID, edgeproto.FileOpen{
		Window: strconv.FormatInt(win.ID, 10), RemainingSeconds: remainingSeconds(win), User: win.LoginUser, Shell: win.Shell,
		Op: edgeproto.FileOpList, Path: p})
	if err != nil {
		result := tr.failure(err)
		if result == edgeproto.FileReasonScopeChanged {
			m.voidQuietly(ctx, win.ID, windowScopeChanged)
		}
		writeTransferError(w, result)
		return
	}
	defer stream.Close()
	var raw bytes.Buffer
	var closed *devices.FileClosed
	for {
		data, err := stream.Read(ctx)
		if err != nil {
			if !errors.As(err, &closed) || closed.Reason != edgeproto.FileReasonDone {
				writeTransferError(w, tr.failure(err))
				return
			}
			break
		}
		if raw.Len()+len(data) > maxListBytes {
			writeTransferError(w, edgeproto.FileReasonProtocol)
			return
		}
		raw.Write(data)
		_ = stream.Ack(ctx, len(data)) // fails once the Edge closed; the next Read says how it ended
	}
	entries := []edgeproto.FileEntry{}
	scanner := bufio.NewScanner(&raw)
	scanner.Buffer(make([]byte, 0, 64<<10), maxListBytes)
	for scanner.Scan() && len(entries) < edgeproto.FileListMax {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e edgeproto.FileEntry
		if json.Unmarshal(line, &e) != nil {
			writeTransferError(w, edgeproto.FileReasonProtocol)
			return
		}
		entries = append(entries, e)
	}
	shown := opened.Path
	if shown == "" {
		shown = p
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"path": shown, "entries": entries, "truncated": closed.Truncated})
}
