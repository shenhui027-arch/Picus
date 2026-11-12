package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"picus/internal/edgeproto"
)

// ErrNotConnected means the device has no open tunnel right now.
var ErrNotConnected = errors.New("device is not connected")

// hub holds the open tunnels, one per device.
type hub struct {
	store *store
	log   *slog.Logger

	mu       sync.Mutex
	sessions map[int64]*session
	nextID   atomic.Uint64
}

type session struct {
	deviceID int64
	conn     *websocket.Conn
	writeMu  sync.Mutex

	mu      sync.Mutex
	pending map[string]chan edgeproto.Response
	ended   bool // set by failPending; no request may be registered afterwards
}

func newHub(s *store, log *slog.Logger) *hub {
	return &hub{store: s, log: log, sessions: map[int64]*session{}}
}

// serve runs one tunnel until the Edge goes away or falls silent. A newer tunnel from the same
// device replaces an older one.
func (h *hub) serve(ctx context.Context, deviceID int64, conn *websocket.Conn) {
	conn.SetReadLimit(1 << 20)
	sess := &session{deviceID: deviceID, conn: conn, pending: map[string]chan edgeproto.Response{}}
	h.mu.Lock()
	previous := h.sessions[deviceID]
	h.sessions[deviceID] = sess
	h.mu.Unlock()
	if previous != nil {
		// Close waits up to 5s for the peer's close frame, which must not hold up the new tunnel.
		go previous.conn.Close(websocket.StatusPolicyViolation, "replaced by a newer connection")
	}
	defer func() {
		h.mu.Lock()
		if h.sessions[deviceID] == sess {
			delete(h.sessions, deviceID)
		}
		h.mu.Unlock()
		sess.failPending()
		conn.CloseNow()
	}()

	for {
		readCtx, cancel := context.WithTimeout(ctx, edgeproto.OfflineAfter)
		_, data, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			if status := websocket.CloseStatus(err); status != websocket.StatusNormalClosure && status != websocket.StatusGoingAway {
				h.log.Info("edge tunnel closed", "device", deviceID, "reason", err)
			}
			return
		}
		if err := h.handle(ctx, sess, data); err != nil {
			h.log.Warn("edge message rejected", "device", deviceID, "error", err)
			conn.Close(websocket.StatusUnsupportedData, "bad message")
			return
		}
	}
}

func (h *hub) handle(ctx context.Context, sess *session, data []byte) error {
	var envelope edgeproto.Envelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("decode envelope: %w", err)
	}
	switch envelope.Type {
	case edgeproto.TypeHello:
		var hello edgeproto.Hello
		if err := json.Unmarshal(envelope.Payload, &hello); err != nil {
			return fmt.Errorf("decode hello: %w", err)
		}
		return h.store.saveHello(ctx, sess.deviceID, hello)
	case edgeproto.TypeFacts:
		var facts edgeproto.HostFacts
		if err := json.Unmarshal(envelope.Payload, &facts); err != nil {
			return fmt.Errorf("decode facts: %w", err)
		}
		if facts.Hostname == "" {
			return errors.New("facts without a hostname")
		}
		return h.store.saveFacts(ctx, sess.deviceID, facts)
	case edgeproto.TypeHeartbeat:
		var heartbeat edgeproto.Heartbeat
		if err := json.Unmarshal(envelope.Payload, &heartbeat); err != nil {
			return fmt.Errorf("decode heartbeat: %w", err)
		}
		return h.store.saveMetrics(ctx, sess.deviceID, heartbeat.Metrics)
	case edgeproto.TypeResponse:
		var response edgeproto.Response
		if err := json.Unmarshal(envelope.Payload, &response); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		sess.deliver(envelope.ID, response)
		return h.store.touch(ctx, sess.deviceID)
	default:
		// An Edge newer than this server may send types it does not know yet; they still prove it is alive.
		return h.store.touch(ctx, sess.deviceID)
	}
}

// call sends a request to the device's Edge and waits for its answer or for ctx to end.
func (h *hub) call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error) {
	h.mu.Lock()
	sess := h.sessions[deviceID]
	h.mu.Unlock()
	if sess == nil {
		return nil, ErrNotConnected
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	id := strconv.FormatUint(h.nextID.Add(1), 10)
	frame, err := edgeproto.Encode(edgeproto.TypeRequest, id, edgeproto.Request{Method: method, Params: rawParams})
	if err != nil {
		return nil, err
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
			return nil, ErrNotConnected
		}
		if response.Error != "" {
			return nil, errors.New(response.Error)
		}
		return response.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// disconnect closes the device's tunnel, if any; used when the device is removed.
func (h *hub) disconnect(deviceID int64) {
	h.mu.Lock()
	sess := h.sessions[deviceID]
	h.mu.Unlock()
	if sess != nil {
		// Do not make the caller (the DELETE handler) wait for the peer's close frame.
		go sess.conn.Close(websocket.StatusPolicyViolation, "device removed")
	}
}

func (s *session) write(ctx context.Context, frame []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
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

// failPending wakes every caller still waiting on this tunnel.
func (s *session) failPending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended = true
	for id, answer := range s.pending {
		close(answer)
		delete(s.pending, id)
	}
}
