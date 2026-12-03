package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

// ErrNotConnected means nothing was sent: the device has no open tunnel right now.
var ErrNotConnected = errors.New("device is not connected")

// ErrRequestNotSent means the call failed locally before trying to write the request.
var ErrRequestNotSent = errors.New("request was not sent")

// ErrDisconnected means the request was written and the tunnel ended before the answer: whether
// the Edge acted on it is unknown.
var ErrDisconnected = errors.New("tunnel closed before the answer")

// ErrEdgeOutdated means the Edge lacks the protocol or feature, or answered unimplemented.
var ErrEdgeOutdated = errors.New("Edge does not support the required protocol or feature")

// ErrServerOutdated means the Edge speaks only newer protocol versions than the platform.
var ErrServerOutdated = errors.New("平台版本过旧")

// EdgeError is an error the Edge itself answered with: the request reached it and it refused or failed.
type EdgeError struct {
	Message string
	Code    string
}

func (e *EdgeError) Error() string { return e.Message }

// Link describes the protocol and features from an Edge's hello.
type Link struct {
	Protocol int      `json:"protocol"`
	Status   string   `json:"status"`
	Features []string `json:"features"`
}

// tunnelDBTimeout bounds each database call made inside a tunnel.
const tunnelDBTimeout = 10 * time.Second

// hub holds the open tunnels, one per agent.
type hub struct {
	store         *store
	log           *slog.Logger
	serverVersion string
	// recommendedEdge is the Edge release shipped with this platform, "" when none.
	recommendedEdge string

	mu           sync.Mutex
	sessions     map[int64]*session
	nextID       atomic.Uint64
	offlineGrace time.Duration

	ctx     context.Context // cancelled by stop; every tunnel's context ends with it
	cancel  context.CancelFunc
	stopped bool           // guarded by mu; no tunnel is registered once it is set
	serving sync.WaitGroup // the serve calls and offline grace periods still running
}

type session struct {
	agentID int64
	conn    *websocket.Conn
	writeMu sync.Mutex
	ready   chan struct{} // closed when hello_ack is written or the session is replaced
	done    <-chan struct{}

	helloSeen bool // only accessed by the read loop

	mu      sync.Mutex
	link    Link
	pending map[string]chan edgeproto.Response
	streams map[string]*termStream // open terminals, by stream id
	files   map[string]*fileStream // open file operations, by stream id
	ended   bool                   // no new writes, RPCs or streams may start
}

func newHub(s *store, log *slog.Logger) *hub {
	ctx, cancel := context.WithCancel(context.Background())
	return &hub{store: s, log: log, sessions: map[int64]*session{}, offlineGrace: edgeproto.OfflineAfter, ctx: ctx, cancel: cancel}
}

