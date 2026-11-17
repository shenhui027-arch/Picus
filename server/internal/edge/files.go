package edge

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"picus/internal/edgeproto"
)

// File streams (edgeproto/file.go). The Edge never touches a file with its own privileges: every
// operation runs in a helper process, the Edge's own binary started as "picus-edge file-helper"
// with the terminal user's credential (files_linux.go). The terminal user can ptrace or kill that
// process, so the Edge treats what it says as untrusted: it checks every size and count against
// its own limits, never relays more than was announced, and counts the bytes and the SHA-256 itself.
//
// Helper protocol, over the helper's stdin and stdout:
//
//	stdin   one helperRequest as a JSON line; for an upload then exactly Size bytes, then
//	        helperCommit. Closing stdin before helperCommit asks the helper to abort: it removes
//	        its temporary file and exits.
//	stdout  one helperStatus line: Error set (and nothing follows), or the go-ahead (download:
//	        Size; list: Count and Truncated; upload: Temp, the ASCII temporary base name). Then a
//	        download's Size raw bytes, or a list's Count FileEntry JSON lines, and finally another
//	        helperStatus line: empty for success (an upload: the file is in place), or Error.
//	        An internal cleanup returns a single status: Count is 1 when a file was removed, 0
//	        when it was already absent, or Error when cleanup failed (the ledger entry is kept).
const FileHelperCommand = "file-helper"

type helperRequest struct {
	Op        string `json:"op"`
	Path      string `json:"path"`
	PathRaw   []byte `json:"path_raw,omitempty"` // the path's bytes when they are not valid UTF-8 (edgeproto.WirePath)
	Size      int64  `json:"size,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

type helperStatus struct {
	Error     string `json:"error,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Count     int    `json:"count,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Temp      string `json:"temp,omitempty"`
}

const (
	helperCommit = "commit\n"
	// helperOpCleanup is local to the Edge; the tunnel never accepts it as a file operation.
	helperOpCleanup = "cleanup"
	// helperStatusMax and helperEntryMax bound the lines the Edge reads from a helper.
	helperStatusMax = 6*255 + 256
	helperEntryMax  = edgeproto.FileEntryMax
	// abortGrace is how long an aborted upload's helper gets to remove its temporary file
	// before it is killed.
	abortGrace = 2 * time.Second
	// commitWait bounds the wait for a committed upload's final status.
	commitWait = 5 * time.Second
)

// uploadTempNamePattern is shared by upload bookkeeping and startup cleanup.
var uploadTempNamePattern = regexp.MustCompile(`^\.[A-Za-z0-9._-]{0,64}\.[0-9a-f]{16}\.picus-part$`)

// States of fileStream.commit.
const (
	commitOpen int32 = iota
	commitGiven
	commitWithdrawn
)

// helperReasons are the failures a helper may report; anything else counts as io_error.
var helperReasons = map[string]bool{
	edgeproto.FileReasonNotFound: true, edgeproto.FileReasonPermission: true, edgeproto.FileReasonNoSpace: true,
	edgeproto.FileReasonExists: true, edgeproto.FileReasonInvalidPath: true, edgeproto.FileReasonNotRegular: true,
	edgeproto.FileReasonSizeMismatch: true, edgeproto.FileReasonIO: true,
}

// helperProcess is a running file helper.
type helperProcess struct {
	stdin  io.WriteCloser
	stdout io.Reader
	exited <-chan struct{} // closed once the helper has exited
	// kill ends the helper (SIGKILL) if it still runs, reaps it and closes both pipes; idempotent.
	kill func()
}

// helperSpawnFunc starts a file helper as cfg's terminal user.
type helperSpawnFunc func(cfg TerminalConfig) (*helperProcess, error)

