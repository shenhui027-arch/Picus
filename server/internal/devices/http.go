// Package devices is the machines running picus-edge: enrollment, the Edge tunnel, and the
// device list the console shows. The wire protocol is documented in package edgeproto.
package devices

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/jobs"
)

// TokenTTL is how long an enrollment token can be used.
const TokenTTL = time.Hour

// Module serves /api/v1/devices.
type Module struct {
	store         *store
	hub           *hub
	auth          *auth.Service
	log           *slog.Logger
	edgeDir       string // where the Edge binaries for the install script are, picus-edge-linux-<arch>
	publicURL     string
	edgeImage     string
	sums          *checksums
	enrollLimiter enrollRateLimiter
}

const (
	enrollRateWindow   = 5 * time.Minute
	enrollMaxFailures  = 10
	enrollMaxLimitKeys = 10000
)

type enrollRateLimiter struct {
	mu      sync.Mutex
	entries map[string]enrollAttemptWindow
}

type enrollAttemptWindow struct {
	failures int
	since    time.Time
}

func (l *enrollRateLimiter) allow(host string) bool {
	if host == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.entries == nil {
		return true
	}
	for k, e := range l.entries {
		if now.Sub(e.since) >= enrollRateWindow {
			delete(l.entries, k)
		}
	}
	return l.entries[host].failures < enrollMaxFailures
}

func (l *enrollRateLimiter) fail(host string) {
	if host == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.entries == nil {
		l.entries = make(map[string]enrollAttemptWindow)
	}
	var oldestKey string
	var oldestTime time.Time
	for k, e := range l.entries {
		if now.Sub(e.since) >= enrollRateWindow {
			delete(l.entries, k)
			continue
		}
		if oldestKey == "" || e.since.Before(oldestTime) {
			oldestKey, oldestTime = k, e.since
		}
	}
	if _, exists := l.entries[host]; !exists && len(l.entries) >= enrollMaxLimitKeys && oldestKey != "" {
		delete(l.entries, oldestKey)
	}
	e := l.entries[host]
	if e.failures == 0 {
		e.since = now
	}
	e.failures++
	l.entries[host] = e
}

func (l *enrollRateLimiter) reset(host string) {
	if host == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, host)
}

func New(pool *pgxpool.Pool, queue *jobs.Queue, authService *auth.Service, edgeDir, publicURL, edgeImage string, log *slog.Logger, serverVersion string) *Module {
	s := &store{pool: pool}
	h := newHub(s, log)
	h.serverVersion = serverVersion
	// The Edge release this package ships (tools/release.sh writes it); none in a development build.
	if raw, err := os.ReadFile(filepath.Join(edgeDir, "EDGE_VERSION")); err == nil {
		h.recommendedEdge = strings.TrimSpace(string(raw))
	}
	m := &Module{store: s, hub: h, auth: authService, log: log, edgeDir: edgeDir, publicURL: publicURL, edgeImage: edgeImage, sums: newChecksums(edgeDir)}
	jobs.AddWorker[purgeArgs](queue, purgeWorker{s: s})
	queue.AddPeriodic(purgeInterval, purgeArgs{})
	return m
}

// OnRemove registers a hook that runs inside the device removal transaction.
// Register at startup, before serving.
func (m *Module) OnRemove(hook func(ctx context.Context, tx pgx.Tx, actor string, deviceID int64) error) {
	m.store.onRemove = append(m.store.onRemove, hook)
}

// OnMerge registers a hook that runs inside the transaction folding device from into device into,
// when two devices turn out to be one machine (mergeDevices). Register at startup, before serving.
func (m *Module) OnMerge(hook func(ctx context.Context, tx pgx.Tx, actor string, from, into int64) error) {
	m.store.onMerge = append(m.store.onMerge, hook)
}

