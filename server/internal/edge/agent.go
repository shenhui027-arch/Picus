// Package edge is the picus-edge agent that runs on a managed machine.
//
// It enrolls once with a one-time token, then keeps a WebSocket tunnel open to the server: it
// reports host facts and a heartbeat with basic usage figures, and answers the requests the server
// sends down the tunnel: "ping", the read-only topology methods ("topology.observe",
// "snmp.probe", "snmp.walk_profile"), the read-only inspection ("inspect.run") and read-only Kubernetes
// requests ("kube.get", forwarded only to the --kube-api address). It also records every restart
// of this machine's services, containers and bare processes, which the server pulls with
// "restarts.list" (restarts.go). The wire format lives in package edgeproto.
//
// It never listens on a port. By default it does not execute commands the server sends: a request
// only selects one of the built-in methods and carries data, never a program or arguments. Read-only,
// the Edge starts these external programs with fixed arguments: lldpcli (what the LLDP daemon
// already knows), systemctl is-active (the service check of an inspection, using actionPath), and
// for the restart records journalctl (following the system journal) and systemctl show.
//
// The machine's owner configures the scope of approved actions and certificate checks through
// --allow-actions (the action master switch), --action-units, --action-clean-dirs and
// --inspect-cert-targets. The default scope allows nothing. For "action.run", the Edge builds the
// steps from its own fixed catalog in package actioncatalog and refuses anything outside its scope
// or different from what a person approved on the platform.
//
// The one exception is the terminal, off unless the owner starts the Edge with --allow-terminal and
// names the system user (--terminal-user) its shells run as: then a person whose terminal request
// was approved on the platform gets an interactive shell on a pty, as that user and never as one
// the server names (terminal.go). Without the switch every terminal is refused. Within an approved
// terminal window, and only for the directions the owner allowed (--terminal-allow-upload,
// --terminal-allow-download), files move as that same user, in a helper process of that user
// (files.go).
// Credentials and tokens are never logged, and neither is anything typed into or printed by a terminal.
package edge

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sync/semaphore"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// ErrRevoked is returned only for a 401 with edgeproto.RevokedHeader: the device was removed
// from the platform and must enroll again.
var ErrRevoked = errors.New("设备已在平台上移除，凭据已作废，需要重新注册")

// errUnknownCredential is a retryable 401 with edgeproto.UnknownCredentialHeader.
var errUnknownCredential = errors.New("平台没有这个凭据，可能正在恢复数据，将继续重试")

// errRejected is a 401 without either credential marker, for example from a proxy or WAF; it is retried.
var errRejected = errors.New("平台拒绝了连接（401）但没有标识为吊销，将继续重试")

const (
	writeTimeout = 10 * time.Second
	dialTimeout  = 15 * time.Second
	readLimit    = 1 << 20

	// defaultMaxInFlight bounds the requests one tunnel works on at once; the next one is refused
	// with errBusy rather than queued, so a slow SNMP walk cannot pile work up on a small machine.
	defaultMaxInFlight = 8
)

// errBusy is what the server sees when the Edge is already working on its maximum of requests.
const errBusy = "busy"

// Method answers one request method. params is the request's raw params (may be empty). The result
// is encoded to JSON as the response; an error becomes the response's error text, so it must not
// contain credentials. ctx ends when the tunnel drops.
type Method = func(ctx context.Context, params json.RawMessage) (any, error)

