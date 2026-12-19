package terminal

// The recording of a session is a run of lines, one event each, stored in terminal_recording_chunks
// in the order they happened:
//
//	[<ms>,"o","<base64 of what the terminal printed>"]
//	[<ms>,"r","<cols>x<rows>"]
//	[<ms>,"b","on"]
//
// ms is the offset from the start of the session. "o" is output exactly as it was shown, "r" a
// window size (the first line is the opening size), "b" the console starting ("on") or stopping
// ("off") to send this session what is typed in the other panes of its tab (broadcast.go). A
// reader skips kinds it does not know. Keystrokes are never recorded: what a person
// types can be a password the terminal does not echo. What the terminal prints can be sensitive too,
// so the recording is only read through the module (see Module.recording), which checks who asks
// and audits the read.
//
// A replay is served as application/x-ndjson: one header line
//
//	{"version":2,"cols":80,"rows":24,"started_at":"...","duration_ms":1234}
//
// then the stored lines as they are, and a final {"type":"complete"} line on success.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"picus/internal/redact"
)

const (
	flushBytes = 64 << 10 // a chunk is stored once this much is waiting
	// writeRecordTimeout bounds one store of a chunk.
	writeRecordTimeout = 10 * time.Second
)

// recorder collects a session's events and stores them in chunks. It is used by one goroutine. A
// nil recorder is a session of a window its approver chose not to record: it keeps nothing.
type recorder struct {
	db        querier
	sessionID int64
	start     time.Time
	max       int64 // most raw output bytes a recording may hold

	buf   []byte
	seq   int
	bytes int64 // raw output bytes so far, not the encoded size
}

func newRecorder(db querier, sessionID int64, max int64, cols, rows int) *recorder {
	r := &recorder{db: db, sessionID: sessionID, start: time.Now(), max: max}
	r.resize(cols, rows)
	return r
}

func (r *recorder) offset() int64 { return time.Since(r.start).Milliseconds() }

func (r *recorder) resize(cols, rows int) {
	if r == nil {
		return
	}
	r.buf = append(r.buf, '[')
	r.buf = strconv.AppendInt(r.buf, r.offset(), 10)
	r.buf = append(r.buf, `,"r","`...)
	r.buf = strconv.AppendInt(r.buf, int64(cols), 10)
	r.buf = append(r.buf, 'x')
	r.buf = strconv.AppendInt(r.buf, int64(rows), 10)
	r.buf = append(r.buf, '"', ']', '\n')
}

// output adds what the terminal printed; false when it would take the recording past its limit, in
// which case nothing is added.
func (r *recorder) output(p []byte) bool {
	if r == nil {
		return true
	}
	if r.bytes+int64(len(p)) > r.max {
		return false
	}
	r.bytes += int64(len(p))
	redacted, _ := redact.String(string(p))
	r.buf = append(r.buf, '[')
	r.buf = strconv.AppendInt(r.buf, r.offset(), 10)
	r.buf = append(r.buf, `,"o","`...)
	r.buf = base64.StdEncoding.AppendEncode(r.buf, []byte(redacted))
	r.buf = append(r.buf, '"', ']', '\n')
	return true
}

func (r *recorder) full() bool { return r != nil && len(r.buf) >= flushBytes }

// size is the raw output kept so far.
func (r *recorder) size() int64 {
	if r == nil {
		return 0
	}
	return r.bytes
}

// flush stores what is waiting. On failure the buffer is kept; the caller ends the session.
func (r *recorder) flush(ctx context.Context) error {
	if r == nil || len(r.buf) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeRecordTimeout)
	defer cancel()
	if err := appendChunk(ctx, r.db, r.sessionID, r.seq, r.buf, r.bytes); err != nil {
		return err
	}
	r.seq++
	r.buf = r.buf[:0]
	return nil
}

// writeRecording streams the replay of an ended session. It flushes after the header and each
// stored chunk, and writes the completion line only after reading every chunk successfully.
func writeRecording(ctx context.Context, db querier, w io.Writer, flush func(), s Session) error {
	rows, err := db.Query(ctx, `SELECT data FROM terminal_recording_chunks WHERE session_id = $1 ORDER BY seq`, s.ID)
	if err != nil {
		return fmt.Errorf("read recording: %w", err)
	}
	defer rows.Close()

	duration := int64(0)
	if s.EndedAt != nil {
		duration = s.EndedAt.Sub(s.StartedAt).Milliseconds()
	}
	encoder := json.NewEncoder(w)
	if err := encoder.Encode(map[string]any{
		"version": 2, "cols": s.Cols, "rows": s.Rows, "started_at": s.StartedAt.Format(time.RFC3339), "duration_ms": duration,
	}); err != nil {
		return err
	}
	flush()
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return fmt.Errorf("read recording: %w", err)
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		flush()
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read recording: %w", err)
	}
	return encoder.Encode(map[string]string{"type": "complete"})
}