// Listening is called once the platform accepts connections. Edges get the grace period from then
// on to reconnect before those that stay away are recorded offline (hub.sweepOffline); counting
// from New would eat into it with whatever start-up does in between.
func (m *Module) Listening() {
	m.hub.serving.Add(1)
	go m.hub.sweepOffline()
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/devices", "viewer", m.list)
	r.Handle("GET /api/v1/devices/inspection-targets", "viewer", m.listInspectionTargets)
	r.HandleInternal("GET /api/v1/devices/tcp-info", "viewer", m.tcpInfo)
	r.HandleInternal("GET /api/v1/devices/disk-usage", "viewer", m.diskUsage)
	r.Handle("GET /api/v1/devices/{id}", "viewer", m.get)
	r.Handle("DELETE /api/v1/devices/{id}", "admin", m.remove)
	r.Handle("POST /api/v1/devices/{id}/merge/{source}", "admin", m.confirmDeviceMerge)
	r.Handle("DELETE /api/v1/devices/{id}/agents/{agent}", "admin", m.removeAgent)
	r.Handle("POST /api/v1/devices/{id}/agents/{agent}/split", "admin", m.splitAgent)
	r.Handle("POST /api/v1/devices/{id}/agents/{agent}/approve", "admin", m.approveAgent)
	r.Handle("POST /api/v1/devices/enrollment-tokens", "admin", m.createToken)
	r.Handle("GET /api/v1/devices/enrollment-tokens", "admin", m.activeTokens)
	r.Handle("DELETE /api/v1/devices/enrollment-tokens/{id}", "admin", m.revokeToken)
	r.Handle("GET /api/v1/devices/edge/daemonset.yaml", "admin", m.daemonSet)
	// The Edge has no session: these check the enrollment token or the Edge credential themselves.
	r.HandlePublicFrom("POST /api/v1/devices/enroll", m.enroll)
	r.HandlePublic("GET /api/v1/devices/tunnel", m.tunnel)
	r.HandlePublic("GET /api/v1/devices/edge/install.sh", m.installScript)
	r.HandlePublic("GET /api/v1/devices/edge/download/{arch}", m.download)
}

// Call sends a request to the device's Edge that carries the method's capability (agents.go) and
// returns the result. It is the path for read-only checks and approved commands.
func (m *Module) Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error) {
	if method == edgeproto.MethodTopologyObserve {
		return m.observe(ctx, deviceID)
	}
	agentID, err := m.agentFor(ctx, deviceID, method, params)
	if err != nil {
		return nil, err
	}
	raw, err := m.hub.call(ctx, agentID, method, params)
	// The container may run under the other Edge's runtime (Docker beside a cluster's containerd).
	// The Edge refuses before running anything, so asking the other one is safe.
	if containerNotFound(err) && hintOf(method, params).Container != "" {
		if other := m.otherContainerAgent(ctx, deviceID, agentID); other != 0 {
			return m.hub.call(ctx, other, method, params)
		}
	}
	return raw, err
}

// Link returns the negotiation result of the device's host layer Edge, after hello.
func (m *Module) Link(ctx context.Context, deviceID int64) (Link, bool) {
	byDevice, err := m.store.agentsOf(ctx, deviceID)
	if err != nil {
		return Link{}, false
	}
	owner := assignCapabilities(byDevice[deviceID])[CapabilityHost]
	return m.hub.link(owner)
}

// Stop implements httpapi.Stopper: it ends every tunnel.
func (m *Module) Stop(ctx context.Context) { m.hub.stop(ctx) }

func (m *Module) list(w http.ResponseWriter, r *http.Request, _ auth.User) {
	rows, now, err := m.store.list(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	agents, err := m.store.agentsOf(r.Context(), deviceIDs(rows)...)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	items := make([]Device, 0, len(rows))
	for _, row := range rows {
		items = append(items, m.presentWithAgents(row, agents, rows))
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "now": now, "recommended_edge": m.hub.recommendedEdge})
}

func (m *Module) get(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	device, err := m.store.get(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.not_found", "设备不存在，可能已被移除")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	var peers []row
	if device.MachineConflict {
		peers, err = m.store.machinePeerRows(r.Context(), id)
		if err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
	}
	agents, err := m.store.agentsOf(r.Context(), append(deviceIDs(peers), id)...)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	item := m.presentWithAgents(device, agents, peers)
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"device": item, "now": device.now, "recommended_edge": m.hub.recommendedEdge})
}