// Agent keeps the tunnel to the server. Zero timing fields take their production defaults.
type Agent struct {
	Server     string // http(s) address of the platform
	Insecure   bool   // accept a plain http:// Server (lab on a trusted network only)
	Credential string
	Version    string
	Log        *slog.Logger
	// Scope is what the machine's owner lets the platform do here; the zero value allows nothing.
	Scope actioncatalog.Scope
	// RestartHelper is the restart helper's socket (--action-helper), "" for none.
	RestartHelper string
	// RestartHelperCheckFailure is the first failed helper check at startup, if any.
	RestartHelperCheckFailure string
	// ChangeHelper is the change helper's socket (--change-helper, change_helper.go), "" for none.
	ChangeHelper string
	// ChangeHelperCheckFailure records the helper's startup grant or connectivity problem.
	ChangeHelperCheckFailure string
	// Kube forwards read-only requests to the Kubernetes API the owner configured (--kube-api); nil
	// answers kube.get with edgeproto.KubeErrNotConfigured.
	Kube *KubeProxy
	// Terminal is the owner's terminal switch, checked by ResolveTerminal; the zero value refuses
	// every terminal.
	Terminal TerminalConfig
	// Containers is the owner's switch for listing this machine's containers; the zero value
	// collects none.
	Containers ContainerConfig
	// SkillTools is the owner's grant for skill tools; the zero value refuses every call.
	SkillTools SkillToolConfig
	// Managed is the owner's declared managed paths; the zero value declares none.
	Managed ManagedConfig
	// StateDir holds connection status, restart watcher state and operation ledgers.
	StateDir string

	// restarts holds the restart records until the server pulls them; set by defaults together
	// with the default methods, and nil (no watchers) when a test supplies its own methods.
	restarts *restartLog
	tcpRTT   *tcpRTTHistory
	outcomes outcomes

	// methods answers the server's requests by method name. Nil selects DefaultMethods plus the
	// scoped Executor; an absent method is answered with CodeUnimplemented.
	methods     map[string]Method
	skillRunner *skillToolRunner
	// spawn starts a terminal's shell; nil selects the pty-backed startShell.
	spawn spawnFunc
	// fileSpawn starts a file helper as the terminal user; nil selects startFileHelper.
	fileSpawn helperSpawnFunc
	// uploads records in-progress uploads across tunnels and restarts; initialized by Run.
	uploads *uploadLedger
	// wins is the Edge's clock for terminal windows; it outlives every tunnel.
	wins *windowTable
	// factsPTY is refreshed and read by the facts send loop only.
	factsPTY PTYInfo
	// lastOversizedFacts deduplicates dropped-frame warnings across reconnects.
	lastOversizedFacts [sha256.Size]byte

	// connectionsStamp is how the connections file looked at the last heartbeat; send loop only.
	change             *ChangeExecutor
	actionLedger       *ActionLedger
	connectionsStamp   string
	connectionsStamped bool
	// maxInFlight caps the requests handled at once; default 8.
	maxInFlight int

	HeartbeatInterval time.Duration // default edgeproto.HeartbeatInterval
	FactsInterval     time.Duration // default edgeproto.FactsInterval
	MinBackoff        time.Duration // default 1s
	MaxBackoff        time.Duration // default edgeproto.MaxBackoff
	StableAfter       time.Duration // a tunnel held this long resets the backoff; default 1 minute
	rejectLogEvery    time.Duration // default 10 minutes
}

