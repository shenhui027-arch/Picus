package edge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/edgeproto"
)

// TerminalConfig is the owner's terminal switch (--allow-terminal and friends) after ResolveTerminal
// checked it against this machine. The zero value is "off".
type TerminalConfig struct {
	Enabled bool
	User    string
	Shell   string
	// Root lets an approver grant root sessions (--terminal-allow-root). The root shell runs in
	// the helper, not in this process (see rootshell.go).
	Root bool
	// File transfer, each direction a separate switch of the owner; both need Enabled.
	AllowUpload, AllowDownload bool
	MaxFileBytes               int64 // one file
	MaxWindowBytes             int64 // all transfers of one window

	uid, gid uint32
	groups   []uint32 // supplementary groups, from /etc/group
	home     string

	privilegedGroups []string
}

// Privileged reports whether the terminal user belongs to a group that amounts to root.
func (c TerminalConfig) Privileged() bool { return len(c.privilegedGroups) > 0 }

// scope probes current pty availability on every facts report so repairs are picked up.
// When supplied, snapshot receives that same result for the capability report.
func (c TerminalConfig) scope(snapshot ...*PTYInfo) *edgeproto.TerminalScope {
	if !c.Enabled {
		return &edgeproto.TerminalScope{}
	}
	pty := theHost().RefreshPTY(c)
	if len(snapshot) > 0 {
		*snapshot[0] = pty
	}
	scope := &edgeproto.TerminalScope{Enabled: true, User: c.User, Shell: c.Shell,
		Privileged: c.Privileged(), PrivilegedGroups: c.privilegedGroups,
		Upload: c.AllowUpload, Download: c.AllowDownload, MaxFileBytes: c.MaxFileBytes, MaxWindowBytes: c.MaxWindowBytes}
	if pty.Probed && !pty.OK {
		scope.Unavailable = "打不开伪终端：" + pty.Err
	}
	if c.Root {
		scope.RootUnavailable = rootHelperProblem()
		scope.Root = scope.RootUnavailable == ""
	}
	return scope
}

// rootHelperProblem says why root shells cannot be opened now ("" when they can): the helper's
// socket must exist and be a socket. Tests replace it.
var rootHelperProblem = func() string {
	info, err := os.Stat(RootShellSocket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return fmt.Sprintf("没有 root 会话助手（%s）：用安装脚本加 --terminal-allow-root 重新安装", RootShellSocket)
	}
	return ""
}

// probeTerminal is how the Edge checks that a pty can be opened here (probePty); tests replace it.
var probeTerminal = probePty

// terminalCheckFile, in the state directory, holds the outcome of the startup terminal check so
// the installer can show it: the check runs here, inside the Edge's own unit and sandbox.
const terminalCheckFile = "terminal.json"

// RecordTerminalCheck writes the startup PTY probe's outcome to
// <stateDir>/terminal.json as {"unavailable": "<why, or empty>", "checked_at": "<RFC 3339>"}, mode
// 0600, replaced atomically. With the terminal off it removes the file. It returns why terminals
// cannot be opened here, "" when they can.
func RecordTerminalCheck(stateDir string, c TerminalConfig) (string, error) {
	path := filepath.Join(stateDir, terminalCheckFile)
	if !c.Enabled {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", nil
	}
	why := ""
	if pty := theHost().RefreshPTY(c); pty.Probed && !pty.OK {
		why = "打不开伪终端：" + pty.Err
	}
	raw, err := json.Marshal(map[string]string{"unavailable": why, "checked_at": time.Now().UTC().Format(time.RFC3339)})
	if err != nil {
		return why, err
	}
	tmp, err := os.CreateTemp(stateDir, ".terminal-*")
	if err != nil {
		return why, err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return why, err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return why, err
	}
	if err := tmp.Close(); err != nil {
		return why, err
	}
	return why, os.Rename(tmp.Name(), path)
}

// TransferOptions are the owner's file transfer switches (--terminal-allow-upload and friends).
type TransferOptions struct {
	Upload, Download             bool
	MaxFileBytes, MaxWindowBytes int64
}

// DefaultTransferOptions allows no transfer, with the default limits.
func DefaultTransferOptions() TransferOptions {
	return TransferOptions{MaxFileBytes: edgeproto.FileDefaultMaxFile, MaxWindowBytes: edgeproto.FileDefaultMaxAll}
}

