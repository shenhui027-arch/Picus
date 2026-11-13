package devices_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

type openResult struct {
	stream devices.TerminalStream
	opened edgeproto.TermOpened
	err    error
}

// startOpen asks for a terminal in the background and returns the term.open frame the fake Edge got.
func startOpen(t *testing.T, e *env, ctx context.Context, d enrolled, conn *websocket.Conn) (edgeproto.Envelope, <-chan openResult) {
	t.Helper()
	out := make(chan openResult, 1)
	go func() {
		s, o, err := e.mod.OpenTerminal(ctx, d.ID, edgeproto.TermOpen{Cols: 100, Rows: 30, Window: "7", RemainingSeconds: 600})
		out <- openResult{s, o, err}
	}()
	frame := readEnvelope(t, conn)
	if frame.Type != edgeproto.TypeTermOpen || !strings.HasPrefix(frame.ID, "t") {
		t.Fatalf("frame = %s %s", frame.Type, frame.ID)
	}
	var open edgeproto.TermOpen
	if err := json.Unmarshal(frame.Payload, &open); err != nil || open != (edgeproto.TermOpen{Cols: 100, Rows: 30, Window: "7", RemainingSeconds: 600}) {
		t.Fatalf("term.open payload %s: %v", frame.Payload, err)
	}
	return frame, out
}

func result(t *testing.T, out <-chan openResult) openResult {
	t.Helper()
	select {
	case r := <-out:
		return r
	case <-time.After(15 * time.Second):
		t.Fatal("OpenTerminal did not return")
		return openResult{}
	}
}

// openStream opens a terminal the fake Edge accepts.
func openStream(t *testing.T, e *env, ctx context.Context, d enrolled, conn *websocket.Conn) (devices.TerminalStream, string) {
	t.Helper()
	frame, out := startOpen(t, e, ctx, d, conn)
	send(t, conn, edgeproto.TypeTermOpened, frame.ID, edgeproto.TermOpened{User: "ops", Shell: "/bin/bash"})
	r := result(t, out)
	if r.err != nil || r.opened != (edgeproto.TermOpened{User: "ops", Shell: "/bin/bash"}) {
		t.Fatalf("open: %+v, %v", r.opened, r.err)
	}
	t.Cleanup(r.stream.Close)
	return r.stream, frame.ID
}

func readTimeout(t *testing.T, s devices.TerminalStream) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.Read(ctx)
}

func expectClosed(t *testing.T, s devices.TerminalStream, reason string) *devices.TerminalClosed {
	t.Helper()
	_, err := readTimeout(t, s)
	var closed *devices.TerminalClosed
	if !errors.As(err, &closed) || closed.Reason != reason {
		t.Fatalf("Read err = %v, want TerminalClosed %s", err, reason)
	}
	return closed
}

// expectFrame reads frames until one of type typ for stream id, failing on anything else.
func expectFrame(t *testing.T, conn *websocket.Conn, typ, id string) edgeproto.Envelope {
	t.Helper()
	frame := readEnvelope(t, conn)
	if frame.Type != typ || frame.ID != id {
		t.Fatalf("got %s %s %s, want %s %s", frame.Type, frame.ID, frame.Payload, typ, id)
	}
	return frame
}

func termData(n int, b byte) edgeproto.TermData {
	return edgeproto.TermData{Data: bytes.Repeat([]byte{b}, n)}
}