func (a *Agent) defaults() {
	if a.RestartHelperCheckFailure != "" {
		a.outcomes.fail(edgeproto.CapAction, edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied, a.RestartHelperCheckFailure)
	}
	if a.Log == nil {
		a.Log = slog.Default()
	}
	if a.HeartbeatInterval <= 0 {
		a.HeartbeatInterval = edgeproto.HeartbeatInterval
	}
	if a.FactsInterval <= 0 {
		a.FactsInterval = edgeproto.FactsInterval
	}
	if a.MinBackoff <= 0 {
		a.MinBackoff = time.Second
	}
	if a.MaxBackoff <= 0 {
		a.MaxBackoff = edgeproto.MaxBackoff
	}
	if a.StableAfter <= 0 {
		a.StableAfter = time.Minute
	}
	if a.rejectLogEvery <= 0 {
		a.rejectLogEvery = 10 * time.Minute
	}
	if a.methods == nil {
		a.methods = DefaultMethods()
		ex := &Executor{Scope: a.Scope, Log: a.Log, RestartHelper: a.RestartHelper}
		if a.StateDir != "" {
			a.actionLedger = &ActionLedger{Dir: filepath.Join(a.StateDir, "action-ledger")}
			ex.ActionLedger = a.actionLedger
			a.methods[edgeproto.MethodActionOp] = ex.ActionOp
		}
		a.methods[edgeproto.MethodActionRun] = ex.RunAction
		a.methods[edgeproto.MethodInspectRun] = ex.RunInspection
		if hasChangeGrants(a.Scope) {
			a.change = &ChangeExecutor{
				Executor: ex, Helper: a.ChangeHelper, Ledger: &ChangeLedger{Dir: filepath.Join(a.StateDir, "change-ledger")},
				terminalOpen: func() bool {
					a.wins.mu.Lock()
					defer a.wins.mu.Unlock()
					return a.wins.shells != 0 || a.wins.files != 0
				},
			}
			a.methods[edgeproto.MethodChangePrecheck] = a.change.Precheck
			a.methods[edgeproto.MethodChangeRun] = a.change.Run
			a.methods[edgeproto.MethodChangeOp] = a.change.Op
		}
		kube := a.Kube
		if kube == nil {
			kube = &KubeProxy{}
		}
		a.methods[edgeproto.MethodKubeGet] = func(ctx context.Context, params json.RawMessage) (any, error) {
			result, err := kube.Get(ctx, params)
			switch {
			case err == nil:
				a.outcomes.ok(edgeproto.CapKube)
			case ctx.Err() == nil && strings.HasPrefix(err.Error(), edgeproto.KubeErrUnreachable+": "):
				a.outcomes.fail(edgeproto.CapKube, edgeproto.StateUnavailable, edgeproto.ReasonTemporaryFailure, err.Error())
			}
			return result, err
		}
		containers := a.Containers
		if runtime.GOOS == "linux" {
			a.tcpRTT = &tcpRTTHistory{}
		}
		a.methods[edgeproto.MethodTopologyObserve] = func(ctx context.Context, _ json.RawMessage) (any, error) {
			return collectTopology(ctx, containers, &a.outcomes, a.tcpRTT), nil
		}
		a.restarts = newRestartLog()
		a.outcomes.factsChanged = make(chan struct{}, 1)
		a.restarts.outcomes = &a.outcomes
		a.methods[edgeproto.MethodRestartsList] = a.restarts.method
		a.skillRunner = &skillToolRunner{
			cfg: a.SkillTools, containers: a.Containers, stateDir: a.StateDir, log: a.Log,
			slots: semaphore.NewWeighted(edgeproto.SkillToolMaxConcurrent),
		}
		a.methods[edgeproto.MethodSkillToolRun] = a.skillRunner.Run
		tcpInfo := tcpInfoMethod(make(chan struct{}, 1), readTCPInfo)
		a.methods[edgeproto.MethodTCPInfo] = tcpInfo
		a.methods[edgeproto.MethodTCPInfoLocal] = tcpInfo
		a.methods[edgeproto.MethodDiskUsage] = diskUsageMethod(make(chan struct{}, 1))
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil // reloads go directly to the machine's loopback endpoint
		a.methods[edgeproto.MethodManagedWrite] = (&managedWriter{
			cfg: a.Managed,
			log: a.Log,
			client: &http.Client{
				Transport:     transport,
				Timeout:       15 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			},
		}).Write
	}
	if a.spawn == nil {
		a.spawn = startShell
	}
	if a.fileSpawn == nil {
		a.fileSpawn = startFileHelper
	}
	if a.wins == nil {
		a.wins = newWindowTable()
	}
	if a.maxInFlight <= 0 {
		a.maxInFlight = defaultMaxInFlight
	}
}