// ResolveTerminal checks the terminal flags at startup; an error means the Edge must not start.
func ResolveTerminal(enabled bool, user, shell string, allowRoot bool, files TransferOptions) (TerminalConfig, error) {
	if files.MaxFileBytes <= 0 || files.MaxWindowBytes <= 0 {
		return TerminalConfig{}, errors.New("--terminal-max-file-mb 和 --terminal-max-window-mb 必须是正数")
	}
	if !enabled {
		if user != "" || shell != "" || allowRoot || files.Upload || files.Download {
			return TerminalConfig{}, errors.New("--terminal-user、--terminal-shell、--terminal-allow-root、--terminal-allow-upload 和 --terminal-allow-download 需要同时指定 --allow-terminal")
		}
		return TerminalConfig{}, nil
	}
	cfg, err := resolveTerminalHost(user, shell, allowRoot)
	if err != nil {
		return TerminalConfig{}, err
	}
	cfg.AllowUpload, cfg.AllowDownload = files.Upload, files.Download
	cfg.MaxFileBytes, cfg.MaxWindowBytes = files.MaxFileBytes, files.MaxWindowBytes
	return cfg, nil
}

// passwdEntry is one line of /etc/passwd.
type passwdEntry struct {
	uid, gid    uint32
	home, shell string
}

// lookupPasswd finds user in the contents of /etc/passwd. Users only known to NSS modules (LDAP,
// SSSD) are not found on purpose: the Edge reads files rather than linking libc.
func lookupPasswd(passwd, user string) (passwdEntry, error) {
	sc := bufio.NewScanner(strings.NewReader(passwd))
	for sc.Scan() {
		f := strings.Split(sc.Text(), ":")
		if len(f) != 7 || f[0] != user {
			continue
		}
		uid, err1 := strconv.ParseUint(f[2], 10, 32)
		gid, err2 := strconv.ParseUint(f[3], 10, 32)
		if err1 != nil || err2 != nil {
			return passwdEntry{}, fmt.Errorf("/etc/passwd 里用户 %s 的 uid/gid 无法解析", user)
		}
		return passwdEntry{uid: uint32(uid), gid: uint32(gid), home: f[5], shell: f[6]}, nil
	}
	return passwdEntry{}, fmt.Errorf("/etc/passwd 里没有用户 %s", user)
}

// listedShell reports whether shell is one of the lines of /etc/shells, compared exactly.
func listedShell(shells, shell string) bool {
	sc := bufio.NewScanner(strings.NewReader(shells))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.HasPrefix(line, "#") && line == shell {
			return true
		}
	}
	return false
}

// privilegedGroups amount to root on the host: their members can take it over (a container
// runtime's socket, raw disks, sudo). gid 0 counts too, whatever it is called.
var privilegedGroups = map[string]bool{
	"docker": true, "lxd": true, "incus-admin": true, "disk": true, "sudo": true, "wheel": true, "libvirt": true,
}

// userGroups lists gid and the groups of /etc/group that name user as a member, and the names of
// those among them that amount to root.
func userGroups(group, user string, gid uint32) (gids []uint32, privileged []string) {
	gids = []uint32{gid}
	if gid == 0 {
		privileged = append(privileged, "gid 0")
	}
	sc := bufio.NewScanner(strings.NewReader(group))
	for sc.Scan() {
		f := strings.Split(sc.Text(), ":")
		if len(f) != 4 {
			continue
		}
		id, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			continue
		}
		member := uint32(id) == gid
		if !member {
			for _, m := range strings.Split(f[3], ",") {
				if m == user {
					member = true
					gids = append(gids, uint32(id))
					break
				}
			}
		}
		if member && (privilegedGroups[f[0]] || (id == 0 && gid != 0)) {
			privileged = append(privileged, f[0])
		}
	}
	return gids, privileged
}