// readLine reads one '\n'-terminated line of at most max bytes (without the newline). A missing
// newline at EOF is an error: the line is incomplete.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		frag, err := br.ReadSlice('\n')
		line = append(line, frag...)
		if len(line) > max+1 {
			return nil, errors.New("line too long")
		}
		if err == nil {
			return line[:len(line)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// decodeStrict decodes one JSON value and nothing else into v.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}

// readStatus reads a helperStatus line; any malformed line is io_error, any unknown reason too.
func readStatus(br *bufio.Reader) (helperStatus, string) {
	line, err := readLine(br, helperStatusMax)
	if err != nil {
		return helperStatus{}, edgeproto.FileReasonIO
	}
	var st helperStatus
	if decodeStrict(line, &st) != nil {
		return helperStatus{}, edgeproto.FileReasonIO
	}
	if st.Error != "" {
		if !helperReasons[st.Error] {
			return st, edgeproto.FileReasonIO
		}
		return st, st.Error
	}
	return st, ""
}

var entryKinds = map[string]bool{"file": true, "dir": true, "link": true, "other": true}

// validEntry checks a FileEntry a helper sent.
func validEntry(e edgeproto.FileEntry) bool {
	if !entryKinds[e.Kind] || e.Size < 0 || len(e.Mode) != 10 {
		return false
	}
	if e.LinkKind != "" && (e.Kind != "link" || e.LinkKind == "link" || !entryKinds[e.LinkKind]) {
		return false
	}
	if e.NameRaw != nil {
		// The raw name is the name; the string is its rendering and must be exactly that.
		raw := string(e.NameRaw)
		return validName(raw) && !utf8.ValidString(raw) && e.Name == edgeproto.DisplayPath(raw)
	}
	return validName(e.Name) && utf8.ValidString(e.Name)
}

// validName: one path element of at most 255 bytes.
func validName(n string) bool {
	return n != "" && len(n) <= 255 && n != "." && n != ".." && !strings.ContainsAny(n, "/\x00")
}

// validFilePath: absolute, clean, no NUL, bounded; "" only for a list (the home directory). "/"
// is a directory, so only a list may name it.
func validFilePath(op, p string) bool {
	if p == "" || p == "/" {
		return op == edgeproto.FileOpList
	}
	return len(p) <= edgeproto.FileMaxPath && path.IsAbs(p) && path.Clean(p) == p && !strings.ContainsRune(p, 0)
}

// fileStreams runs the file streams of one tunnel. Like terminals, it never blocks the read loop.
type fileStreams struct {
	cfg     TerminalConfig
	spawn   helperSpawnFunc
	wins    *windowTable
	uploads *uploadLedger
	t       *tunnel
	log     *slog.Logger
	ctx     context.Context // the tunnel's; when it ends every stream is cancelled

	refusals *refuser

	mu      sync.Mutex
	streams map[string]*fileStream
	closed  bool
	wg      sync.WaitGroup
}

func newFileStreams(ctx context.Context, cfg TerminalConfig, spawn helperSpawnFunc, wins *windowTable, uploads *uploadLedger, t *tunnel, log *slog.Logger) *fileStreams {
	m := &fileStreams{cfg: cfg, spawn: spawn, wins: wins, uploads: uploads, t: t, log: log, ctx: ctx, streams: map[string]*fileStream{}}
	m.refusals = newRefuser(ctx, t, &m.wg)
	return m
}

func (m *fileStreams) refuse(id, reason string) {
	m.refusals.refuse(edgeproto.TypeFileClose, id, edgeproto.FileClose{Reason: reason})
}

func (m *fileStreams) get(id string) *fileStream {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streams[id]
}

// wait returns once every stream has ended; the tunnel's context must have ended.
func (m *fileStreams) wait() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.wg.Wait()
}

// handle takes one file.* frame from the read loop.
func (m *fileStreams) handle(env edgeproto.Envelope) {
	if env.Type == edgeproto.TypeFileOpen {
		m.open(env)
		return
	}
	s := m.get(env.ID)
	if s == nil {
		return
	}
	switch env.Type {
	case edgeproto.TypeFileData:
		s.data(env.Payload)
	case edgeproto.TypeFileAck:
		var ack edgeproto.FileAck
		if json.Unmarshal(env.Payload, &ack) != nil || s.op == edgeproto.FileOpUpload {
			s.fail(edgeproto.FileReasonProtocol)
			return
		}
		s.ack(ack.Bytes)
	case edgeproto.TypeFileClose:
		s.fail(edgeproto.FileReasonCancelled)
	}
}

func (m *fileStreams) open(env edgeproto.Envelope) {
	if !m.cfg.Enabled {
		m.refuse(env.ID, edgeproto.FileReasonDisabled)
		return
	}
	var req edgeproto.FileOpen
	if env.ID == "" || json.Unmarshal(env.Payload, &req) != nil || req.Window == "" || req.RemainingSeconds <= 0 ||
		req.User == "" || req.Shell == "" || req.Size < 0 {
		m.refuse(env.ID, edgeproto.FileReasonBadRequest)
		return
	}
	var allowed bool
	switch req.Op {
	case edgeproto.FileOpList:
		allowed = m.cfg.AllowUpload || m.cfg.AllowDownload
	case edgeproto.FileOpDownload:
		allowed = m.cfg.AllowDownload
	case edgeproto.FileOpUpload:
		allowed = m.cfg.AllowUpload
	default:
		m.refuse(env.ID, edgeproto.FileReasonBadRequest)
		return
	}
	reason := ""
	switch {
	case req.User != m.cfg.User || req.Shell != m.cfg.Shell:
		reason = edgeproto.FileReasonScopeChanged
	case !allowed:
		reason = edgeproto.FileReasonTransferDisabled
	case !validFilePath(req.Op, edgeproto.RawPath(req.Path, req.PathRaw)):
		reason = edgeproto.FileReasonInvalidPath
	case req.Op == edgeproto.FileOpUpload && req.Size > m.cfg.MaxFileBytes:
		reason = edgeproto.FileReasonTooLarge
	case !filesSupported:
		reason = edgeproto.FileReasonUnsupported
	}
	if reason != "" {
		m.refuseLogged(env.ID, req, reason)
		return
	}
	p := edgeproto.RawPath(req.Path, req.PathRaw)
	if p == "" {
		p = m.cfg.home
		if p == "" {
			p = "/"
		}
	}

	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	if existing := m.streams[env.ID]; existing != nil {
		m.mu.Unlock()
		existing.fail(edgeproto.FileReasonBadRequest)
		return
	}
	w, reason := m.wins.acquire(req.Window, req.RemainingSeconds, slotFile)
	if w == nil {
		m.mu.Unlock()
		m.refuseLogged(env.ID, req, reason)
		return
	}
	s := &fileStream{
		m: m, id: env.ID, op: req.Op, path: p, size: req.Size, overwrite: req.Overwrite, win: w,
		inWindow:  edgeproto.FileLegacyWindow,
		input:     make(chan fileChunk, edgeproto.TermInputQueue),
		failc:     make(chan string, 1),
		acked:     make(chan struct{}, 1),
		stopped:   make(chan struct{}),
		committed: make(chan struct{}),
	}
	s.chunk, s.window = edgeproto.FileFlow(req.Chunk)
	if req.Chunk > 0 {
		// A server that names its chunk paces its upload by the one the Edge names.
		_, in := edgeproto.FileFlow(edgeproto.FileMaxChunk)
		s.inWindow = int64(in)
	}
	if req.Op == edgeproto.FileOpUpload {
		if !m.wins.reserve(w, req.Size, m.cfg.MaxWindowBytes) {
			m.wins.release(w, slotFile)
			m.mu.Unlock()
			m.refuseLogged(env.ID, req, edgeproto.FileReasonWindowQuota)
			return
		}
		s.reserved = req.Size
	}
	m.streams[env.ID] = s
	m.wg.Add(1)
	m.mu.Unlock()
	go s.run()
}

func (m *fileStreams) refuseLogged(id string, req edgeproto.FileOpen, reason string) {
	m.log.Info("file transfer refused", "stream", id, "window", req.Window, "op", req.Op, "path", edgeproto.DisplayPath(edgeproto.RawPath(req.Path, req.PathRaw)), "result", reason)
	m.refuse(id, reason)
}

type fileChunk struct {
	data []byte
	eof  bool
}

// fileStream is one file operation. Its run goroutine owns the lifecycle and the helper; the read
// loop only queues upload bytes, counts acks and reports failures through failc.
type fileStream struct {
	m         *fileStreams
	id        string
	op        string
	path      string // absolute
	size      int64  // upload: as declared
	overwrite bool
	win       *window
	// chunk and window pace what the Edge sends (FileFlow of the server's Chunk); inWindow is the
	// window the server keeps toward the Edge, which paces the Edge's upload acks.
	chunk, window int
	inWindow      int64
	reserved      int64 // counted against the window's quota at the start

	input   chan fileChunk
	failc   chan string
	acked   chan struct{}
	stopped chan struct{} // closed when teardown starts

	// commit decides an upload's outcome exactly once: the feeder moves it to commitGiven before
	// it writes the commit line, the stream to commitWithdrawn before it gives up. After
	// commitGiven the helper may put the file in place whatever happens, so the stream waits for
	// its final status instead of reporting a cancel, an expiry or a lost tunnel.
	commit    atomic.Int32
	committed chan struct{} // closed when commit becomes commitGiven

	mu       sync.Mutex
	unacked  int64 // download, list: bytes sent and not acknowledged
	received int64 // upload: bytes the server sent
	ackedIn  int64 // upload: bytes the Edge acknowledged
	eof      bool  // upload: the server's last frame arrived
	moved    int64 // file bytes relayed, either direction

	sendMu  sync.Mutex
	closing bool
}

func (s *fileStream) fail(reason string) {
	select {
	case s.failc <- reason:
	default:
	}
}

func (s *fileStream) ack(n int) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	s.unacked = max(s.unacked-int64(n), 0)
	s.mu.Unlock()
	select {
	case s.acked <- struct{}{}:
	default:
	}
}