// Run connects and reconnects until ctx is cancelled (returns nil). It returns ErrRevoked only
// when the server marks the credential as belonging to a removed device.
func (a *Agent) Run(ctx context.Context) error {
	a.defaults()
	if a.actionLedger != nil {
		go a.actionLedger.sweep(ctx, a.Log)
	}
	if a.change != nil {
		changeCtx, stop := context.WithCancel(ctx)
		defer stop()
		go a.change.sweep(changeCtx)
	}
	a.uploads = newUploadLedger(a.StateDir)
	if runtime.GOOS == "linux" && a.StateDir != "" {
		if err := clearSkillToolTemp(a.StateDir); err != nil {
			a.Log.Warn("clearing skill tool temporary files failed", "error", err)
		}
	}
	wsURL, err := tunnelURL(a.Server, a.Insecure)
	if err != nil {
		return err
	}
	if a.Terminal.Enabled && a.Terminal.AllowUpload {
		deleted, absent := 0, 0
		entries := a.uploads.entries()
		// Only recorded uploads are considered. The terminal-user helper verifies the temporary
		// name, regular-file type and ownership. Clear entries only after confirmed deletion or
		// absence; failures stay in the ledger for the next startup.
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				a.Log.Info("上传临时文件清理已取消，保留剩余记录", "result", "kept", "reason", err.Error())
				break
			}
			p := path.Join(edgeproto.RawPath(e.Dir.Path, e.Dir.PathRaw), e.Temp)
			var status helperStatus
			reason := ""
			proc, err := a.fileSpawn(a.Terminal)
			if err != nil {
				reason = "启动 helper 失败：" + err.Error()
			} else {
				cleanupCtx, cancel := context.WithTimeout(ctx, edgeproto.FileOpenTimeout)
				stop := context.AfterFunc(cleanupCtx, proc.kill)
				wirePath, wireRaw := edgeproto.WirePath(p)
				req, _ := json.Marshal(helperRequest{Op: helperOpCleanup, Path: wirePath, PathRaw: wireRaw})
				if _, err := proc.stdin.Write(append(req, '\n')); err != nil {
					reason = "写入清理请求失败：" + err.Error()
				} else {
					status, reason = readStatus(bufio.NewReader(proc.stdout))
				}
				if err := cleanupCtx.Err(); err != nil {
					reason = "清理未完成：" + err.Error()
				}
				stop()
				cancel()
				proc.kill()
			}
			switch {
			case reason == "" && status.Count == 1:
				a.uploads.clear(e)
				deleted++
				a.Log.Info("已删除上传临时文件", "path", edgeproto.DisplayPath(p), "result", "deleted", "reason", "helper 已确认删除")
			case reason == "" && status.Count == 0:
				a.uploads.clear(e)
				absent++
				a.Log.Info("上传临时文件已不存在", "path", edgeproto.DisplayPath(p), "result", "absent", "reason", "helper 已确认不存在")
			case reason == edgeproto.FileReasonInvalidPath || reason == edgeproto.FileReasonNotRegular:
				// What is there is not our temporary file (not our name, or not a regular file): it is never
				// ours to remove, so retrying at every start is pointless. A permission error may pass and is kept.
				a.uploads.clear(e)
				absent++
				a.Log.Warn("记录的上传临时文件已不是本次上传留下的，不处理", "path", edgeproto.DisplayPath(p), "result", "absent", "reason", reason)
			default:
				if reason == "" {
					reason = "清理返回的文件数无效"
				}
				a.Log.Warn("保留上传临时文件记录，等待下次启动清理", "path", edgeproto.DisplayPath(p), "result", "kept", "reason", reason)
			}
		}
		a.Log.Info("上传临时文件清理完成", "deleted", deleted, "absent", absent, "kept", len(entries)-deleted-absent)
	}
	if a.Insecure {
		a.Log.Warn("使用 --insecure：设备凭据在明文连接上传输，仅限可信内网")
	}
	if a.Kube != nil && strings.HasPrefix(a.Kube.APIURL, "http://") {
		a.Log.Warn("--kube-api 是 http:// 地址：Kubernetes 令牌和集群数据在明文连接上传输，仅限可信内网")
	}
	CollectMetrics(ctx) // baseline: the first heartbeat should not be the average since boot
	if a.tcpRTT != nil {
		sampleCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			a.tcpRTT.watch(sampleCtx)
		}()
		defer func() { stop(); <-done }()
	}
	if a.restarts != nil {
		// The watchers outlive every tunnel: a restart while the platform is unreachable is kept.
		watchCtx, stopWatching := context.WithCancel(ctx)
		watched := make(chan struct{})
		go func() {
			defer close(watched)
			watchRestarts(watchCtx, a.restarts, a.StateDir, a.Containers, a.Log)
		}()
		defer func() { stopWatching(); <-watched }()
	}

	backoff := a.MinBackoff
	rejectAttempts := 0
	var lastRejectLog time.Time
	for {
		started := time.Now()
		err := a.session(ctx, wsURL)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrRevoked) {
			return err
		}
		if time.Since(started) >= a.StableAfter {
			backoff = a.MinBackoff
		}
		rejected := errors.Is(err, errRejected) || errors.Is(err, errUnknownCredential)
		if rejected {
			backoff = a.MaxBackoff
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		if rejected {
			rejectAttempts++
			if rejectAttempts == 1 || time.Since(lastRejectLog) >= a.rejectLogEvery {
				a.Log.Warn(err.Error(), "attempts", rejectAttempts, "retry_in", wait.Round(time.Millisecond).String())
				lastRejectLog = time.Now()
			}
		} else {
			rejectAttempts = 0
			a.Log.Warn("tunnel lost, will retry", "error", err, "retry_in", wait.Round(time.Millisecond).String())
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, a.MaxBackoff)
	}
}