// stop ends every tunnel and waits for the serve calls to return, or for ctx to end.
func (h *hub) stop(ctx context.Context) {
	h.mu.Lock()
	h.stopped = true
	h.mu.Unlock()
	h.cancel()
	done := make(chan struct{})
	go func() { h.serving.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// serve runs one tunnel until the Edge goes away or falls silent. A newer tunnel from the same
// device replaces an older one.
func (h *hub) serve(ctx context.Context, agentID int64, conn *websocket.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(h.ctx, cancel)() // the hub stopping ends this tunnel
	conn.SetReadLimit(1 << 20)
	sess := &session{
		agentID: agentID, conn: conn, ready: make(chan struct{}), done: ctx.Done(),
		pending: map[string]chan edgeproto.Response{},
	}
	h.mu.Lock()
	previous := h.sessions[agentID]
	// Wait for an in-flight write without blocking other devices on h.mu.
	for previous != nil && !h.stopped {
		h.mu.Unlock()
		previous.writeMu.Lock()
		h.mu.Lock()
		if h.sessions[agentID] == previous && !h.stopped {
			break
		}
		previous.writeMu.Unlock()
		previous = h.sessions[agentID]
	}
	if h.stopped {
		h.mu.Unlock()
		conn.CloseNow()
		return
	}
	h.serving.Add(1)
	if previous != nil {
		previous.mu.Lock()
		if !previous.ended {
			previous.ended = true
			if previous.link.Status == "" {
				close(previous.ready)
			}
		}
		previous.mu.Unlock()
		previous.writeMu.Unlock()
	}
	h.sessions[agentID] = sess
	h.mu.Unlock()
	if previous != nil {
		// Close waits up to 5s for the peer's close frame, which must not hold up the new tunnel.
		go previous.conn.Close(websocket.StatusPolicyViolation, "replaced by a newer connection")
	}
	defer func() {
		// End the session before removing it, so a replacement cannot miss its writer.
		sess.failPending()
		h.mu.Lock()
		if h.sessions[agentID] == sess {
			delete(h.sessions, agentID)
			if !h.stopped {
				h.serving.Add(1)
				go h.offlineAfterGrace(agentID)
			}
		}
		h.mu.Unlock()
		conn.CloseNow()
		h.serving.Done()
	}()

	// The device may have been removed between the credential check and the registration above;
	// that removal could not close a session that was not registered yet. Look once more.
	dbCtx, cancelDB := context.WithTimeout(ctx, tunnelDBTimeout)
	found, err := h.store.agentExists(dbCtx, agentID)
	cancelDB()
	if err != nil {
		h.log.Error("check device exists", "agent", agentID, "error", err)
	} else if !found {
		conn.Close(websocket.StatusPolicyViolation, "device removed")
		return
	}

	for {
		readCtx, cancel := context.WithTimeout(ctx, edgeproto.OfflineAfter)
		_, data, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure && status != websocket.StatusGoingAway {
				h.log.Info("edge tunnel closed", "agent", agentID, "reason", err)
			}
			return
		}
		err = h.handle(ctx, sess, data)
		if ctx.Err() != nil {
			return // stopping: the failure is the cancellation, nothing to report
		}
		if err == nil {
			continue
		}
		switch outcomeOf(err) {
		case closeBadFrame:
			h.log.Warn("edge message rejected", "agent", agentID, "error", err)
			conn.Close(websocket.StatusUnsupportedData, "bad message")
			return
		case closeRemoved:
			h.log.Info("edge tunnel closed, device was removed", "agent", agentID)
			conn.Close(websocket.StatusPolicyViolation, "device removed")
			return
		default:
			// The Edge did nothing wrong; the next frame tries again.
			h.log.Error("save edge message", "agent", agentID, "error", err)
		}
	}
}

// offlineAfterGrace records the device as offline once its tunnel has stayed down for the grace
// period, so a dropped connection that comes straight back leaves no trace. A platform stopping is
// not an Edge going offline: then nothing is written.
func (h *hub) offlineAfterGrace(agentID int64) {
	defer h.serving.Done()
	timer := time.NewTimer(h.offlineGrace)
	defer timer.Stop()
	select {
	case <-h.ctx.Done():
		return
	case <-timer.C:
	}
	h.mu.Lock()
	back := h.sessions[agentID] != nil
	h.mu.Unlock()
	if back {
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, tunnelDBTimeout)
	defer cancel()
	deviceID, err := h.store.deviceOfAgent(ctx, agentID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			h.log.Error("record edge offline", "agent", agentID, "error", err)
		}
		return
	}
	byDevice, err := h.store.agentsOf(ctx, deviceID)
	if err != nil {
		h.log.Error("record edge offline", "device", deviceID, "error", err)
		return
	}
	if h.deviceHasTunnel(byDevice[deviceID]) {
		return
	}
	if err := h.store.markOffline(ctx, deviceID, h.offlineGrace); err != nil {
		h.log.Error("record edge offline", "device", deviceID, "error", err)
	}
}

// liveAgents returns which of the given agents have an open tunnel right now.
func (h *hub) liveAgents(agentIDs []int64) map[int64]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	live := make(map[int64]bool, len(agentIDs))
	for _, id := range agentIDs {
		if h.sessions[id] != nil {
			live[id] = true
		}
	}
	return live
}

func (h *hub) deviceHasTunnel(agents []agentRow) bool {
	ids := make([]int64, 0, len(agents))
	for _, a := range agents {
		if !a.PendingReplacement {
			ids = append(ids, a.ID)
		}
	}
	return len(h.liveAgents(ids)) != 0
}