// data takes an upload frame from the read loop.
func (s *fileStream) data(payload json.RawMessage) {
	var d edgeproto.FileData
	if s.op != edgeproto.FileOpUpload || json.Unmarshal(payload, &d) != nil || len(d.Data) > edgeproto.FileMaxChunk {
		s.fail(edgeproto.FileReasonProtocol)
		return
	}
	s.mu.Lock()
	if s.eof {
		s.mu.Unlock()
		s.fail(edgeproto.FileReasonProtocol)
		return
	}
	s.received += int64(len(d.Data))
	s.eof = d.EOF
	overrun := s.received-s.ackedIn > edgeproto.FileWindow+edgeproto.FileMaxChunk
	mismatch := s.received > s.size || (d.EOF && s.received != s.size)
	s.mu.Unlock()
	switch {
	case overrun:
		s.fail(edgeproto.FileReasonProtocol)
		return
	case mismatch:
		s.fail(edgeproto.FileReasonSizeMismatch)
		return
	case len(d.Data) == 0 && !d.EOF:
		return
	}
	select {
	case s.input <- fileChunk{d.Data, d.EOF}:
	default:
		s.fail(edgeproto.FileReasonProtocol)
	}
}

// opened tells the server the operation runs: the path worked on, a download's size, and the
// largest frame the Edge accepts.
func (s *fileStream) opened(size int64) bool {
	p, raw := edgeproto.WirePath(s.path)
	return s.send(edgeproto.TypeFileOpened, edgeproto.FileOpened{Path: p, PathRaw: raw, Size: size, Chunk: edgeproto.FileMaxChunk})
}

