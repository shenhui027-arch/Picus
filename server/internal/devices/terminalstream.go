package devices

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"

	"picus/internal/edgeproto"
)

// openTerminal registers a stream on the device's tunnel, sends term.open and waits for the Edge to
// answer term.opened (or term.close), for edgeproto.TermOpenTimeout at most.
func (h *hub) openTerminal(ctx context.Context, deviceID int64, open edgeproto.TermOpen) (TerminalStream, edgeproto.TermOpened, error) {
	h.mu.Lock()
	sess := h.sessions[deviceID]
	h.mu.Unlock()
	if sess == nil {
		return nil, edgeproto.TermOpened{}, ErrNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, edgeproto.TermOpenTimeout)
	defer cancel()
	if err := sess.require(ctx, edgeproto.TypeTermOpen); err != nil {
		return nil, edgeproto.TermOpened{}, err
	}
	id := "t" + strconv.FormatUint(h.nextID.Add(1), 10)
	frame, err := edgeproto.Encode(edgeproto.TypeTermOpen, id, open)
	if err != nil {
		return nil, edgeproto.TermOpened{}, err
	}
	st := &termStream{id: id, sess: sess, opened: make(chan edgeproto.TermOpened, 1), notify: make(chan struct{}, 1), done: make(chan struct{})}
	sess.mu.Lock()
	if sess.ended {
		sess.mu.Unlock()
		return nil, edgeproto.TermOpened{}, ErrNotConnected
	}
	if sess.streams == nil {
		sess.streams = map[string]*termStream{}
	}
	sess.streams[id] = st
	sess.mu.Unlock()

	if err := sess.write(ctx, frame); err != nil {
		st.Close()
		return nil, edgeproto.TermOpened{}, err
	}
	select {
	case opened := <-st.opened:
		return st, opened, nil
	case <-st.done:
		// The Edge refused (or the tunnel dropped) before the shell started.
		return nil, edgeproto.TermOpened{}, st.failed()
	case <-ctx.Done():
		// An Edge that answers late must not keep a shell nobody reads.
		st.Close()
		return nil, edgeproto.TermOpened{}, ctx.Err()
	}
}

// termStream is the server's end of one terminal. Output frames from the Edge are queued by the
// tunnel's read loop, which must never block; the window the Edge honours bounds the queue.
type termStream struct {
	id     string
	sess   *session
	opened chan edgeproto.TermOpened // the first term.opened
	notify chan struct{}             // wakes the reader; capacity 1

	mu     sync.Mutex
	queue  [][]byte
	queued int   // bytes in queue
	err    error // why the stream ended; nil while it runs
	done   chan struct{}
}

// handleTerm takes a term.* frame from the tunnel's read loop. Frames for streams this side does not
// know (closed already, or never opened) are dropped.
func (s *session) handleTerm(envelope edgeproto.Envelope) {
	s.mu.Lock()
	st := s.streams[envelope.ID]
	s.mu.Unlock()
	if st == nil {
		return
	}
	switch envelope.Type {
	case edgeproto.TypeTermOpened:
		var opened edgeproto.TermOpened
		if json.Unmarshal(envelope.Payload, &opened) != nil {
			st.violation()
			return
		}
		select {
		case st.opened <- opened:
		default: // a repeated term.opened changes nothing
		}
	case edgeproto.TypeTermData:
		var data edgeproto.TermData
		if json.Unmarshal(envelope.Payload, &data) != nil || len(data.Data) > edgeproto.TermMaxChunk {
			st.violation()
			return
		}
		st.push(data.Data)
	case edgeproto.TypeTermClose:
		var closed edgeproto.TermClose
		if json.Unmarshal(envelope.Payload, &closed) != nil || closed.Reason == "" {
			closed.Reason = edgeproto.TermReasonProtocol
		}
		st.end(&TerminalClosed{Reason: closed.Reason, ExitCode: closed.ExitCode}, false)
	}
}