// Give Edges time to reconnect before closing history left online by the previous process.
func (h *hub) sweepOffline() {
	defer h.serving.Done()
	timer := time.NewTimer(h.offlineGrace)
	defer timer.Stop()
	select {
	case <-h.ctx.Done():
		return
	case <-timer.C:
	}
	ctx, cancel := context.WithTimeout(h.ctx, tunnelDBTimeout)
	defer cancel()
	ids, err := h.store.onlineDevices(ctx)
	if err != nil {
		h.log.Error("record edge offline", "error", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	byDevice, err := h.store.agentsOf(ctx, ids...)
	if err != nil {
		h.log.Error("record edge offline", "error", err)
		return
	}
	for _, id := range ids {
		if h.deviceHasTunnel(byDevice[id]) {
			continue
		}
		if err := h.store.markOffline(ctx, id, h.offlineGrace); err != nil {
			h.log.Error("record edge offline", "device", id, "error", err)
		}
	}
}

// errBadFrame marks an error caused by what the Edge sent: a frame that does not decode or fails validation.
var errBadFrame = errors.New("bad frame")

// outcome is what serve does about an error from handle.
type outcome int

const (
	keepTunnel    outcome = iota // a storage failure: not the Edge's fault, keep the tunnel
	closeBadFrame                // the Edge broke the protocol
	closeRemoved                 // the device no longer exists
)

func outcomeOf(err error) outcome {
	switch {
	case errors.Is(err, errBadFrame):
		return closeBadFrame
	case errors.Is(err, ErrNotFound):
		return closeRemoved
	default:
		return keepTunnel
	}
}

func (h *hub) handle(tunnelCtx context.Context, sess *session, data []byte) error {
	ctx, cancel := context.WithTimeout(tunnelCtx, tunnelDBTimeout)
	defer cancel()
	var envelope edgeproto.Envelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("%w: decode envelope: %w", errBadFrame, err)
	}
	switch envelope.Type {
	case edgeproto.TypeHello:
		if sess.helloSeen {
			return fmt.Errorf("%w: repeated hello", errBadFrame)
		}
		sess.helloSeen = true
		var incoming struct {
			edgeproto.Hello
			Protocol json.RawMessage `json:"protocol"`
		}
		if err := json.Unmarshal(envelope.Payload, &incoming); err != nil {
			return fmt.Errorf("%w: decode hello: %w", errBadFrame, err)
		}
		hello := incoming.Hello
		// An omitted range has no version in common with the server.
		var protocol edgeproto.ProtocolRange
		if incoming.Protocol == nil {
			hello.Features = nil
		} else {
			if err := json.Unmarshal(incoming.Protocol, &protocol); err != nil {
				return fmt.Errorf("%w: decode protocol: %w", errBadFrame, err)
			}
			if protocol.Min < 1 || protocol.Min > protocol.Max {
				return fmt.Errorf("%w: invalid protocol range", errBadFrame)
			}
			hello.Protocol = &protocol
			features := make([]string, 0, min(len(hello.Features), 64))
			for _, feature := range hello.Features {
				if len(feature) == 0 || len(feature) > 64 || slices.Contains(features, feature) {
					continue
				}
				features = append(features, feature)
				if len(features) == 64 {
					break
				}
			}
			hello.Features = features
		}
		server := edgeproto.ProtocolRange{Min: edgeproto.ProtocolMin, Max: edgeproto.ProtocolMax}
		version, status := edgeproto.Negotiate(protocol, server)
		saveErr := h.store.saveAgentHello(ctx, sess.agentID, hello)
		if errors.Is(saveErr, ErrNotFound) {
			return saveErr
		}
		frame, err := edgeproto.Encode(edgeproto.TypeHelloAck, "", edgeproto.HelloAck{
			Protocol: version, Status: status, Server: server, ServerVersion: h.serverVersion, RecommendedEdge: h.recommendedEdge,
		})
		if err != nil {
			return err
		}
		// Publish the link after the ack so a waiting request cannot overtake it on the wire.
		if err := sess.write(tunnelCtx, frame); err != nil {
			return fmt.Errorf("send hello_ack: %w", err)
		}
		sess.mu.Lock()
		if !sess.ended {
			sess.link = Link{Protocol: version, Status: status, Features: hello.Features}
			close(sess.ready)
		}
		sess.mu.Unlock()
		return saveErr
	case edgeproto.TypeFacts:
		var facts edgeproto.HostFacts
		if err := json.Unmarshal(envelope.Payload, &facts); err != nil {
			return fmt.Errorf("%w: decode facts: %w", errBadFrame, err)
		}
		facts.Hostname = cleanHostname(facts.Hostname)
		if facts.Hostname == "" {
			return fmt.Errorf("%w: facts without a hostname", errBadFrame)
		}
		identityChanged, err := h.store.saveAgentFacts(ctx, sess.agentID, facts)
		if err != nil || !identityChanged {
			return err
		}
		// The machine ID or boot ID is new: compare this Edge with other devices.
		if err := h.store.reconcileAgent(ctx, sess.agentID); err != nil {
			h.log.Error("reconcile edge machine", "agent", sess.agentID, "error", err)
		}
		return nil
	case edgeproto.TypeHeartbeat:
		var heartbeat edgeproto.Heartbeat
		if err := json.Unmarshal(envelope.Payload, &heartbeat); err != nil {
			return fmt.Errorf("%w: decode heartbeat: %w", errBadFrame, err)
		}
		return h.store.saveAgentMetrics(ctx, sess.agentID, heartbeat.Metrics)
	case edgeproto.TypeResponse:
		var response edgeproto.Response
		if err := json.Unmarshal(envelope.Payload, &response); err != nil {
			return fmt.Errorf("%w: decode response: %w", errBadFrame, err)
		}
		sess.deliver(envelope.ID, response)
		return h.store.touchAgent(ctx, sess.agentID)
	case edgeproto.TypeError:
		var reply edgeproto.Error
		if err := json.Unmarshal(envelope.Payload, &reply); err != nil {
			return fmt.Errorf("%w: decode error: %w", errBadFrame, err)
		}
		switch reply.Ref {
		case edgeproto.TypeTermOpen:
			sess.mu.Lock()
			term := sess.streams[envelope.ID]
			sess.mu.Unlock()
			if term != nil {
				term.end(ErrEdgeOutdated, false)
				return nil
			}
		case edgeproto.TypeFileOpen:
			sess.mu.Lock()
			file := sess.files[envelope.ID]
			sess.mu.Unlock()
			if file != nil {
				file.end(ErrEdgeOutdated, false)
				return nil
			}
		}
		h.log.Info("edge reported a frame error", "agent", sess.agentID, "ref", reply.Ref, "code", reply.Code)
		return h.store.touchAgent(ctx, sess.agentID)
	case edgeproto.TypeTermOpened, edgeproto.TypeTermData, edgeproto.TypeTermClose:
		// No database write: terminal output can be many frames a second, and the heartbeat
		// already keeps the device marked alive.
		sess.handleTerm(envelope)
		return nil
	case edgeproto.TypeFileOpened, edgeproto.TypeFileData, edgeproto.TypeFileAck, edgeproto.TypeFileClose:
		// Like terminal frames, file transfers leave liveness updates to the heartbeat.
		sess.handleFile(envelope)
		return nil
	default:
		// An Edge newer than this server may send types it does not know yet; they still prove it is alive.
		return h.store.touchAgent(ctx, sess.agentID)
	}
}

// call waits for hello, checks the method's feature, sends the request and waits for its answer.
// A closed tunnel after sending means ErrDisconnected. An unimplemented answer means
// ErrEdgeOutdated; other refusals are returned as *EdgeError.
func (h *hub) call(ctx context.Context, agentID int64, method string, params any) (json.RawMessage, error) {
	h.mu.Lock()
	sess := h.sessions[agentID]
	h.mu.Unlock()
	if sess == nil {
		return nil, ErrNotConnected
	}
	if err := sess.require(ctx, method); err != nil {
		return nil, err
	}
	if action, ok := params.(edgeproto.ActionRunParams); method == edgeproto.MethodActionRun && ok && action.OpID != "" {
		// Use the same negotiated session for selecting the wire fields and sending them.
		sess.mu.Lock()
		supportsOp := slices.Contains(sess.link.Features, edgeproto.FeatureActionOp)
		sess.mu.Unlock()
		if !supportsOp {
			action.OpID = ""
			params = action
		}
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRequestNotSent, err)
	}
	id := strconv.FormatUint(h.nextID.Add(1), 10)
	frame, err := edgeproto.Encode(edgeproto.TypeRequest, id, edgeproto.Request{Method: method, Params: rawParams})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRequestNotSent, err)
	}
	answer := make(chan edgeproto.Response, 1)
	sess.mu.Lock()
	if sess.ended {
		sess.mu.Unlock()
		return nil, ErrNotConnected
	}
	sess.pending[id] = answer
	sess.mu.Unlock()
	defer func() {
		sess.mu.Lock()
		delete(sess.pending, id)
		sess.mu.Unlock()
	}()

	if err := sess.write(ctx, frame); err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	select {
	case response, ok := <-answer:
		if !ok {
			return nil, ErrDisconnected
		}
		if response.Code == edgeproto.CodeUnimplemented {
			if response.Error == "" {
				return nil, ErrEdgeOutdated
			}
			return nil, fmt.Errorf("%w: %s", ErrEdgeOutdated, response.Error)
		}
		if response.Error != "" || response.Code != "" {
			message := response.Error
			if message == "" {
				message = response.Code
			}
			return nil, &EdgeError{Message: message, Code: response.Code}
		}
		return response.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *hub) link(agentID int64) (Link, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sess := h.sessions[agentID]
	if sess == nil {
		return Link{}, false
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	link := sess.link
	if link.Status == "" {
		return Link{}, false
	}
	link.Features = append([]string{}, link.Features...)
	return link, true
}

// disconnect closes the agent's tunnel, if any; used when the agent or its device is removed.
func (h *hub) disconnect(agentID int64) {
	h.mu.Lock()
	sess := h.sessions[agentID]
	h.mu.Unlock()
	if sess != nil {
		// Do not make the caller (the DELETE handler) wait for the peer's close frame.
		go sess.conn.Close(websocket.StatusPolicyViolation, "device removed")
	}
}

// require gates requests and stream opens on the negotiated protocol and feature.
func (s *session) require(ctx context.Context, method string) error {
	select {
	case <-s.ready:
	case <-s.done:
		return ErrNotConnected
	case <-ctx.Done():
	}
	s.mu.Lock()
	ended, link := s.ended, s.link
	s.mu.Unlock()
	if ended {
		return ErrNotConnected
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrRequestNotSent, err)
	}
	if method == edgeproto.MethodPing {
		return nil
	}
	feature := edgeproto.FeatureOf[method]
	if feature == "" {
		return fmt.Errorf("%w: no Edge feature registered for %q", ErrRequestNotSent, method)
	}
	switch link.Status {
	case edgeproto.LinkEdgeOutdated:
		return ErrEdgeOutdated
	case edgeproto.LinkServerOutdated:
		return ErrServerOutdated
	}
	if !slices.Contains(link.Features, feature) {
		return ErrEdgeOutdated
	}
	return nil
}

func (s *session) write(ctx context.Context, frame []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// A writer queued before a replacement must check again when it gets the wire.
	s.mu.Lock()
	ended := s.ended
	s.mu.Unlock()
	if ended {
		return ErrNotConnected
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrRequestNotSent, err)
	}
	return s.conn.Write(ctx, websocket.MessageText, frame)
}

func (s *session) deliver(id string, response edgeproto.Response) {
	s.mu.Lock()
	answer := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if answer != nil {
		answer <- response
	}
}

// failPending wakes every caller still waiting on this tunnel and ends its terminal and file streams.
func (s *session) failPending() {
	s.writeMu.Lock()
	s.mu.Lock()
	s.ended = true
	for id, answer := range s.pending {
		close(answer)
		delete(s.pending, id)
	}
	streams := s.takeStreamsLocked()
	files := s.takeFilesLocked()
	s.mu.Unlock()
	s.writeMu.Unlock()
	for _, st := range streams {
		st.end(ErrDisconnected, false)
	}
	for _, st := range files {
		st.end(ErrDisconnected, false)
	}
}