func (s *fileStream) send(typ string, payload any) bool {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.closing {
		return false
	}
	return s.m.t.write(s.m.ctx, typ, s.id, payload) == nil
}

type fileResult struct {
	reason    string
	bytes     int64
	sha       string
	truncated bool
}

func (s *fileStream) run() {
	m := s.m
	started := time.Now()
	res := s.work()
	s.mu.Lock()
	moved := s.moved
	s.mu.Unlock()
	m.mu.Lock()
	delete(m.streams, s.id)
	m.mu.Unlock()
	if s.op != edgeproto.FileOpList {
		m.wins.settle(s.win, s.reserved, moved)
	}
	m.wins.release(s.win, slotFile)

	var closeFrame *edgeproto.FileClose
	switch res.reason {
	case edgeproto.FileReasonCancelled, edgeproto.TermReasonTunnelLost:
	case edgeproto.FileReasonDone:
		closeFrame = &edgeproto.FileClose{Reason: res.reason, Bytes: res.bytes, SHA256: res.sha, Truncated: res.truncated}
	default:
		closeFrame = &edgeproto.FileClose{Reason: res.reason}
	}
	if closeFrame != nil && m.ctx.Err() == nil {
		_ = m.t.write(m.ctx, edgeproto.TypeFileClose, s.id, closeFrame)
	}
	m.log.Info("file transfer ended", "stream", s.id, "window", s.win.id, "op", s.op, "path", edgeproto.DisplayPath(s.path),
		"bytes", moved, "result", res.reason, "duration", time.Since(started).Round(time.Millisecond).String())
	m.wg.Done()
}

