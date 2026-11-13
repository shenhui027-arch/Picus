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

// OpenTerminal asks the device's Edge for a shell and waits (edgeproto.TermOpenTimeout at most) for
// it to start. No tunnel -> ErrNotConnected; the Edge refused -> *TerminalClosed; no answer in
// time, which is what an Edge too old for terminals does -> context.DeadlineExceeded.
func (m *Module) OpenTerminal(ctx context.Context, deviceID int64, open edgeproto.TermOpen) (TerminalStream, edgeproto.TermOpened, error) {
	return m.hub.openTerminal(ctx, deviceID, open)
}