func tunnelURL(server string, insecure bool) (string, error) {
	server, err := NormalizeServer(server, insecure)
	if err != nil {
		return "", err
	}
	if rest, ok := strings.CutPrefix(server, "https://"); ok {
		server = "wss://" + rest
	} else {
		server = "ws://" + strings.TrimPrefix(server, "http://")
	}
	return server + "/api/v1/devices/tunnel", nil
}

// session runs one tunnel until it breaks or ctx ends.
func (a *Agent) session(ctx context.Context, wsURL string) error {
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	conn, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + a.Credential}},
	})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			if resp.Header.Get(edgeproto.RevokedHeader) == "1" {
				return ErrRevoked
			}
			if resp.Header.Get(edgeproto.UnknownCredentialHeader) == "1" {
				return errUnknownCredential
			}
			return errRejected
		}
		return fmt.Errorf("连接隧道失败：%w", withoutURL(err))
	}
	conn.SetReadLimit(readLimit)
	a.Log.Info("tunnel connected")

	t := &tunnel{conn: conn}
	ctx, stop := context.WithCancel(ctx)
	defer stop()

	// The reader gets its own context: cancelling a read tears the connection down at once, which
	// on shutdown would cut the close handshake short.
	readCtx, stopRead := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRead()
	readErr := make(chan error, 1)
	// Requests are cancelled the moment the read side dies, without waiting for the send loop to
	// notice (it may be stuck in a ping for a while), and when the session ends.
	reqCtx, stopReq := context.WithCancel(ctx)
	defer stopReq()
	rq := &requests{agent: a, t: t, ctx: reqCtx, slots: make(chan struct{}, a.maxInFlight)}
	// Terminals die with the tunnel: once reqCtx ends every shell is killed, and the session does
	// not return (and reconnect) before they are.
	rq.terms = newTerminals(reqCtx, a.Terminal, a.spawn, a.wins, t, a.Log, &a.outcomes)
	rq.files = newFileStreams(reqCtx, a.Terminal, a.fileSpawn, a.wins, a.uploads, t, a.Log)
	defer func() { stopReq(); rq.terms.wait(); rq.files.wait() }()
	go func() {
		err := a.readLoop(readCtx, t, rq)
		stopReq()
		readErr <- err
	}()

	err = a.sendLoop(ctx, t, readErr)
	if err == nil {
		conn.Close(websocket.StatusNormalClosure, "edge stopping")
		return nil
	}
	conn.CloseNow()
	return err
}