// work runs the helper and relays the stream; it returns how the stream ended. When it returns,
// the helper's pipes are closed and no frame of this stream will be written except the closing one.
func (s *fileStream) work() (res fileResult) {
	m := s.m
	proc, err := m.spawn(m.cfg)
	if err != nil {
		m.log.Warn("starting the file helper failed", "stream", s.id, "user", m.cfg.User, "error", err)
		return fileResult{reason: edgeproto.FileReasonIO}
	}
	// The header reader sets temp; it is read only after helpers.Wait.
	var temp string
	var helpers sync.WaitGroup // goroutines reading or writing the helper's pipes
	defer func() {
		s.sendMu.Lock()
		s.closing = true
		s.sendMu.Unlock()
		close(s.stopped)
		if s.op == edgeproto.FileOpUpload && res.reason != edgeproto.FileReasonDone {
			// Ask the helper to abort: it removes its temporary file. The Edge never removes it
			// itself, as that would be done with the Edge's privileges. A helper that does not
			// exit within abortGrace gets SIGTERM, on which it removes the file too, and then
			// SIGKILL. A stopped helper or hung disk can still leave a temporary file; entries left
			// by an Edge crash are checked at the next startup.
			_ = proc.stdin.Close()
			select {
			case <-proc.exited:
			case <-time.After(abortGrace):
			}
		}
		proc.kill()
		helpers.Wait()
		if temp != "" {
			select {
			case <-proc.exited:
				m.uploads.remove(path.Dir(s.path), temp)
			default:
				// Keep the entry for startup cleanup if the helper's exit is still unconfirmed.
			}
		}
	}()
	ended := func(r string) fileResult { return fileResult{reason: r} }

	br := bufio.NewReaderSize(proc.stdout, edgeproto.FileMaxChunk)
	wirePath, wireRaw := edgeproto.WirePath(s.path)
	reqLine, _ := json.Marshal(helperRequest{Op: s.op, Path: wirePath, PathRaw: wireRaw, Size: s.size, Overwrite: s.overwrite})
	type header struct {
		st     helperStatus
		reason string
	}
	hdrc := make(chan header, 1)
	helpers.Add(1)
	go func() {
		defer helpers.Done()
		if _, err := proc.stdin.Write(append(reqLine, '\n')); err != nil {
			hdrc <- header{reason: edgeproto.FileReasonIO}
			return
		}
		st, reason := readStatus(br)
		if s.op == edgeproto.FileOpUpload && reason == "" {
			if uploadTempNamePattern.MatchString(st.Temp) {
				temp = st.Temp
				m.uploads.add(path.Dir(s.path), temp)
			} else {
				m.log.Warn("上传临时文件名无效，未记入账本", "stream", s.id, "temp", st.Temp)
			}
		}
		hdrc <- header{st, reason}
	}()
	timer := time.NewTimer(edgeproto.FileOpenTimeout)
	defer timer.Stop()
	var hdr header
	select {
	case hdr = <-hdrc:
	case r := <-s.failc:
		return ended(r)
	case <-s.win.expired:
		return ended(edgeproto.FileReasonExpired)
	case <-m.ctx.Done():
		return ended(edgeproto.TermReasonTunnelLost)
	case <-timer.C:
		return ended(edgeproto.FileReasonIO)
	}
	if hdr.reason != "" {
		return ended(hdr.reason)
	}

	done := make(chan fileResult, 1)
	switch s.op {
	case edgeproto.FileOpDownload:
		size := hdr.st.Size
		switch {
		case size < 0:
			return ended(edgeproto.FileReasonIO)
		case size > m.cfg.MaxFileBytes:
			return ended(edgeproto.FileReasonTooLarge)
		case !m.wins.reserve(s.win, size, m.cfg.MaxWindowBytes):
			return ended(edgeproto.FileReasonWindowQuota)
		}
		s.reserved = size
		s.opened(size)
		helpers.Add(1)
		go func() { defer helpers.Done(); done <- s.pumpFile(br, size) }()
	case edgeproto.FileOpList:
		if hdr.st.Count < 0 || hdr.st.Count > edgeproto.FileListMax {
			return ended(edgeproto.FileReasonIO)
		}
		s.opened(0)
		helpers.Add(1)
		go func() { defer helpers.Done(); done <- s.pumpList(br, hdr.st.Count, hdr.st.Truncated) }()
	case edgeproto.FileOpUpload:
		s.opened(0)
		sum := sha256.New()
		helpers.Add(2)
		go func() {
			defer helpers.Done()
			s.feed(proc.stdin, sum)
		}()
		go func() {
			defer helpers.Done()
			st, reason := readStatus(br)
			if reason != "" && st.Error == "" && s.commit.Load() == commitGiven {
				reason = edgeproto.FileReasonUncertain
			}
			if reason == "" {
				if s.commit.Load() != commitGiven {
					reason = edgeproto.FileReasonIO // "in place" before it was told to commit
				} else {
					reason = edgeproto.FileReasonDone
				}
			}
			done <- fileResult{reason: reason}
		}()
		finish := func(r fileResult) fileResult {
			if r.reason == edgeproto.FileReasonDone {
				// The feeder wrote the commit line, so it has hashed every byte.
				r.bytes, r.sha = s.size, hex.EncodeToString(sum.Sum(nil))
			}
			return r
		}
		// After the commit line only the helper knows the outcome: wait for it, ignoring cancels,
		// the window's end and the tunnel, and report what really happened.
		awaitFinal := func() fileResult {
			t := time.NewTimer(commitWait)
			defer t.Stop()
			select {
			case r := <-done:
				return finish(r)
			case <-t.C:
				// No final status in time: the helper is killed, and the file may or may not be in
				// place. Report the unknown outcome explicitly as uncertain.
				m.log.Warn("committed upload gave no final status; the file may or may not be in place", "stream", s.id, "path", edgeproto.DisplayPath(s.path))
				return ended(edgeproto.FileReasonUncertain)
			}
		}
		// giveUp ends the stream for reason r unless the commit was already given.
		giveUp := func(r string) fileResult {
			if s.commit.CompareAndSwap(commitOpen, commitWithdrawn) {
				return ended(r)
			}
			return awaitFinal()
		}
		select {
		case r := <-done:
			return finish(r)
		case <-s.committed:
			return awaitFinal()
		case r := <-s.failc:
			return giveUp(r)
		case <-s.win.expired:
			return giveUp(edgeproto.FileReasonExpired)
		case <-m.ctx.Done():
			return giveUp(edgeproto.TermReasonTunnelLost)
		}
	}
	select {
	case r := <-done:
		return r
	case r := <-s.failc:
		return ended(r)
	case <-s.win.expired:
		return ended(edgeproto.FileReasonExpired)
	case <-m.ctx.Done():
		return ended(edgeproto.TermReasonTunnelLost)
	}
}