// resolveTerminalScope is the part of ResolveTerminal that only needs file contents.
func resolveTerminalScope(user, shell string, allowRoot bool, passwd, shells, group string) (TerminalConfig, error) {
	if user == "" {
		return TerminalConfig{}, errors.New("--allow-terminal 需要用 --terminal-user 指定终端以哪个系统用户运行")
	}
	if strings.ContainsAny(user, ":\n") {
		return TerminalConfig{}, fmt.Errorf("用户名不正确：%q", user)
	}
	entry, err := lookupPasswd(passwd, user)
	if err != nil {
		return TerminalConfig{}, err
	}
	if entry.uid == 0 {
		return TerminalConfig{}, fmt.Errorf("用户 %s 是 root（uid 0）：终端用户必须是普通用户；需要 root 时加 --terminal-allow-root，由审批人逐次授权", user)
	}
	gids, privilegedIn := userGroups(group, user, entry.gid)
	if len(privilegedIn) > 0 && !allowRoot {
		return TerminalConfig{}, fmt.Errorf("用户 %s 属于等同 root 的组（%s）；确要这样运行终端，需同时指定 --terminal-allow-root", user, strings.Join(privilegedIn, "、"))
	}
	if shell == "" {
		shell = entry.shell
	}
	if !filepath.IsAbs(shell) || filepath.Clean(shell) != shell {
		return TerminalConfig{}, fmt.Errorf("shell 必须是规范的绝对路径：%q", shell)
	}
	if !listedShell(shells, shell) {
		return TerminalConfig{}, fmt.Errorf("shell %s 不在 /etc/shells 里，不能用作登录 shell", shell)
	}
	return TerminalConfig{
		Enabled: true, User: user, Shell: shell, Root: allowRoot,
		uid: entry.uid, gid: entry.gid, groups: gids, home: entry.home,
		privilegedGroups: privilegedIn,
	}, nil
}

// Capability numbers (linux/capability.h) the Edge needs to start a shell as another user and to
// kill what that shell leaves behind.
const (
	capKill   = 5
	capSetgid = 6
	capSetuid = 7
)

// missingCaps returns the names of the capabilities the effective set eff lacks.
func missingCaps(eff uint64) []string {
	var missing []string
	for _, c := range []struct {
		bit  uint
		name string
	}{{capSetuid, "CAP_SETUID"}, {capSetgid, "CAP_SETGID"}, {capKill, "CAP_KILL"}} {
		if eff&(1<<c.bit) == 0 {
			missing = append(missing, c.name)
		}
	}
	return missing
}

// shellProcess is a shell running on a pty.
type shellProcess interface {
	io.ReadWriter // the pty: output and keystrokes
	Resize(cols, rows int) error
	// Exited is closed when the shell process has exited (it is not reaped until Terminate).
	Exited() <-chan struct{}
	// Terminate closes the pty, hangs up and then kills everything in the shell's session, and
	// reaps the shell; it returns the shell's exit code (-1 when it was killed by a signal).
	Terminate() int
}

// spawnFunc starts cfg's shell on a new pty of the given size.
type spawnFunc func(cfg TerminalConfig, cols, rows int) (shellProcess, error)

// spawnRootShell asks the root shell helper for a root login shell on a new pty of the given
// size that the helper ends after limit at the latest; shell is the program it runs.
var spawnRootShell func(cols, rows int, limit time.Duration) (proc shellProcess, shell string, err error) = startRootShell

// outputDrain is how long a shell that exited by itself gets for its last output to be sent
// before the pty is closed.
const outputDrain = 250 * time.Millisecond

// terminals runs the terminal sessions of one tunnel. Everything it is handed comes from the read
// loop, which it never blocks: shells start on their own goroutines, refusals are written by one.
type terminals struct {
	cfg      TerminalConfig
	spawn    spawnFunc
	wins     *windowTable
	t        *tunnel
	log      *slog.Logger
	ctx      context.Context // the tunnel's; when it ends every session is killed
	outcomes *outcomes

	refusals *refuser

	mu       sync.Mutex
	sessions map[string]*termSession
	closed   bool // set by wait; no session starts afterwards
	wg       sync.WaitGroup
}

type refusal struct {
	typ, id string
	payload any
}

// refusalQueue bounds the refusals waiting to be written; past it they are dropped, and the
// server gives up on its own after edgeproto.TermOpenTimeout (FileOpenTimeout).
const refusalQueue = 16

// refuser writes refusals from one goroutine, so a flood of opens costs no goroutines.
type refuser struct {
	q chan refusal
}

