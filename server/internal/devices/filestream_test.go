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

type fileResult struct {
	stream devices.FileStream
	opened edgeproto.FileOpened
	err    error
}

// startFile asks for a file operation in the background and returns the file.open frame the fake Edge got.
func startFile(t *testing.T, e *env, ctx context.Context, d enrolled, conn *websocket.Conn, open edgeproto.FileOpen) (edgeproto.Envelope, <-chan fileResult) {
	t.Helper()
	out := make(chan fileResult, 1)
	go func() {
		s, o, err := e.mod.OpenFile(ctx, d.ID, open)
		out <- fileResult{s, o, err}
	}()
	frame := readEnvelope(t, conn)
	if frame.Type != edgeproto.TypeFileOpen || !strings.HasPrefix(frame.ID, "f") {
		t.Fatalf("frame = %s %s", frame.Type, frame.ID)
	}
	return frame, out
}

func fileOpened(t *testing.T, out <-chan fileResult) fileResult {
	t.Helper()
	select {
	case r := <-out:
		return r
	case <-time.After(15 * time.Second):
		t.Fatal("OpenFile did not return")
		return fileResult{}
	}
}

func openFile(t *testing.T, e *env, ctx context.Context, d enrolled, conn *websocket.Conn, open edgeproto.FileOpen, size int64) (devices.FileStream, string) {
	t.Helper()
	return openFileChunk(t, e, ctx, d, conn, open, size, edgeproto.FileMaxChunk)
}

// openFileChunk is openFile with an Edge that names chunk in file.opened.
func openFileChunk(t *testing.T, e *env, ctx context.Context, d enrolled, conn *websocket.Conn, open edgeproto.FileOpen, size int64, chunk int) (devices.FileStream, string) {
	t.Helper()
	frame, out := startFile(t, e, ctx, d, conn, open)
	var asked edgeproto.FileOpen
	if err := json.Unmarshal(frame.Payload, &asked); err != nil || asked.Chunk != edgeproto.FileMaxChunk {
		t.Fatalf("file.open names chunk %d (%v)", asked.Chunk, err)
	}
	send(t, conn, edgeproto.TypeFileOpened, frame.ID, edgeproto.FileOpened{Path: open.Path, Size: size, Chunk: chunk})
	r := fileOpened(t, out)
	if r.err != nil || r.opened.Size != size {
		t.Fatalf("open: %+v, %v", r.opened, r.err)
	}
	return r.stream, frame.ID
}

func fileClosed(t *testing.T, err error, reason string) *devices.FileClosed {
	t.Helper()
	var closed *devices.FileClosed
	if !errors.As(err, &closed) || closed.Reason != reason {
		t.Fatalf("err = %v, want FileClosed %s", err, reason)
	}
	return closed
}