func TestOpenTerminal(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if _, _, err := e.mod.OpenTerminal(ctx, d.ID, edgeproto.TermOpen{Cols: 80, Rows: 24, Window: "7", RemainingSeconds: 60}); !errors.Is(err, devices.ErrNotConnected) {
		t.Fatalf("no tunnel: %v, want ErrNotConnected", err)
	}
	conn := e.bringOnline(d, "1.0.0")

	t.Run("edge refuses", func(t *testing.T) {
		frame, out := startOpen(t, e, ctx, d, conn)
		send(t, conn, edgeproto.TypeTermClose, frame.ID, edgeproto.TermClose{Reason: edgeproto.TermReasonDisabled})
		r := result(t, out)
		var closed *devices.TerminalClosed
		if !errors.As(r.err, &closed) || closed.Reason != edgeproto.TermReasonDisabled || r.stream != nil {
			t.Fatalf("err = %v, stream = %v", r.err, r.stream)
		}
	})

	t.Run("no answer", func(t *testing.T) {
		short, cancelShort := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancelShort()
		frame, out := startOpen(t, e, short, d, conn)
		if r := result(t, out); !errors.Is(r.err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want deadline exceeded", r.err)
		}
		// An Edge answering late must not keep a shell nobody reads.
		closeFrame := expectFrame(t, conn, edgeproto.TypeTermClose, frame.ID)
		var body edgeproto.TermClose
		_ = json.Unmarshal(closeFrame.Payload, &body)
		if body.Reason != edgeproto.TermReasonClosed {
			t.Fatalf("close payload %s", closeFrame.Payload)
		}
		send(t, conn, edgeproto.TypeTermOpened, frame.ID, edgeproto.TermOpened{}) // ignored
	})

	t.Run("output, acks and input", func(t *testing.T) {
		s, id := openStream(t, e, ctx, d, conn)
		send(t, conn, edgeproto.TypeTermData, id, edgeproto.TermData{Data: []byte("hello ")})
		send(t, conn, edgeproto.TypeTermData, id, edgeproto.TermData{Data: []byte("world")})
		var got []byte
		for len(got) < len("hello world") {
			data, err := readTimeout(t, s)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, data...)
		}
		if string(got) != "hello world" {
			t.Fatalf("output %q", got)
		}

		if err := s.Ack(ctx, len(got)); err != nil {
			t.Fatal(err)
		}
		var ack edgeproto.TermAck
		_ = json.Unmarshal(expectFrame(t, conn, edgeproto.TypeTermAck, id).Payload, &ack)
		if ack.Bytes != len(got) {
			t.Errorf("ack = %d", ack.Bytes)
		}

		input := bytes.Repeat([]byte("k"), 2*edgeproto.TermMaxChunk+5)
		if err := s.Write(ctx, input); err != nil {
			t.Fatal(err)
		}
		var typed []byte
		for range 3 {
			var data edgeproto.TermData
			_ = json.Unmarshal(expectFrame(t, conn, edgeproto.TypeTermData, id).Payload, &data)
			if len(data.Data) > edgeproto.TermMaxChunk {
				t.Fatalf("input frame of %d bytes", len(data.Data))
			}
			typed = append(typed, data.Data...)
		}
		if !bytes.Equal(typed, input) {
			t.Fatalf("input arrived as %d bytes", len(typed))
		}

		if err := s.Resize(ctx, 120, 40); err != nil {
			t.Fatal(err)
		}
		var size edgeproto.TermResize
		_ = json.Unmarshal(expectFrame(t, conn, edgeproto.TypeTermResize, id).Payload, &size)
		if size != (edgeproto.TermResize{Cols: 120, Rows: 40}) {
			t.Errorf("resize = %+v", size)
		}

		// Output queued before the Edge's close is still read, then the close.
		code := 2
		send(t, conn, edgeproto.TypeTermData, id, edgeproto.TermData{Data: []byte("bye")})
		send(t, conn, edgeproto.TypeTermClose, id, edgeproto.TermClose{Reason: edgeproto.TermReasonExit, ExitCode: &code})
		eventuallyQueued := func() []byte {
			data, err := readTimeout(t, s)
			if err != nil {
				t.Fatalf("queued output lost: %v", err)
			}
			return data
		}
		if data := eventuallyQueued(); string(data) != "bye" {
			t.Fatalf("got %q", data)
		}
		if closed := expectClosed(t, s, edgeproto.TermReasonExit); closed.ExitCode == nil || *closed.ExitCode != 2 {
			t.Fatalf("exit code %v", closed.ExitCode)
		}
		if err := s.Write(ctx, []byte("late")); err == nil {
			t.Error("Write after the close succeeded")
		}
	})

	t.Run("close", func(t *testing.T) {
		s, id := openStream(t, e, ctx, d, conn)
		s.Close()
		s.Close()
		var body edgeproto.TermClose
		_ = json.Unmarshal(expectFrame(t, conn, edgeproto.TypeTermClose, id).Payload, &body)
		if body.Reason != edgeproto.TermReasonClosed {
			t.Fatalf("close reason %q", body.Reason)
		}
		expectClosed(t, s, edgeproto.TermReasonClosed)
	})

	t.Run("output past the window", func(t *testing.T) {
		s, id := openStream(t, e, ctx, d, conn)
		sent := 0
		for sent <= edgeproto.TermWindow+edgeproto.TermMaxChunk {
			send(t, conn, edgeproto.TypeTermData, id, termData(edgeproto.TermMaxChunk, 'x'))
			sent += edgeproto.TermMaxChunk
		}
		var body edgeproto.TermClose
		_ = json.Unmarshal(expectFrame(t, conn, edgeproto.TypeTermClose, id).Payload, &body)
		if body.Reason != edgeproto.TermReasonProtocol {
			t.Fatalf("close reason %q", body.Reason)
		}
		expectClosed(t, s, edgeproto.TermReasonProtocol)
	})

	t.Run("oversized frame", func(t *testing.T) {
		s, id := openStream(t, e, ctx, d, conn)
		send(t, conn, edgeproto.TypeTermData, id, termData(edgeproto.TermMaxChunk+1, 'x'))
		expectFrame(t, conn, edgeproto.TypeTermClose, id)
		expectClosed(t, s, edgeproto.TermReasonProtocol)
	})

	t.Run("calls work while a terminal is open", func(t *testing.T) {
		s, id := openStream(t, e, ctx, d, conn)
		out := make(chan error, 1)
		go func() {
			_, err := e.mod.Call(ctx, d.ID, edgeproto.MethodPing, nil)
			out <- err
		}()
		request := readEnvelope(t, conn)
		if request.Type != edgeproto.TypeRequest {
			t.Fatalf("frame = %s", request.Type)
		}
		send(t, conn, edgeproto.TypeTermData, id, edgeproto.TermData{Data: []byte("busy")})
		send(t, conn, edgeproto.TypeResponse, request.ID, edgeproto.Response{Result: json.RawMessage(`{}`)})
		if err := <-out; err != nil {
			t.Fatalf("call: %v", err)
		}
		if data, err := readTimeout(t, s); err != nil || string(data) != "busy" {
			t.Fatalf("output %q, %v", data, err)
		}
		s.Close()
		expectFrame(t, conn, edgeproto.TypeTermClose, id)
	})

	t.Run("tunnel drops", func(t *testing.T) {
		s, _ := openStream(t, e, ctx, d, conn)
		_ = conn.CloseNow()
		if _, err := readTimeout(t, s); !errors.Is(err, devices.ErrDisconnected) {
			t.Fatalf("Read err = %v, want ErrDisconnected", err)
		}
	})
}