func newRefuser(ctx context.Context, t *tunnel, wg *sync.WaitGroup) *refuser {
	r := &refuser{q: make(chan refusal, refusalQueue)}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case f := <-r.q:
				_ = t.write(ctx, f.typ, f.id, f.payload)
			case <-ctx.Done():
				return
			}
		}
	}()
	return r
}

func (r *refuser) refuse(typ, id string, payload any) {
	select {
	case r.q <- refusal{typ, id, payload}:
	default:
	}
}

func newTerminals(ctx context.Context, cfg TerminalConfig, spawn spawnFunc, wins *windowTable, t *tunnel, log *slog.Logger, results *outcomes) *terminals {
	m := &terminals{cfg: cfg, spawn: spawn, wins: wins, t: t, log: log, ctx: ctx, outcomes: results, sessions: map[string]*termSession{}}
	m.refusals = newRefuser(ctx, t, &m.wg)
	return m
}

func (m *terminals) refuse(id, reason string) {
	m.refusals.refuse(edgeproto.TypeTermClose, id, edgeproto.TermClose{Reason: reason})
}

func (m *terminals) get(id string) *termSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

// handle takes one term.* frame from the read loop.
func (m *terminals) handle(env edgeproto.Envelope) {
	if env.Type == edgeproto.TypeTermOpen {
		m.open(env)
		return
	}
	s := m.get(env.ID)
	if s == nil {
		return // already over, or never opened
	}
	switch env.Type {
	case edgeproto.TypeTermData:
		var data edgeproto.TermData
		if json.Unmarshal(env.Payload, &data) != nil || len(data.Data) > edgeproto.TermMaxChunk {
			s.fail(edgeproto.TermReasonProtocol)
			return
		}
		if len(data.Data) == 0 {
			return
		}
		select {
		case s.input <- data.Data:
		default:
			s.fail(edgeproto.TermReasonInputOverflow)
		}
	case edgeproto.TypeTermAck:
		var ack edgeproto.TermAck
		if json.Unmarshal(env.Payload, &ack) != nil {
			s.fail(edgeproto.TermReasonProtocol)
			return
		}
		s.ack(ack.Bytes)
	case edgeproto.TypeTermResize:
		var size edgeproto.TermResize
		if json.Unmarshal(env.Payload, &size) != nil {
			s.fail(edgeproto.TermReasonProtocol)
			return
		}
		s.resize(clampSize(size.Cols, size.Rows))
	case edgeproto.TypeTermClose:
		s.fail(edgeproto.TermReasonClosed)
	}
}

func clampSize(cols, rows int) (int, int) {
	return min(max(cols, edgeproto.TermMinCols), edgeproto.TermMaxCols), min(max(rows, edgeproto.TermMinRows), edgeproto.TermMaxRows)
}

func (m *terminals) open(env edgeproto.Envelope) {
	if !m.cfg.Enabled {
		m.refuse(env.ID, edgeproto.TermReasonDisabled)
		return
	}
	var req edgeproto.TermOpen
	if env.ID == "" || json.Unmarshal(env.Payload, &req) != nil || req.Window == "" || req.RemainingSeconds <= 0 ||
		req.User == "" || req.Shell == "" {
		m.refuse(env.ID, edgeproto.TermReasonBadRequest)
		return
	}
	if req.Root != nil {
		if !m.cfg.Root || req.Root.Window != req.Window {
			m.refuse(env.ID, edgeproto.TermReasonRootUnavailable)
			return
		}
		if req.Root.ExpiresAt <= time.Now().Unix() {
			m.refuse(env.ID, edgeproto.TermReasonRootExpired)
			return
		}
	}
	// The scope the approver saw must still match, including when they granted a root shell.
	if req.User != m.cfg.User || req.Shell != m.cfg.Shell {
		m.refuse(env.ID, edgeproto.TermReasonScopeChanged)
		return
	}
	cols, rows := clampSize(req.Cols, req.Rows)

	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return // the tunnel is going down
	}
	if existing := m.sessions[env.ID]; existing != nil {
		// The server reuses a live stream id: something is badly wrong on its side, so end that
		// stream too rather than leave a shell the server can no longer tell apart. Its close
		// frame is the answer to both.
		m.mu.Unlock()
		existing.fail(edgeproto.TermReasonBadRequest)
		return
	}
	w, reason := m.wins.acquire(req.Window, req.RemainingSeconds, slotShell)
	if w == nil {
		m.mu.Unlock()
		m.refuse(env.ID, reason)
		return
	}
	s := &termSession{
		m: m, id: env.ID, cols: cols, rows: rows, win: w, root: req.Root,
		input:   make(chan []byte, edgeproto.TermInputQueue),
		failc:   make(chan string, 1),
		acked:   make(chan struct{}, 1),
		stopped: make(chan struct{}),
	}
	m.sessions[env.ID] = s
	m.wg.Add(1)
	m.mu.Unlock()
	go s.run(req.CaptureNonce)
}