// withoutURL drops the request URL from a dial error; it is noise for the user.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// skillConnectionsChanged reports whether the connections file looks different (it appeared, went
// away, or its size, mode or modification time changed: connections add replaces it with a new file)
// since the previous call; the first call only takes the stamp.
func (a *Agent) skillConnectionsChanged() bool {
	var stamp string
	switch {
	case !a.SkillTools.Enabled:
		stamp = "disabled"
	case a.SkillTools.ConnectionsFile == "":
		stamp = "unconfigured"
	default:
		info, err := os.Stat(a.SkillTools.ConnectionsFile)
		switch {
		case errors.Is(err, os.ErrNotExist):
			stamp = "missing"
		case err != nil:
			stamp = "unreadable"
		default:
			stamp = fmt.Sprintf("%d:%d:%d", info.Size(), info.Mode(), info.ModTime().UnixNano())
		}
	}
	changed := a.connectionsStamped && stamp != a.connectionsStamp
	a.connectionsStamp = stamp
	a.connectionsStamped = true
	return changed
}

// sendLoop writes hello, facts and heartbeat, then reports on timers and capability changes.
// It returns nil only when ctx ends.
func (a *Agent) sendLoop(ctx context.Context, t *tunnel, readErr <-chan error) error {
	sendFacts := func() error {
		facts, err := CollectFacts(ctx)
		if err != nil {
			a.Log.Warn("collecting host facts failed", "error", err)
			return nil // retry on the next tick; the tunnel itself is fine
		}
		scope := a.Scope
		facts.Scope = &scope
		if a.Kube != nil {
			facts.KubeAPI = a.Kube.APIURL
		}
		facts.Terminal = a.Terminal.scope(&a.factsPTY)
		var runtime ContainerInfo
		facts.Containers, runtime = a.Containers.scope(ctx)
		facts.SkillTools = a.skillToolScope()
		facts.Managed = a.Managed.paths()
		facts.Capabilities = a.capabilities(runtime, facts.SkillTools)
		facts.Host = hostSummary(theHost())
		facts.Fit()
		raw, err := json.Marshal(facts)
		if err != nil {
			return err
		}
		if !a.factsFitForSend(raw, facts.Truncated) {
			return nil // The protected fields alone do not fit; keep heartbeats working.
		}
		return t.write(ctx, edgeproto.TypeFacts, "", json.RawMessage(raw))
	}
	sendHeartbeat := func() error {
		if err := t.write(ctx, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: CollectMetrics(ctx)}); err != nil {
			return err
		}
		// A write can succeed into a dead connection for minutes; the ping proves the server still answers.
		pingCtx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		return t.conn.Ping(pingCtx)
	}

	hello := edgeproto.Hello{
		EdgeVersion: a.Version,
		Protocol:    &edgeproto.ProtocolRange{Min: edgeproto.ProtocolMin, Max: edgeproto.ProtocolMax},
		Features:    helloFeatures(a.methods),
	}
	if err := t.write(ctx, edgeproto.TypeHello, "", hello); err != nil {
		return ctxOr(ctx, err)
	}
	a.skillConnectionsChanged()
	if err := sendFacts(); err != nil {
		return ctxOr(ctx, err)
	}
	if err := sendHeartbeat(); err != nil {
		return ctxOr(ctx, err)
	}

	hb := time.NewTicker(a.HeartbeatInterval)
	defer hb.Stop()
	fc := time.NewTicker(a.FactsInterval)
	defer fc.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readErr:
			return ctxOr(ctx, err)
		case <-hb.C:
			if err := sendHeartbeat(); err != nil {
				return ctxOr(ctx, err)
			}
			if !a.skillConnectionsChanged() {
				continue
			}
		case <-fc.C:
		case <-a.outcomes.factsChanged:
		}
		if err := sendFacts(); err != nil {
			return ctxOr(ctx, err)
		}
	}
}