func (m *Module) confirmDeviceMerge(w http.ResponseWriter, r *http.Request, user auth.User) {
	into, ok := pathID(w, r)
	if !ok {
		return
	}
	from, ok := httpapi.PathID(w, r, "source", "devices.not_found", "源设备无效")
	if !ok {
		return
	}
	err := m.store.confirmDeviceMerge(r.Context(), user.Username, from, into)
	switch {
	case errors.Is(err, ErrNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.not_found", "设备不存在，可能已被移除")
	case errors.Is(err, errMachineMergeChanged):
		httpapi.WriteErrorCode(w, http.StatusConflict, "devices.machine_merge_conflict", "设备身份不匹配，无法确认合并")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (m *Module) remove(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	agents, err := m.store.remove(r.Context(), id, user.Username)
	if errors.Is(err, ErrNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.not_found", "设备不存在，可能已被移除")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	for _, agentID := range agents {
		m.hub.disconnect(agentID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeAgent removes one Edge of a device; the device's other Edges take over its capabilities.
func (m *Module) removeAgent(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, agentID, ok := agentPath(w, r)
	if !ok {
		return
	}
	if err := m.store.removeAgent(r.Context(), user.Username, id, agentID); m.agentChangeFailed(w, r, err) {
		return
	}
	m.hub.disconnect(agentID)
	w.WriteHeader(http.StatusNoContent)
}

// splitAgent makes one Edge of a device a device of its own, for two machines merged by mistake.
func (m *Module) splitAgent(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, agentID, ok := agentPath(w, r)
	if !ok {
		return
	}
	newID, err := m.store.splitAgent(r.Context(), user.Username, id, agentID)
	if m.agentChangeFailed(w, r, err) {
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, map[string]any{"device_id": newID})
}

// approveAgent activates the pending Edge and closes the connections it replaced.
func (m *Module) approveAgent(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, agentID, ok := agentPath(w, r)
	if !ok {
		return
	}
	replaced, err := m.store.approveAgent(r.Context(), user.Username, id, agentID)
	if m.agentChangeFailed(w, r, err) {
		return
	}
	for _, old := range replaced {
		m.hub.disconnect(old)
	}
	w.WriteHeader(http.StatusNoContent)
}

// agentChangeFailed answers a failed removeAgent or splitAgent and reports whether there was a failure.
func (m *Module) agentChangeFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.agent_not_found", "这台设备上没有这个 Edge")
	case errors.Is(err, errLastAgent):
		httpapi.WriteErrorCode(w, http.StatusConflict, "devices.last_agent", "这是设备唯一的 Edge，请直接移除设备")
	case errors.Is(err, errPendingReplacement), errors.Is(err, errReplacementChanged):
		httpapi.WriteErrorCode(w, http.StatusConflict, "devices.replacement_conflict", "此 Edge 正在等待替换确认，仍与设备匹配时才可确认")
	default:
		httpapi.Fail(m.log, w, r, err)
	}
	return true
}

func agentPath(w http.ResponseWriter, r *http.Request) (deviceID, agentID int64, ok bool) {
	if deviceID, ok = pathID(w, r); !ok {
		return 0, 0, false
	}
	agentID, ok = httpapi.PathID(w, r, "agent", "devices.agent_not_found", "这台设备上没有这个 Edge")
	return deviceID, agentID, ok
}

// A token that enrolls several machines is a key anyone holding it can use until it expires, so
// its uses and lifetime are capped.
const (
	maxTokenUses = 1000
	maxTokenTTL  = 720 * time.Hour
)

func (m *Module) createToken(w http.ResponseWriter, r *http.Request, user auth.User) {
	var body struct {
		Uses     *int `json:"uses"`
		TTLHours *int `json:"ttl_hours"`
	}
	// The body is optional: a call without one makes the classic single-use token.
	if r.Body != nil && r.Body != http.NoBody && !httpapi.ReadJSON(w, r, &body) {
		return
	}
	uses, ttl := 1, TokenTTL
	if body.Uses != nil {
		uses = *body.Uses
		if uses < 1 || uses > maxTokenUses {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.token_uses_invalid", "可用次数必须在 1 到 1000 之间")
			return
		}
	}
	if body.TTLHours != nil {
		ttl = time.Duration(*body.TTLHours) * time.Hour
		if ttl < time.Hour || ttl > maxTokenTTL || (uses == 1 && ttl > TokenTTL) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.token_ttl_invalid", "有效期必须在 1 到 720 小时之间，一次性令牌不能超过 1 小时")
			return
		}
	}
	id, token, expiresAt, err := m.store.createToken(r.Context(), user.Username, ttl, uses)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusCreated, map[string]any{"id": id, "token": token, "expires_at": expiresAt, "uses": uses})
}

func (m *Module) activeTokens(w http.ResponseWriter, r *http.Request, _ auth.User) {
	items, err := m.store.activeTokens(r.Context())
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (m *Module) revokeToken(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.token_not_found", "令牌不存在，或已经用完、过期")
		return
	}
	err = m.store.revokeToken(r.Context(), id, user.Username)
	if errors.Is(err, ErrNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.token_not_found", "令牌不存在，或已经用完、过期")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) enroll(w http.ResponseWriter, r *http.Request, host string) {
	if !m.enrollLimiter.allow(host) {
		httpapi.WriteErrorCode(w, http.StatusTooManyRequests, "devices.too_many_attempts", "尝试次数过多，请稍后重试")
		return
	}
	var body edgeproto.EnrollRequest
	if !readEnrollRequest(w, r, &body) {
		return
	}
	body.Facts.Hostname = cleanHostname(body.Facts.Hostname)
	cleanMachineIdentity(&body.Facts)
	if body.Token == "" || body.Facts.Hostname == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.enrollment_incomplete", "缺少接入令牌或主机名")
		return
	}
	deviceID, credential, err := m.store.enroll(r.Context(), body.Token, body.Facts, host)
	if errors.Is(err, ErrTokenInvalid) {
		m.enrollLimiter.fail(host)
		// Nobody has proved anything yet, so nothing the client sent goes into the audit log.
		m.audit(r, "edge", "device.enroll.failed", host)
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "devices.token_invalid", "接入令牌无效、已使用或已过期，请在控制台重新生成")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.enrollLimiter.reset(host)
	httpapi.WriteJSON(w, http.StatusCreated, edgeproto.EnrollResponse{DeviceID: deviceID, Credential: credential})
}

func (m *Module) tunnel(w http.ResponseWriter, r *http.Request) {
	credential, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || credential == "" {
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "devices.credential_missing", "缺少 Edge 凭据")
		return
	}
	agentID, deviceID, name, err := m.store.agentByCredential(r.Context(), credential)
	if errors.Is(err, ErrRevokedCredential) {
		w.Header().Set(edgeproto.RevokedHeader, "1")
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "devices.credential_revoked", "Edge 凭据已作废：设备已被移除，请重新接入")
		return
	}
	if errors.Is(err, ErrUnknownCredential) {
		w.Header().Set(edgeproto.UnknownCredentialHeader, "1")
		httpapi.WriteErrorCode(w, http.StatusUnauthorized, "devices.credential_unknown", "平台没有这个 Edge 凭据（可能尚未恢复数据），Edge 会继续重试")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	// The Edge is not a browser and sends no Origin, so the library's same-origin check passes it;
	// a browser page on another site that tried to open this socket would be refused.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		m.log.Warn("edge tunnel upgrade failed", "device", deviceID, "agent", agentID, "error", err)
		return
	}
	m.log.Info("edge connected", "device", deviceID, "agent", agentID, "name", name, "from", remoteHost(r))
	m.hub.serve(r.Context(), agentID, conn)
	m.log.Info("edge disconnected", "device", deviceID, "agent", agentID, "name", name)
}