// wait returns once every session has been torn down; the tunnel's context must have ended.
func (m *terminals) wait() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.wg.Wait()
}

// termSession is one shell. Its run goroutine owns the lifecycle; the read loop only queues input,
// counts acks and reports failures through failc, whose first value decides how it ends.
type termSession struct {
	m       *terminals
	id      string
	win     *window
	root    *edgeproto.RootGrant
	input   chan []byte
	failc   chan string
	acked   chan struct{} // wakes a pump waiting for the window; capacity 1
	stopped chan struct{} // closed when teardown starts

	mu         sync.Mutex
	proc       shellProcess // nil until the shell runs
	cols, rows int
	unacked    int // output bytes sent and not yet acknowledged

	sendMu  sync.Mutex // orders output frames before the closing frame
	closing bool       // guarded by sendMu: no frame for this stream may follow
}

func (s *termSession) fail(reason string) {
	select {
	case s.failc <- reason:
	default:
	}
}

func (s *termSession) ack(n int) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	s.unacked = max(s.unacked-n, 0)
	s.mu.Unlock()
	select {
	case s.acked <- struct{}{}:
	default:
	}
}

func (s *termSession) resize(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cols, s.rows = cols, rows
	if s.proc != nil {
		_ = s.proc.Resize(cols, rows)
	}
}

// send writes one frame for this stream unless its closing frame has been written.
func (s *termSession) send(typ string, payload any) bool {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.closing {
		return false
	}
	return s.m.t.write(s.m.ctx, typ, s.id, payload) == nil
}