// waitRoom waits until n more bytes fit in the unacknowledged window; false when the stream stops.
func (s *fileStream) waitRoom(n int64) (room int64, ok bool) {
	for {
		s.mu.Lock()
		room = int64(s.window) - s.unacked
		s.mu.Unlock()
		if room >= n {
			return room, true
		}
		select {
		case <-s.acked:
		case <-s.stopped:
			return 0, false
		}
	}
}

// sendData sends one file.data frame and counts it as unacknowledged.
func (s *fileStream) sendData(b []byte) bool {
	s.mu.Lock()
	s.unacked += int64(len(b))
	s.mu.Unlock()
	return s.send(edgeproto.TypeFileData, edgeproto.FileData{Data: b})
}

// pumpFile relays exactly size bytes of a download, keeping at most s.window unacknowledged:
// with the window full it stops reading, so the helper blocks rather than the tunnel.
func (s *fileStream) pumpFile(br *bufio.Reader, size int64) fileResult {
	sum := sha256.New()
	buf := make([]byte, s.chunk)
	for remaining := size; remaining > 0; {
		room, ok := s.waitRoom(1)
		if !ok {
			return fileResult{reason: edgeproto.FileReasonCancelled}
		}
		n, err := br.Read(buf[:int(min(room, int64(len(buf)), remaining))])
		if n > 0 {
			sum.Write(buf[:n])
			remaining -= int64(n)
			s.mu.Lock()
			s.moved += int64(n)
			s.mu.Unlock()
			if !s.sendData(buf[:n]) {
				return fileResult{reason: edgeproto.FileReasonCancelled}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return fileResult{reason: edgeproto.FileReasonSizeMismatch}
			}
			return fileResult{reason: edgeproto.FileReasonIO}
		}
	}
	if _, reason := readStatus(br); reason != "" {
		return fileResult{reason: reason}
	}
	return fileResult{reason: edgeproto.FileReasonDone, bytes: size, sha: hex.EncodeToString(sum.Sum(nil))}
}