func (st *termStream) push(data []byte) {
	if len(data) == 0 {
		return
	}
	st.mu.Lock()
	if st.err != nil {
		st.mu.Unlock()
		return
	}
	st.queue = append(st.queue, data)
	st.queued += len(data)
	// An Edge that honours the window never has more than TermWindow unacknowledged; one frame of
	// slack covers an ack crossing a frame in flight.
	over := st.queued > edgeproto.TermWindow+edgeproto.TermMaxChunk
	st.mu.Unlock()
	if over {
		st.violation()
		return
	}
	st.wake()
}

// violation ends the stream because the Edge broke the protocol; the tunnel itself stays up.
func (st *termStream) violation() {
	if st.end(&TerminalClosed{Reason: edgeproto.TermReasonProtocol}, true) {
		st.sendClose(edgeproto.TermReasonProtocol)
	}
}

// end records why the stream is over and unregisters it. It reports whether this call ended it.
// discard drops queued output (after a protocol violation it is not to be trusted); otherwise the
// reader gets what was queued before the error.
func (st *termStream) end(err error, discard bool) bool {
	st.mu.Lock()
	if st.err != nil {
		st.mu.Unlock()
		return false
	}
	st.err = err
	if discard {
		st.queue, st.queued = nil, 0
	}
	close(st.done)
	st.mu.Unlock()
	st.sess.mu.Lock()
	if st.sess.streams[st.id] == st {
		delete(st.sess.streams, st.id)
	}
	st.sess.mu.Unlock()
	st.wake()
	return true
}

func (st *termStream) wake() {
	select {
	case st.notify <- struct{}{}:
	default:
	}
}

// sendClose tells the Edge to end the stream without making the caller wait for the write.
func (st *termStream) sendClose(reason string) {
	frame, err := edgeproto.Encode(edgeproto.TypeTermClose, st.id, edgeproto.TermClose{Reason: reason})
	if err != nil {
		return
	}
	go func() { _ = st.sess.write(context.Background(), frame) }()
}

func (st *termStream) Read(ctx context.Context) ([]byte, error) {
	for {
		st.mu.Lock()
		if len(st.queue) > 0 {
			data := st.queue[0]
			st.queue[0] = nil
			st.queue = st.queue[1:]
			st.queued -= len(data)
			st.mu.Unlock()
			return data, nil
		}
		err := st.err
		st.mu.Unlock()
		if err != nil {
			return nil, err
		}
		select {
		case <-st.notify:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// failed returns the reason the stream ended, or nil while it runs.
func (st *termStream) failed() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.err
}

func (st *termStream) send(ctx context.Context, typ string, payload any) error {
	if err := st.failed(); err != nil {
		return err
	}
	frame, err := edgeproto.Encode(typ, st.id, payload)
	if err != nil {
		return err
	}
	return st.sess.write(ctx, frame)
}

func (st *termStream) Write(ctx context.Context, data []byte) error {
	for len(data) > 0 {
		n := min(len(data), edgeproto.TermMaxChunk)
		if err := st.send(ctx, edgeproto.TypeTermData, edgeproto.TermData{Data: data[:n]}); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (st *termStream) Ack(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	return st.send(ctx, edgeproto.TypeTermAck, edgeproto.TermAck{Bytes: n})
}

func (st *termStream) Resize(ctx context.Context, cols, rows int) error {
	return st.send(ctx, edgeproto.TypeTermResize, edgeproto.TermResize{Cols: cols, Rows: rows})
}

func (st *termStream) Close() {
	if st.end(&TerminalClosed{Reason: edgeproto.TermReasonClosed}, true) {
		st.sendClose(edgeproto.TermReasonClosed)
	}
}

// takeStreamsLocked empties the tunnel's stream table (s.mu held); failPending ends the streams once
// it has released s.mu, since ending a stream takes that lock again.
func (s *session) takeStreamsLocked() []*termStream {
	streams := make([]*termStream, 0, len(s.streams))
	for _, st := range s.streams {
		streams = append(streams, st)
	}
	s.streams = nil
	return streams
}