func (s *termSession) run(nonce string) {
	m := s.m
	defer func() {
		m.mu.Lock()
		delete(m.sessions, s.id)
		m.mu.Unlock()
		m.wins.release(s.win, slotShell)
		m.wg.Done()
	}()
	s.mu.Lock()
	cols, rows := s.cols, s.rows
	s.mu.Unlock()
	user, shell := m.cfg.User, m.cfg.Shell
	var proc shellProcess
	var capture string
	var err error
	var rootExpired <-chan time.Time
	if s.root != nil {
		limit := time.Until(time.Unix(s.root.ExpiresAt, 0))
		if limit <= 0 {
			s.send(edgeproto.TypeTermClose, edgeproto.TermClose{Reason: edgeproto.TermReasonRootExpired})
			return
		}
		timer := time.NewTimer(limit)
		defer timer.Stop()
		rootExpired = timer.C
		user = "root"
		proc, shell, err = spawnRootShell(cols, rows, limit)
		if err != nil {
			m.outcomes.fail(edgeproto.CapTerminalRoot, edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, err.Error())
			m.log.Warn("starting the root terminal shell failed", "stream", s.id, "window", s.win.id,
				"session", s.root.Session, "requester", s.root.Requester, "user", user, "error", err)
			s.send(edgeproto.TypeTermClose, edgeproto.TermClose{Reason: edgeproto.TermReasonRootUnavailable})
			return
		}
		m.outcomes.ok(edgeproto.CapTerminalRoot)
	} else {
		if nonce != "" && filepath.Base(shell) == "bash" {
			proc, capture, err = startShellCapture(m.cfg, cols, rows, nonce)
		} else {
			proc, err = m.spawn(m.cfg, cols, rows)
		}
		if err != nil {
			m.outcomes.fail(edgeproto.CapTerminal, edgeproto.StateUnavailable, edgeproto.ReasonPermissionDenied, err.Error())
			m.log.Warn("starting the terminal shell failed", "stream", s.id, "user", user, "error", err)
			s.send(edgeproto.TypeTermClose, edgeproto.TermClose{Reason: edgeproto.TermReasonSpawnFailed})
			return
		}
		m.outcomes.ok(edgeproto.CapTerminal)
	}
	s.mu.Lock()
	s.proc = proc
	if s.cols != cols || s.rows != rows {
		_ = proc.Resize(s.cols, s.rows)
	}
	s.mu.Unlock()
	started := time.Now()
	var reason string
	if s.root != nil {
		m.log.Info("root terminal session started", "stream", s.id, "window", s.win.id, "user", user, "shell", shell,
			"root", true, "session", s.root.Session, "requester", s.root.Requester, "expires_at", s.root.ExpiresAt)
		// A deadline may have passed while the helper was opening the pty.
		select {
		case <-rootExpired:
			reason = edgeproto.TermReasonRootExpired
		case <-s.win.expired:
			reason = edgeproto.TermReasonWindowExpired
		default:
		}
	} else {
		m.log.Info("terminal session started", "stream", s.id, "window", s.win.id, "user", user, "shell", shell)
	}
	if reason == "" {
		s.send(edgeproto.TypeTermOpened, edgeproto.TermOpened{User: user, Shell: shell, Root: s.root != nil, Capture: capture})

		pumped := make(chan struct{})
		go func() { defer close(pumped); s.pump(proc) }()
		go s.feed(proc)

		select {
		case <-proc.Exited():
			reason = edgeproto.TermReasonExit
			select { // let the shell's last words out
			case <-pumped:
			case <-time.After(outputDrain):
			}
		case <-s.win.expired:
			reason = edgeproto.TermReasonWindowExpired
		case <-rootExpired:
			reason = edgeproto.TermReasonRootExpired
		case reason = <-s.failc:
		case <-m.ctx.Done():
			reason = edgeproto.TermReasonTunnelLost
		}
	}

	s.sendMu.Lock()
	s.closing = true
	s.sendMu.Unlock()
	close(s.stopped)
	code := proc.Terminate()

	var closeFrame *edgeproto.TermClose
	switch reason {
	case edgeproto.TermReasonClosed, edgeproto.TermReasonTunnelLost:
		// The server asked, or there is nobody left to tell.
	case edgeproto.TermReasonExit:
		closeFrame = &edgeproto.TermClose{Reason: reason, ExitCode: &code}
	default:
		closeFrame = &edgeproto.TermClose{Reason: reason}
	}
	if closeFrame != nil && m.ctx.Err() == nil {
		_ = m.t.write(m.ctx, edgeproto.TypeTermClose, s.id, closeFrame)
	}
	args := []any{"stream", s.id, "window", s.win.id, "user", user, "shell", shell, "duration", time.Since(started).Round(time.Second).String(), "reason", reason}
	if s.root != nil {
		args = append(args, "root", true, "session", s.root.Session, "requester", s.root.Requester)
	}
	if reason == edgeproto.TermReasonExit {
		args = append(args, "exit_code", code)
	}
	m.log.Info("terminal session ended", args...)
}

// pump copies pty output to the server, keeping at most TermWindow bytes unacknowledged: when the
// window is full it stops reading, so the program writing to the terminal blocks, not the tunnel.
func (s *termSession) pump(proc shellProcess) {
	buf := make([]byte, edgeproto.TermMaxChunk)
	for {
		s.mu.Lock()
		room := edgeproto.TermWindow - s.unacked
		s.mu.Unlock()
		if room <= 0 {
			select {
			case <-s.acked:
				continue
			case <-s.stopped:
				return
			}
		}
		n, err := proc.Read(buf[:min(room, len(buf))])
		if n > 0 {
			s.mu.Lock()
			s.unacked += n
			s.mu.Unlock()
			if !s.send(edgeproto.TypeTermData, edgeproto.TermData{Data: buf[:n]}) {
				return
			}
		}
		if err != nil {
			return // the pty was closed or hung up
		}
	}
}

// feed writes queued keystrokes to the pty; a shell that does not read blocks only this goroutine.
func (s *termSession) feed(proc shellProcess) {
	for {
		select {
		case data := <-s.input:
			if _, err := proc.Write(data); err != nil {
				return
			}
		case <-s.stopped:
			return
		}
	}
}