func TestFileStreamDownload(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	download := edgeproto.FileOpen{Window: "7", RemainingSeconds: 600, User: "ops", Shell: "/bin/bash", Op: edgeproto.FileOpDownload, Path: "/home/ops/a.bin"}

	if _, _, err := e.mod.OpenFile(ctx, d.ID, download); !errors.Is(err, devices.ErrNotConnected) {
		t.Fatalf("no tunnel: %v, want ErrNotConnected", err)
	}
	conn := e.bringOnline(d, "1.0.0")

	t.Run("edge refuses", func(t *testing.T) {
		frame, out := startFile(t, e, ctx, d, conn, download)
		send(t, conn, edgeproto.TypeFileClose, frame.ID, edgeproto.FileClose{Reason: edgeproto.FileReasonTransferDisabled})
		r := fileOpened(t, out)
		if fileClosed(t, r.err, edgeproto.FileReasonTransferDisabled); r.stream != nil {
			t.Fatalf("stream = %v", r.stream)
		}
	})

	t.Run("missing chunk rejects the stream", func(t *testing.T) {
		frame, out := startFile(t, e, ctx, d, conn, download)
		send(t, conn, edgeproto.TypeFileOpened, frame.ID, edgeproto.FileOpened{Path: download.Path, Size: 5})
		r := fileOpened(t, out)
		fileClosed(t, r.err, edgeproto.FileReasonProtocol)
		if r.stream != nil {
			t.Fatalf("stream = %v", r.stream)
		}
		expectFrame(t, conn, edgeproto.TypeFileClose, frame.ID)
	})

	t.Run("bytes, acks and the good end", func(t *testing.T) {
		s, id := openFile(t, e, ctx, d, conn, download, 5)
		send(t, conn, edgeproto.TypeFileData, id, edgeproto.FileData{Data: []byte("hello")})
		data, err := s.Read(ctx)
		if err != nil || string(data) != "hello" {
			t.Fatalf("Read = %q, %v", data, err)
		}
		if err := s.Ack(ctx, len(data)); err != nil {
			t.Fatal(err)
		}
		var ack edgeproto.FileAck
		if err := json.Unmarshal(expectFrame(t, conn, edgeproto.TypeFileAck, id).Payload, &ack); err != nil || ack.Bytes != 5 {
			t.Fatalf("ack = %+v, %v", ack, err)
		}
		send(t, conn, edgeproto.TypeFileClose, id, edgeproto.FileClose{Reason: edgeproto.FileReasonDone, Bytes: 5, SHA256: "abc"})
		_, err = s.Read(ctx)
		if closed := fileClosed(t, err, edgeproto.FileReasonDone); closed.Bytes != 5 || closed.SHA256 != "abc" {
			t.Fatalf("closed = %+v", closed)
		}
	})

	t.Run("an Edge that overruns the window loses the stream, not the tunnel", func(t *testing.T) {
		s, id := openFile(t, e, ctx, d, conn, download, 10<<20)
		chunk := edgeproto.FileData{Data: bytes.Repeat([]byte{'x'}, edgeproto.FileMaxChunk)}
		for range edgeproto.FileWindow/edgeproto.FileMaxChunk + 2 {
			send(t, conn, edgeproto.TypeFileData, id, chunk)
		}
		closeFrame := expectFrame(t, conn, edgeproto.TypeFileClose, id)
		var body edgeproto.FileClose
		_ = json.Unmarshal(closeFrame.Payload, &body)
		if body.Reason != edgeproto.FileReasonProtocol {
			t.Fatalf("close reason = %s", body.Reason)
		}
		_, err := s.Read(ctx) // what was queued is not to be trusted
		fileClosed(t, err, edgeproto.FileReasonProtocol)
		// The tunnel still serves a new stream.
		s, id = openFile(t, e, ctx, d, conn, download, 1)
		s.Close()
		expectFrame(t, conn, edgeproto.TypeFileClose, id)
	})

	t.Run("cancel tells the Edge", func(t *testing.T) {
		s, id := openFile(t, e, ctx, d, conn, download, 100)
		s.Close()
		closeFrame := expectFrame(t, conn, edgeproto.TypeFileClose, id)
		var body edgeproto.FileClose
		_ = json.Unmarshal(closeFrame.Payload, &body)
		if body.Reason != edgeproto.FileReasonCancelled {
			t.Fatalf("close reason = %s", body.Reason)
		}
	})

	t.Run("the tunnel drops", func(t *testing.T) {
		s, _ := openFile(t, e, ctx, d, conn, download, 100)
		conn.CloseNow()
		if _, err := s.Read(ctx); !errors.Is(err, devices.ErrDisconnected) {
			t.Fatalf("Read err = %v, want ErrDisconnected", err)
		}
	})
}

