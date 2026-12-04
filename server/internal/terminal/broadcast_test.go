package terminal

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestBroadcastRecordedWindow(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	conn, sid := e.open(alice, id)
	stream := e.devs.stream(t)

	sendBroadcastFrames(t, conn, stream,
		`{"type":"broadcast","on":true,"panes":3}`,
		`{"type":"broadcast","on":true,"panes":4}`,
		`{"type":"broadcast","on":false,"panes":3}`,
	)
	const output = "broadcast output\r\n"
	stream.feed(output)
	if typ, data := readFrame(t, conn); typ != websocket.MessageBinary || string(data) != output {
		t.Fatalf("output frame %v %q", typ, data)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	s := e.waitEnded(sid)
	if s.RecordingBytes != int64(len(output)) {
		t.Fatalf("recorded %d bytes, want %d", s.RecordingBytes, len(output))
	}

	lines := e.recordingLines(sid)
	if marks := recordedBroadcastMarks(t, lines); !slices.Equal(marks, []string{"on", "off"}) {
		t.Fatalf("broadcast marks %v, want [on off]", marks)
	}
	if shown := shownOutput(t, lines); shown != output {
		t.Fatalf("recorded output %q, want %q", shown, output)
	}
	checkBroadcastAudit(e, id, sid, broadcastAuditMark{on: true, panes: 3}, broadcastAuditMark{on: false, panes: 3})
}

func TestBroadcastInvalidFramesAndPaneCounts(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	conn, sid := e.open(alice, id)

	sendBroadcastFrames(t, conn, e.devs.stream(t),
		`{"type":"broadcast","on":false,"panes":3}`,
		`{"type":"broadcast","on":true,"panes":0}`,
		`{"type":"broadcast","panes":3}`,
		`{"type":"broadcast","on":"false","panes":3}`,
		`{"type":"broadcast","on":false,"panes":-1}`,
		fmt.Sprintf(`{"type":"broadcast","on":true,"panes":%d}`, maxBroadcastPanes+1),
	)
	_ = conn.Close(websocket.StatusNormalClosure, "")
	e.waitEnded(sid)

	if marks := recordedBroadcastMarks(t, e.recordingLines(sid)); !slices.Equal(marks, []string{"on", "off", "on"}) {
		t.Fatalf("broadcast marks %v, want [on off on]", marks)
	}
	checkBroadcastAudit(e, id, sid, broadcastAuditMark{on: true}, broadcastAuditMark{on: false}, broadcastAuditMark{on: true})
}

func TestBroadcastMarkLimit(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	conn, sid := e.open(alice, e.approved(alice, bob))
	stream := e.devs.stream(t)

	frames := make([]string, maxBroadcastMarks+10)
	for i := range frames {
		frames[i] = fmt.Sprintf(`{"type":"broadcast","on":%t,"panes":2}`, i%2 == 0)
	}
	sendBroadcastFrames(t, conn, stream, frames...)
	const output = "output after broadcast limit\r\n"
	stream.feed(output)
	if typ, data := readFrame(t, conn); typ != websocket.MessageBinary || string(data) != output {
		t.Fatalf("output frame %v %q", typ, data)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	e.waitEnded(sid)

	if marks := recordedBroadcastMarks(t, e.recordingLines(sid)); len(marks) != maxBroadcastMarks {
		t.Fatalf("got %d recorded marks, want %d", len(marks), maxBroadcastMarks)
	}
	if rows := e.audit("terminal.broadcast"); len(rows) != maxBroadcastMarks {
		t.Fatalf("got %d audit rows, want %d", len(rows), maxBroadcastMarks)
	}
}

func TestBroadcastUnrecordedWindow(t *testing.T) {
	e := newEnv(t, Options{})
	alice := e.login("alice", "operator")
	bob := e.login("bob", "operator")
	id := e.approved(alice, bob)
	e.exec(`UPDATE terminal_windows SET recorded = FALSE WHERE request_id = $1`, id)
	conn, sid := e.open(alice, id)

	sendBroadcastFrames(t, conn, e.devs.stream(t),
		`{"type":"broadcast","on":true,"panes":2}`,
		`{"type":"broadcast","on":false,"panes":2}`,
	)
	_ = conn.Close(websocket.StatusNormalClosure, "")
	s := e.waitEnded(sid)

	if n := e.count(`SELECT count(*) FROM terminal_recording_chunks WHERE session_id = $1`, sid); n != 0 || s.Recorded {
		t.Fatalf("session recorded=%t with %d chunks", s.Recorded, n)
	}
	checkBroadcastAudit(e, id, sid, broadcastAuditMark{on: true, panes: 2}, broadcastAuditMark{on: false, panes: 2})
}

func TestRecorderBroadcast(t *testing.T) {
	var missing *recorder
	missing.broadcast(true)
	missing.broadcast(false)

	r := &recorder{start: time.Now(), max: 8, bytes: 8}
	r.broadcast(true)
	r.broadcast(false)
	if lines := regexp.MustCompile(`^\[[0-9]+,"b","on"\]\n\[[0-9]+,"b","off"\]\n$`); !lines.Match(r.buf) {
		t.Fatalf("unexpected recording %q", r.buf)
	}
	if r.bytes != 8 {
		t.Fatalf("broadcast changed output byte count to %d", r.bytes)
	}
}

func sendBroadcastFrames(t *testing.T, conn *websocket.Conn, stream *memStream, frames ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, frame := range frames {
		if err := conn.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
			t.Fatalf("write broadcast frame: %v", err)
		}
	}
	// Once this keystroke reaches the shell, the preceding browser frames have been handled.
	const input = "typed after broadcast\n"
	if err := conn.Write(ctx, websocket.MessageBinary, []byte(input)); err != nil {
		t.Fatalf("write keystroke after broadcast: %v", err)
	}
	eventually(t, func() bool { return stream.typed() == input })
}

func recordedBroadcastMarks(t *testing.T, lines []string) []string {
	t.Helper()
	var marks []string
	for _, line := range lines {
		var event []any
		if err := json.Unmarshal([]byte(line), &event); err != nil || len(event) != 3 {
			t.Fatalf("bad recording line %q", line)
		}
		if event[1] == "b" {
			state, ok := event[2].(string)
			if !ok {
				t.Fatalf("bad broadcast mark %q", line)
			}
			marks = append(marks, state)
		}
	}
	return marks
}

type broadcastAuditMark struct {
	on    bool
	panes int
}

func checkBroadcastAudit(e *env, windowID, sessionID int64, want ...broadcastAuditMark) {
	e.t.Helper()
	rows := e.audit("terminal.broadcast")
	if len(rows) != len(want) {
		e.t.Fatalf("broadcast audit has %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	target := fmt.Sprintf("terminal_window:%d", windowID)
	for i, mark := range want {
		row := rows[i]
		detail := map[string]any{"session": float64(sessionID), "on": mark.on, "panes": float64(mark.panes)}
		if row.actor != "alice" || row.target != target || !maps.Equal(row.detail, detail) {
			e.t.Errorf("broadcast audit row %d: got %+v, want alice %s %v", i, row, target, detail)
		}
	}
}