func (m *Module) installScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(m.sums.fill(installScript))
}

func (m *Module) download(w http.ResponseWriter, r *http.Request) {
	arch := r.PathValue("arch")
	if arch != "amd64" && arch != "arm64" {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.arch_unsupported", "只提供 amd64 和 arm64 两种 Linux 架构的 Edge")
		return
	}
	path := filepath.Join(m.edgeDir, "picus-edge-linux-"+arch)
	if _, err := os.Stat(path); err != nil {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "devices.edge_binary_missing", "这个安装包没有附带 "+arch+" 架构的 Edge")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="picus-edge"`)
	http.ServeFile(w, r, path)
}

// readEnrollRequest decodes the enrollment body. Unlike httpapi.ReadJSON it accepts unknown fields:
// a newer Edge may send more than this server knows, and must still be able to enroll.
func readEnrollRequest(w http.ResponseWriter, r *http.Request, into *edgeproto.EnrollRequest) bool {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		httpapi.WriteErrorCode(w, http.StatusUnsupportedMediaType, "devices.body_not_json", "请求体必须是 JSON")
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(into); err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "devices.body_invalid", "请求体不是合法的 JSON")
		return false
	}
	return true
}

func (m *Module) audit(r *http.Request, actor, action, target string) {
	if err := m.auth.Audit(r.Context(), actor, action, target); err != nil {
		m.log.Error("write audit log", "action", action, "error", err)
	}
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return httpapi.PathID(w, r, "id", "devices.not_found", "设备不存在")
}

func remoteHost(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

//go:embed install.sh
var installScript []byte
