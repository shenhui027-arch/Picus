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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/redact"
)

const (
	flushBytes = 64 << 10 // a chunk is stored once this much is waiting
	// maxPendingBytes bounds how much output is buffered waiting for a line break or PEM end.
	maxPendingBytes = 32 << 10
	// pendingOverlapBytes keeps a rolling tail on very long newline-free output so secrets
	// straddling a forced split are reassembled before redaction.
	pendingOverlapBytes = 512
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

	buf       []byte
	pending   []byte
	pendingAt int64
	seq       int
	bytes     int64 // raw output bytes so far, not the encoded size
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
// which case nothing is added. Output is buffered by logical line (and multi-line PEM blocks) so
// secrets split across PTY reads or wrapped in ANSI escape sequences are redacted before storage.
func (r *recorder) output(p []byte) bool {
	if r == nil {
		return true
	}
	if r.bytes+int64(len(p)) > r.max {
		return false
	}
	r.bytes += int64(len(p))
	if len(p) == 0 {
		return true
	}
	if len(r.pending) == 0 {
		r.pendingAt = r.offset()
	}
	r.pending = append(r.pending, p...)
	r.commitReady()
	return true
}

func (r *recorder) commitReady() {
	if len(r.pending) == 0 {
		return
	}
	if hasUnclosedPrivateKey(r.pending) && len(r.pending) < maxPendingBytes {
		return
	}
	if idx := bytes.LastIndexByte(r.pending, '\n'); idx >= 0 {
		r.emitOutput(r.pendingAt, r.pending[:idx+1])
		rem := copy(r.pending, r.pending[idx+1:])
		r.pending = r.pending[:rem]
		if rem > 0 {
			r.pendingAt = r.offset()
		}
		return
	}
	if len(r.pending) < maxPendingBytes {
		return
	}
	cut := safeSplitOffset(r.pending, len(r.pending)-pendingOverlapBytes)
	if cut <= 0 {
		return
	}
	r.emitOutput(r.pendingAt, r.pending[:cut])
	rem := copy(r.pending, r.pending[cut:])
	r.pending = r.pending[:rem]
	if rem > 0 {
		r.pendingAt = r.offset()
	}
}

func (r *recorder) commitAll() {
	if len(r.pending) == 0 {
		return
	}
	r.emitOutput(r.pendingAt, r.pending)
	r.pending = r.pending[:0]
}

func (r *recorder) emitOutput(offset int64, raw []byte) {
	redacted := redactTerminal(string(raw))
	r.buf = append(r.buf, '[')
	r.buf = strconv.AppendInt(r.buf, offset, 10)
	r.buf = append(r.buf, `,"o","`...)
	r.buf = base64.StdEncoding.AppendEncode(r.buf, []byte(redacted))
	r.buf = append(r.buf, '"', ']', '\n')
}

func (r *recorder) full() bool { return r != nil && len(r.buf)+len(r.pending) >= flushBytes }

// size is the raw output kept so far.
func (r *recorder) size() int64 {
	if r == nil {
		return 0
	}
	return r.bytes
}

// flush stores what is waiting. On failure the buffer is kept; the caller ends the session.
func (r *recorder) flush(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.commitAll()
	if len(r.buf) == 0 {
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

func hasUnclosedPrivateKey(raw []byte) bool {
	plain, _ := stripANSI(string(raw))
	lower := strings.ToLower(plain)
	begin := strings.LastIndex(lower, "-----begin")
	if begin < 0 {
		return false
	}
	tail := lower[begin:]
	headerEnd := strings.Index(tail[len("-----begin"):], "-----")
	if headerEnd < 0 {
		return true
	}
	if !strings.Contains(tail[:len("-----begin")+headerEnd], "private key") {
		return false
	}
	return !strings.Contains(tail[len("-----begin")+headerEnd+5:], "-----end")
}

// safeSplitOffset picks a byte index <= limit that does not cut inside a UTF-8 sequence or an
// ANSI escape, preferring a whitespace or delimiter boundary.
func safeSplitOffset(b []byte, limit int) int {
	if limit <= 0 || limit >= len(b) {
		return max(limit, 0)
	}
	// Avoid splitting inside an ANSI escape sequence.
	if esc := bytes.LastIndexByte(b[:limit], '\x1b'); esc >= 0 {
		if end := ansiSeqEnd(string(b), esc); end > limit {
			limit = esc
		}
	}
	// Step back to a UTF-8 rune start.
	for limit > 0 && !utf8.RuneStart(b[limit]) {
		limit--
	}
	floor := max(limit-256, 0)
	for i := limit; i > floor; i-- {
		switch b[i-1] {
		case ' ', '\t', '\r', ';', ',':
			return i
		}
	}
	return limit
}

// ansiSeqEnd returns the exclusive end offset of an ANSI escape starting at s[i] == '\x1b'.
// If s[i:] is an incomplete escape sequence at the end of s, it returns len(s).
func ansiSeqEnd(s string, i int) int {
	n := len(s)
	if i+1 >= n {
		return n
	}
	switch s[i+1] {
	case '[': // CSI: ESC [ params intermediates final (@-~)
		j := i + 2
		for j < n && s[j] >= 0x30 && s[j] <= 0x3f {
			j++
		}
		for j < n && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		if j < n && s[j] >= 0x40 && s[j] <= 0x7e {
			return j + 1
		}
		return n
	case ']': // OSC: ESC ] ... (BEL or ST)
		for j := i + 2; j < n; j++ {
			if s[j] == '\x07' {
				return j + 1
			}
			if s[j] == '\x1b' && j+1 < n && s[j+1] == '\\' {
				return j + 2
			}
		}
		return n
	default:
		if s[i+1] >= 0x40 && s[i+1] <= 0x5f {
			return i + 2
		}
		return i + 2
	}
}

// stripANSI strips ANSI escape sequences and returns the plain text along with a map from each
// plain byte index to its byte offset in raw.
func stripANSI(raw string) (string, []int) {
	if strings.IndexByte(raw, '\x1b') < 0 {
		return raw, nil
	}
	var out strings.Builder
	out.Grow(len(raw))
	pos := make([]int, 0, len(raw))
	for i := 0; i < len(raw); {
		if raw[i] == '\x1b' {
			i = ansiSeqEnd(raw, i)
			continue
		}
		out.WriteByte(raw[i])
		pos = append(pos, i)
		i++
	}
	return out.String(), pos
}

// redactTerminal redacts secrets in terminal output even when wrapped or split by ANSI escape
// sequences, while preserving surrounding ANSI styling for non-secret text.
func redactTerminal(raw string) string {
	if strings.IndexByte(raw, '\x1b') < 0 {
		redacted, _ := redact.String(raw)
		return redacted
	}
	plain, pos := stripANSI(raw)
	redactedPlain, n := redact.String(plain)
	if n == 0 {
		return raw
	}
	masked := redact.Source(redact.WithSource(context.Background()), plain)
	if len(masked) != len(plain) {
		return redactedPlain
	}
	var out strings.Builder
	out.Grow(len(raw))
	lastRaw := 0
	for i := 0; i < len(plain); {
		if masked[i] == plain[i] {
			i++
			continue
		}
		start := i
		for i < len(plain) && (masked[i] != plain[i] || (plain[i] == '*' && masked[i] == '*' && i+1 < len(plain) && masked[i+1] != plain[i+1])) {
			i++
		}
		rawFrom := pos[start]
		rawTo := pos[i-1] + 1
		if rawFrom >= lastRaw {
			out.WriteString(raw[lastRaw:rawFrom])
			out.WriteString(redact.Placeholder)
			lastRaw = rawTo
		}
	}
	out.WriteString(raw[lastRaw:])
	result := out.String()
	// Failsafe: if any secret still survives after stripping ANSI, return the stripped redaction.
	checkPlain, _ := stripANSI(result)
	if _, rem := redact.String(checkPlain); rem > 0 {
		return redactedPlain
	}
	return result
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
