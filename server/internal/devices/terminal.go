package devices

import (
	"context"

	"picus/internal/edgeproto"
)

// TerminalStream is one terminal on a device, carried by its tunnel (edgeproto/terminal.go). It is
// used by one reader and one writer at a time; Close may be called from anywhere, more than once.
type TerminalStream interface {
	// Read returns the next piece of terminal output. When the Edge ended the stream it returns a
	// *TerminalClosed; when the tunnel dropped, ErrDisconnected; when ctx ended, its error.
	Read(ctx context.Context) ([]byte, error)
	// Ack tells the Edge that n bytes returned by Read have been dealt with (shown and recorded),
	// so it may send that many more. Without it the Edge stops after edgeproto.TermWindow bytes.
	Ack(ctx context.Context, n int) error
	// Write sends keystrokes, split into frames of at most edgeproto.TermMaxChunk bytes.
	Write(ctx context.Context, data []byte) error
	Resize(ctx context.Context, cols, rows int) error
	// Close ends the stream and tells the Edge to kill the shell. It does not wait for the Edge.
	Close()
}

// TerminalClosed is the Edge ending a terminal stream, or refusing to open one: Reason is one of
// the edgeproto.TermReason codes.
type TerminalClosed struct {
	Reason   string
	ExitCode *int
}

func (e *TerminalClosed) Error() string { return "terminal closed: " + e.Reason }

// OpenTerminal asks the device's terminal Edge (CapabilityTerminal) for a shell and waits
// (edgeproto.TermOpenTimeout at most) for it to start. No tunnel -> ErrNotConnected; the Edge refused -> *TerminalClosed; no answer in
// time -> context.DeadlineExceeded.
func (m *Module) OpenTerminal(ctx context.Context, deviceID int64, open edgeproto.TermOpen) (TerminalStream, edgeproto.TermOpened, error) {
	agentID, err := m.agentFor(ctx, deviceID, edgeproto.TypeTermOpen, nil)
	if err != nil {
		return nil, edgeproto.TermOpened{}, err
	}
	return m.hub.openTerminal(ctx, agentID, open)
}

// FileStream is one file operation on a device (edgeproto/file.go): a directory listing, a
// download or an upload. One goroutine reads or writes at a time; Close may be called from
// anywhere, more than once.
type FileStream interface {
	// Read returns the next bytes of a download or a listing. It returns a *FileClosed when the
	// Edge ended the stream (Reason "done" is the good end and carries Bytes and SHA256),
	// ErrDisconnected when the tunnel dropped, and ctx's error when ctx ended.
	Read(ctx context.Context) ([]byte, error)
	// Ack tells the Edge that n bytes returned by Read have been dealt with, so it may send more.
	Ack(ctx context.Context, n int) error
	// Write sends bytes of an upload, in frames no larger than the Edge accepts, and blocks while
	// the window that goes with them is unacknowledged (edgeproto.FileFlow). It fails with what ended the stream.
	Write(ctx context.Context, data []byte) error
	// Finish marks the end of an upload's data and waits for the Edge to put the file in place:
	// the returned FileClosed has Reason "done" on success. Anything else is the error.
	Finish(ctx context.Context) (FileClosed, error)
	// Close cancels the operation ("cancelled" to the Edge) unless it is over already.
	Close()
}

// FileClosed is the Edge ending a file stream or refusing to open one: Reason is one of the
// edgeproto.FileReason codes.
type FileClosed struct {
	Reason    string
	Bytes     int64
	SHA256    string
	Truncated bool
}

func (e *FileClosed) Error() string { return "file stream closed: " + e.Reason }

// OpenFile asks the device's terminal Edge to start a file operation and waits (edgeproto.FileOpenTimeout
// at most) for it to say it runs. No tunnel -> ErrNotConnected; the Edge refused -> *FileClosed;
// no answer in time -> context.DeadlineExceeded.
func (m *Module) OpenFile(ctx context.Context, deviceID int64, open edgeproto.FileOpen) (FileStream, edgeproto.FileOpened, error) {
	agentID, err := m.agentFor(ctx, deviceID, edgeproto.TypeFileOpen, nil)
	if err != nil {
		return nil, edgeproto.FileOpened{}, err
	}
	return m.hub.openFile(ctx, agentID, open)
}
