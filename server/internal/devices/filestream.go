package devices

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"

	"picus/internal/edgeproto"
)

// openFile registers a stream on the device's tunnel, sends file.open and waits for the Edge to
// answer file.opened (or file.close), for edgeproto.FileOpenTimeout at most.
func (h *hub) openFile(ctx context.Context, deviceID int64, open edgeproto.FileOpen) (FileStream, edgeproto.FileOpened, error) {
	h.mu.Lock()
	sess := h.sessions[deviceID]
	h.mu.Unlock()
	if sess == nil {
		return nil, edgeproto.FileOpened{}, ErrNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, edgeproto.FileOpenTimeout)
	defer cancel()
	if err := sess.require(ctx, edgeproto.TypeFileOpen); err != nil {
		return nil, edgeproto.FileOpened{}, err
	}
	id := "f" + strconv.FormatUint(h.nextID.Add(1), 10)
	open.Chunk = edgeproto.FileMaxChunk
	frame, err := edgeproto.Encode(edgeproto.TypeFileOpen, id, open)
	if err != nil {
		return nil, edgeproto.FileOpened{}, err
	}
	st := &fileStream{
		id: id, sess: sess, opened: make(chan edgeproto.FileOpened, 1),
		notify: make(chan struct{}, 1), acked: make(chan struct{}, 1), done: make(chan struct{}),
	}
	st.chunk, st.window = edgeproto.FileFlow(0)
	sess.mu.Lock()
	if sess.ended {
		sess.mu.Unlock()
		return nil, edgeproto.FileOpened{}, ErrNotConnected
	}
	if sess.files == nil {
		sess.files = map[string]*fileStream{}
	}
	sess.files[id] = st
	sess.mu.Unlock()

	if err := sess.write(ctx, frame); err != nil {
		st.Close()
		return nil, edgeproto.FileOpened{}, err
	}
	select {
	case opened := <-st.opened:
		return st, opened, nil
	case <-st.done:
		// An empty file or a short listing may end before the opener runs again.
		select {
		case opened := <-st.opened:
			return st, opened, nil
		default:
			return nil, edgeproto.FileOpened{}, st.failed()
		}
	case <-ctx.Done():
		// An Edge answering late must not keep a transfer nobody reads or writes.
		st.Close()
		return nil, edgeproto.FileOpened{}, ctx.Err()
	}
}

// fileStream is the server's end of one file operation. The tunnel's read loop queues incoming
// bytes without blocking; uploads wait for acknowledgements on their own goroutine.
type fileStream struct {
	id     string
	sess   *session
	opened chan edgeproto.FileOpened // the first file.opened
	notify chan struct{}             // wakes the reader; capacity 1
	acked  chan struct{}             // wakes a writer waiting for the window; capacity 1
	sendMu sync.Mutex                // orders data and acknowledgements before the closing frame

	mu      sync.Mutex
	queue   [][]byte
	queued  int // bytes in queue
	unacked int // upload bytes sent and not yet acknowledged
	// chunk and window pace an upload: FileFlow of the Chunk the Edge named in file.opened.
	chunk, window int
	err           error // why the stream ended; nil while it runs
	done          chan struct{}
}

// handleFile takes a file.* frame from the tunnel's read loop. Unknown streams are already over,
// or were never opened here, and their frames are dropped.
func (s *session) handleFile(envelope edgeproto.Envelope) {
	s.mu.Lock()
	st := s.files[envelope.ID]
	s.mu.Unlock()
	if st == nil {
		return
	}
	switch envelope.Type {
	case edgeproto.TypeFileOpened:
		var opened edgeproto.FileOpened
		if json.Unmarshal(envelope.Payload, &opened) != nil {
			st.violation()
			return
		}
		st.mu.Lock()
		st.chunk, st.window = edgeproto.FileFlow(opened.Chunk)
		st.mu.Unlock()
		select {
		case st.opened <- opened:
		default: // a repeated file.opened changes nothing
		}
	case edgeproto.TypeFileData:
		var data edgeproto.FileData
		if json.Unmarshal(envelope.Payload, &data) != nil || len(data.Data) > edgeproto.FileMaxChunk || data.EOF {
			st.violation()
			return
		}
		st.push(data.Data)
	case edgeproto.TypeFileAck:
		var ack edgeproto.FileAck
		if json.Unmarshal(envelope.Payload, &ack) != nil {
			st.violation()
			return
		}
		st.ack(ack.Bytes)
	case edgeproto.TypeFileClose:
		var closed edgeproto.FileClose
		if json.Unmarshal(envelope.Payload, &closed) != nil || closed.Reason == "" {
			st.violation()
			return
		}
		st.end(&FileClosed{Reason: closed.Reason, Bytes: closed.Bytes, SHA256: closed.SHA256, Truncated: closed.Truncated}, false)
	}
}