func (a *Agent) factsFitForSend(raw []byte, truncated map[string]int) bool {
	oversized := len(raw) > edgeproto.MaxFactsBytes
	if oversized {
		digest := sha256.Sum256(raw)
		if digest == a.lastOversizedFacts {
			return false
		}
		a.lastOversizedFacts = digest
	} else {
		a.lastOversizedFacts = [sha256.Size]byte{}
	}
	if oversized || len(truncated) != 0 {
		a.Log.Warn("host facts exceeded limits", "truncated", truncated, "bytes", len(raw))
	}
	return !oversized
}

// helloFeatures are the features whose every method is in methods; the terminal and file streams
// are built into every Edge.
func helloFeatures(methods map[string]Method) []string {
	var features []string
	for _, feature := range edgeproto.Features {
		implemented := true
		for method, group := range edgeproto.FeatureOf {
			stream := method == edgeproto.TypeTermOpen || method == edgeproto.TypeFileOpen
			if group == feature && !stream && methods[method] == nil {
				implemented = false
			}
		}
		if implemented {
			features = append(features, feature)
		}
	}
	return features
}

// ctxOr maps any error caused by cancellation to nil, so a shutdown closes the tunnel cleanly.
func ctxOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (a *Agent) readLoop(ctx context.Context, t *tunnel, rq *requests) error {
	warned := false
	for {
		_, data, err := t.conn.Read(ctx)
		if err != nil {
			return err
		}
		var env edgeproto.Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			a.Log.Warn("ignoring malformed frame", "error", err)
			continue
		}
		switch env.Type {
		case edgeproto.TypeHelloAck:
			var ack edgeproto.HelloAck
			if err := json.Unmarshal(env.Payload, &ack); err != nil {
				a.Log.Warn("ignoring malformed hello_ack", "error", err)
				continue
			}
			if a.StateDir != "" {
				status := struct {
					PID         int    `json:"pid"`
					Version     string `json:"version"`
					Protocol    int    `json:"protocol"`
					Status      string `json:"status"`
					ConnectedAt string `json:"connected_at"`
				}{
					PID:         os.Getpid(),
					Version:     a.Version,
					Protocol:    ack.Protocol,
					Status:      ack.Status,
					ConnectedAt: time.Now().UTC().Format(time.RFC3339Nano),
				}
				if err := func() error {
					tmp, err := os.CreateTemp(a.StateDir, ".status-*")
					if err != nil {
						return err
					}
					defer os.Remove(tmp.Name()) // CreateTemp makes it 0600
					if err := json.NewEncoder(tmp).Encode(status); err != nil {
						tmp.Close()
						return err
					}
					if err := tmp.Close(); err != nil {
						return err
					}
					return os.Rename(tmp.Name(), filepath.Join(a.StateDir, "status.json"))
				}(); err != nil {
					a.Log.Warn("writing connection status failed", "error", err)
				}
			}
			if ack.Status == edgeproto.LinkOK {
				a.Log.Info("tunnel protocol negotiated", "protocol", ack.Protocol, "server_version", ack.ServerVersion)
			} else if !warned {
				warned = true
				a.Log.Warn("tunnel protocol incompatible", "status", ack.Status, "server_min", ack.Server.Min,
					"server_max", ack.Server.Max, "server_version", ack.ServerVersion)
			}
			continue
		case edgeproto.TypeRequest:
		case edgeproto.TypeTermOpen:
			if a.change == nil {
				rq.terms.handle(env)
				continue
			}
			a.change.activeMu.Lock()
			if a.change.activeOp != "" {
				rq.terms.refuse(env.ID, "busy")
			} else {
				rq.terms.handle(env)
			}
			a.change.activeMu.Unlock()
			continue
		case edgeproto.TypeTermData, edgeproto.TypeTermAck, edgeproto.TypeTermResize, edgeproto.TypeTermClose:
			rq.terms.handle(env) // never blocks
			continue
		case edgeproto.TypeFileOpen:
			if a.change == nil {
				rq.files.handle(env)
				continue
			}
			a.change.activeMu.Lock()
			if a.change.activeOp != "" {
				rq.files.refuse(env.ID, "busy")
			} else {
				rq.files.handle(env)
			}
			a.change.activeMu.Unlock()
			continue
		case edgeproto.TypeFileData, edgeproto.TypeFileAck, edgeproto.TypeFileClose:
			rq.files.handle(env) // never blocks
			continue
		case edgeproto.TypeError:
			continue
		default:
			if env.ID != "" {
				if err := t.write(ctx, edgeproto.TypeError, env.ID, edgeproto.Error{Ref: env.Type, Code: edgeproto.CodeUnimplemented}); err != nil {
					return err
				}
			}
			continue
		}
		// Never run a request here: this loop must keep reading so the heartbeat's ping gets its
		// pong, or one slow request would get the tunnel torn down.
		if err := rq.dispatch(ctx, env); err != nil {
			return err
		}
	}
}