// pumpList relays count directory entries, each checked and encoded again by the Edge, packed as
// JSON lines into frames of at most s.chunk bytes.
func (s *fileStream) pumpList(br *bufio.Reader, count int, truncated bool) fileResult {
	var chunk []byte
	var total int64
	flush := func() bool {
		if _, ok := s.waitRoom(int64(len(chunk))); !ok {
			return false
		}
		total += int64(len(chunk))
		ok := s.sendData(chunk)
		chunk = nil
		return ok
	}
	for range count {
		line, err := readLine(br, helperEntryMax)
		if err != nil {
			return fileResult{reason: edgeproto.FileReasonIO}
		}
		var e edgeproto.FileEntry
		if decodeStrict(line, &e) != nil || !validEntry(e) {
			return fileResult{reason: edgeproto.FileReasonIO}
		}
		out, _ := json.Marshal(e)
		out = append(out, '\n')
		if len(chunk)+len(out) > s.chunk && !flush() {
			return fileResult{reason: edgeproto.FileReasonCancelled}
		}
		chunk = append(chunk, out...)
	}
	if len(chunk) > 0 && !flush() {
		return fileResult{reason: edgeproto.FileReasonCancelled}
	}
	if _, reason := readStatus(br); reason != "" {
		return fileResult{reason: reason}
	}
	return fileResult{reason: edgeproto.FileReasonDone, bytes: total, truncated: truncated}
}

// feed writes an upload's bytes to the helper and acknowledges them once written; a helper (or a
// disk) that does not keep up blocks only this goroutine, and the missing acks stop the server.
// After the server's last frame it writes the commit line and closes stdin. A write error ends
// it quietly: the helper's final status line says why.
func (s *fileStream) feed(stdin io.WriteCloser, sum io.Writer) {
	var pending int64
	sendAck := func() {
		if pending == 0 {
			return
		}
		s.mu.Lock()
		s.ackedIn += pending
		s.mu.Unlock()
		s.send(edgeproto.TypeFileAck, edgeproto.FileAck{Bytes: int(pending)})
		pending = 0
	}
	for {
		select {
		case c := <-s.input:
			if len(c.data) > 0 {
				if _, err := stdin.Write(c.data); err != nil {
					return
				}
				sum.Write(c.data)
				pending += int64(len(c.data))
				s.mu.Lock()
				s.moved += int64(len(c.data))
				s.mu.Unlock()
			}
			if c.eof {
				sendAck()
				if !s.commit.CompareAndSwap(commitOpen, commitGiven) {
					return // the stream gave up first; the helper is told to abort
				}
				close(s.committed)
				if _, err := io.WriteString(stdin, helperCommit); err != nil {
					return
				}
				_ = stdin.Close()
				return
			}
			if pending >= s.inWindow/4 || len(s.input) == 0 {
				sendAck()
			}
		case <-s.stopped:
			return
		}
	}
}