func (st *fileStream) push(data []byte) {
	if len(data) == 0 {
		return
	}
	st.mu.Lock()
	if st.err != nil {
		st.mu.Unlock()
		return
	}
	// One frame of slack covers an ack crossing a frame in flight.
	if st.queued+len(data) > edgeproto.FileWindow+edgeproto.FileMaxChunk {
		st.mu.Unlock()
		st.violation()
		return
	}
	st.queue = append(st.queue, data)
	st.queued += len(data)
	st.mu.Unlock()
	st.wake()
}

func (st *fileStream) ack(n int) {
	st.mu.Lock()
	if st.err != nil {
		st.mu.Unlock()
		return
	}
	if n <= 0 || n > st.unacked {
		st.mu.Unlock()
		st.violation()
		return
	}
	st.unacked -= n
	st.mu.Unlock()
	select {
	case st.acked <- struct{}{}:
	default:
	}
}

// violation ends the stream because the Edge broke the protocol; the tunnel itself stays up.
func (st *fileStream) violation() {
	if st.end(&FileClosed{Reason: edgeproto.FileReasonProtocol}, true) {
		st.sendClose(edgeproto.FileReasonProtocol)
	}
}

// end records why the stream is over and unregisters it. It reports whether this call ended it.
// discard drops queued bytes; otherwise the reader gets what was queued before the error.
func (st *fileStream) end(err error, discard bool) bool {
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
	if st.sess.files[st.id] == st {
		delete(st.sess.files, st.id)
	}
	st.sess.mu.Unlock()
	st.wake()
	return true
}

func (st *fileStream) wake() {
	select {
	case st.notify <- struct{}{}:
	default:
	}
}

// sendClose tells the Edge to end the stream without making the caller wait for the write.
func (st *fileStream) sendClose(reason string) {
	frame, err := edgeproto.Encode(edgeproto.TypeFileClose, st.id, edgeproto.FileClose{Reason: reason})
	if err != nil {
		return
	}
	go func() {
		st.sendMu.Lock()
		defer st.sendMu.Unlock()
		_ = st.sess.write(context.Background(), frame)
	}()
}

func (st *fileStream) Read(ctx context.Context) ([]byte, error) {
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
func (st *fileStream) failed() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.err
}

func (st *fileStream) send(ctx context.Context, typ string, payload any) error {
	st.sendMu.Lock()
	defer st.sendMu.Unlock()
	if err := st.failed(); err != nil {
		return err
	}
	frame, err := edgeproto.Encode(typ, st.id, payload)
	if err != nil {
		return err
	}
	return st.sess.write(ctx, frame)
}

func (st *fileStream) Write(ctx context.Context, data []byte) error {
	for len(data) > 0 {
		st.mu.Lock()
		if st.err != nil {
			err := st.err
			st.mu.Unlock()
			return err
		}
		room := st.window - st.unacked
		if room <= 0 {
			st.mu.Unlock()
			select {
			case <-st.acked:
				continue
			case <-st.done:
				return st.failed()
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		n := min(len(data), st.chunk, room)
		// Reserve the bytes before sending, since the Edge may acknowledge the frame immediately.
		st.unacked += n
		st.mu.Unlock()
		if err := st.send(ctx, edgeproto.TypeFileData, edgeproto.FileData{Data: data[:n]}); err != nil {
			return err
		}
		data = data[n:]
	}
	return st.failed()
}

func (st *fileStream) Ack(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	return st.send(ctx, edgeproto.TypeFileAck, edgeproto.FileAck{Bytes: n})
}

func (st *fileStream) Finish(ctx context.Context) (FileClosed, error) {
	err := st.send(ctx, edgeproto.TypeFileData, edgeproto.FileData{EOF: true})
	if err == nil {
		select {
		case <-st.done:
			err = st.failed()
		case <-ctx.Done():
			return FileClosed{}, ctx.Err()
		}
	}
	if closed, ok := err.(*FileClosed); ok {
		if closed.Reason == edgeproto.FileReasonDone {
			return *closed, nil
		}
		return *closed, err
	}
	return FileClosed{}, err
}

func (st *fileStream) Close() {
	if st.end(&FileClosed{Reason: edgeproto.FileReasonCancelled}, true) {
		st.sendClose(edgeproto.FileReasonCancelled)
	}
}

// takeFilesLocked empties the tunnel's file stream table (s.mu held); failPending ends the streams
// once it has released s.mu, since ending a stream takes that lock again.
func (s *session) takeFilesLocked() []*fileStream {
	streams := make([]*fileStream, 0, len(s.files))
	for _, st := range s.files {
		streams = append(streams, st)
	}
	s.files = nil
	return streams
}