// requests runs the server's requests off the read loop, at most cap(slots) at a time.
type requests struct {
	agent *Agent
	t     *tunnel
	ctx   context.Context // the tunnel's: ends when the tunnel does
	slots chan struct{}
	terms *terminals
	files *fileStreams
}

// dispatch starts the handler for one request frame. It returns an error only when writing an
// immediate refusal failed, which means the tunnel is gone.
func (r *requests) dispatch(readCtx context.Context, env edgeproto.Envelope) error {
	refuse := func(code, msg string) error {
		return r.t.write(readCtx, edgeproto.TypeResponse, env.ID, edgeproto.Response{Error: msg, Code: code})
	}
	var req edgeproto.Request
	if json.Unmarshal(env.Payload, &req) != nil {
		return refuse(edgeproto.CodeBadRequest, "malformed request")
	}
	fn := r.agent.methods[req.Method]
	if fn == nil {
		return refuse(edgeproto.CodeUnimplemented, "unsupported method: "+req.Method)
	}
	select {
	case r.slots <- struct{}{}:
	default:
		return refuse(edgeproto.CodeBusy, errBusy)
	}
	go func() {
		defer func() { <-r.slots }()
		resp := r.run(fn, req)
		if err := r.t.write(r.ctx, edgeproto.TypeResponse, env.ID, resp); err != nil && r.ctx.Err() == nil {
			// The tunnel is probably going down; the send loop notices on its own.
			r.agent.Log.Warn("writing response failed", "method", req.Method, "error", err)
		}
	}()
	return nil
}

type reasonError struct{ code, msg string }

func (e reasonError) Error() string { return e.msg }

func (r *requests) run(fn Method, req edgeproto.Request) edgeproto.Response {
	result, err := fn(r.ctx, req.Params)
	if err != nil {
		if r.ctx.Err() != nil {
			return edgeproto.Response{Error: "request cancelled", Code: edgeproto.CodeCancelled}
		}
		var reason reasonError
		if errors.As(err, &reason) {
			return edgeproto.Response{Error: err.Error(), Code: reason.code}
		}
		return edgeproto.Response{Error: err.Error()}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return edgeproto.Response{Error: "encoding the result failed"}
	}
	return edgeproto.Response{Result: raw}
}

// tunnel serializes writes: the heartbeat loop and the request handler share one connection.
type tunnel struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (t *tunnel) write(ctx context.Context, typ, id string, payload any) error {
	frame, err := edgeproto.Encode(typ, id, payload)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return t.conn.Write(ctx, websocket.MessageText, frame)
}