func TestFileStreamUpload(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn := e.bringOnline(d, "1.0.0")
	conn.SetReadLimit(1 << 20) // a full chunk is larger than the library's default limit once encoded
	// A positive chunk below the minimum is clamped, along with its window.
	{
		const chunk, window = 32 << 10, 512 << 10
		size := window + chunk
		upload := edgeproto.FileOpen{Window: "7", RemainingSeconds: 600, User: "ops", Shell: "/bin/bash", Op: edgeproto.FileOpUpload, Path: "/home/ops/small-chunk.bin", Size: int64(size)}
		s, id := openFileChunk(t, e, ctx, d, conn, upload, 0, 1)
		written := make(chan error, 1)
		go func() { written <- s.Write(ctx, bytes.Repeat([]byte{'o'}, size)) }()
		got := 0
		for got < window {
			var data edgeproto.FileData
			if err := json.Unmarshal(expectFrame(t, conn, edgeproto.TypeFileData, id).Payload, &data); err != nil || len(data.Data) > chunk {
				t.Fatalf("data frame with a clamped chunk: %d bytes, %v", len(data.Data), err)
			}
			got += len(data.Data)
		}
		send(t, conn, edgeproto.TypeFileAck, id, edgeproto.FileAck{Bytes: got})
		for got < size {
			var data edgeproto.FileData
			_ = json.Unmarshal(expectFrame(t, conn, edgeproto.TypeFileData, id).Payload, &data)
			got += len(data.Data)
		}
		if err := <-written; err != nil {
			t.Fatalf("Write: %v", err)
		}
		s.Close()
		expectFrame(t, conn, edgeproto.TypeFileClose, id)
	}

	size := edgeproto.FileWindow + 3*edgeproto.FileMaxChunk
	upload := edgeproto.FileOpen{Window: "7", RemainingSeconds: 600, User: "ops", Shell: "/bin/bash", Op: edgeproto.FileOpUpload, Path: "/home/ops/b.bin", Size: int64(size)}
	s, id := openFileChunk(t, e, ctx, d, conn, upload, 0, edgeproto.FileMaxChunk)

	written := make(chan error, 1)
	go func() { written <- s.Write(ctx, bytes.Repeat([]byte{'u'}, size)) }()

	// Exactly one window arrives, then the writer waits for acknowledgements.
	got, largest := 0, 0
	for got < edgeproto.FileWindow {
		var data edgeproto.FileData
		if err := json.Unmarshal(expectFrame(t, conn, edgeproto.TypeFileData, id).Payload, &data); err != nil || len(data.Data) > edgeproto.FileMaxChunk {
			t.Fatalf("data frame: %d bytes, %v", len(data.Data), err)
		}
		got, largest = got+len(data.Data), max(largest, len(data.Data))
	}
	if largest != edgeproto.FileMaxChunk {
		t.Errorf("largest frame %d, want %d", largest, edgeproto.FileMaxChunk)
	}
	select {
	case err := <-written:
		t.Fatalf("Write returned with the window full: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	send(t, conn, edgeproto.TypeFileAck, id, edgeproto.FileAck{Bytes: got})
	for got < size {
		var data edgeproto.FileData
		_ = json.Unmarshal(expectFrame(t, conn, edgeproto.TypeFileData, id).Payload, &data)
		got += len(data.Data)
	}
	if err := <-written; err != nil {
		t.Fatalf("Write: %v", err)
	}

	finished := make(chan error, 1)
	var closed devices.FileClosed
	go func() {
		var err error
		closed, err = s.Finish(ctx)
		finished <- err
	}()
	var last edgeproto.FileData
	if err := json.Unmarshal(expectFrame(t, conn, edgeproto.TypeFileData, id).Payload, &last); err != nil || !last.EOF {
		t.Fatalf("last frame: %+v, %v", last, err)
	}
	send(t, conn, edgeproto.TypeFileClose, id, edgeproto.FileClose{Reason: edgeproto.FileReasonDone, Bytes: int64(size), SHA256: "def"})
	if err := <-finished; err != nil || closed.Bytes != int64(size) || closed.SHA256 != "def" {
		t.Fatalf("Finish = %+v, %v", closed, err)
	}

	t.Run("the Edge fails the upload", func(t *testing.T) {
		s, id := openFile(t, e, ctx, d, conn, upload, 0)
		if err := s.Write(ctx, []byte("abc")); err != nil {
			t.Fatal(err)
		}
		expectFrame(t, conn, edgeproto.TypeFileData, id)
		send(t, conn, edgeproto.TypeFileClose, id, edgeproto.FileClose{Reason: edgeproto.FileReasonNoSpace})
		_, err := s.Finish(ctx)
		fileClosed(t, err, edgeproto.FileReasonNoSpace)
	})
}
