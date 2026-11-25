package changes

import (
	"bytes"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/redact"
	"picus/internal/textutil"
)

// Shell integration protocol.
//
// The Edge starts a bash shell of a linked window with a hook (rcfile) that prints OSC sequences
// around each command, the way terminal shell integrations do (OSC 133 / VS Code's OSC 633):
//
//	ESC ] 6973 ; <nonce> ; C ; <base64 command line> BEL      command about to run
//	ESC ] 6973 ; <nonce> ; D ; <exit code> ; <base64 cwd> BEL command finished
//
// 6973 is Picus's private OSC number; xterm.js ignores unknown OSC, so the live terminal and the
// replay are unchanged. <nonce> is generated per session by the platform and sent to the Edge in
// TermOpen.CaptureNonce; sequences with another nonce (a file printed with cat) are ignored.
// The parser runs on the platform over the term.data the session already receives; the Edge
// sends no new message types.

// Parser extracts shell-integration events from a session's output stream. Sequences may be split
// across chunks; the parser keeps at most MaxPending bytes of an unfinished sequence.
type Parser struct {
	nonce   string
	pending []byte
	seq     int
	open    *Event // a command reported as started, not yet finished
	hooked  bool   // at least one valid sequence was seen
}

// MaxPending bounds the buffered tail of an unfinished OSC sequence.
const MaxPending = 16 << 10

// NewParser returns a parser for one session.
func NewParser(nonce string) *Parser { return &Parser{nonce: nonce} }

// Feed consumes one chunk of output received at at and returns the events it completed
// (commands with their end, in order). Command and cwd are masked with redact.String and clipped
// to MaxCommandRunes / MaxCwdRunes before they are returned. Malformed sequences are skipped.
func (p *Parser) Feed(chunk []byte, at time.Time) []Event {
	if p.nonce == "" || p.seq > MaxEventsPerSession {
		return nil
	}
	prefix := "\x1b]6973;" + p.nonce + ";"
	var events []Event
	decode := func(encoded string, limit int) (string, bool) {
		data, err := base64.StdEncoding.Strict().DecodeString(encoded)
		if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return "", false
		}
		masked, _ := redact.String(string(data))
		return textutil.CutRunes(masked, limit), true
	}
	for _, b := range chunk {
		switch n := len(p.pending); {
		case b == '\x1b':
			p.pending = append(p.pending[:0], b)
		case n == 0:
		case n < len(prefix):
			if b != prefix[n] {
				p.pending = p.pending[:0]
			} else {
				p.pending = append(p.pending, b)
			}
		case n == MaxPending-1 && b != '\a':
			p.pending = p.pending[:0]
		case b != '\a':
			p.pending = append(p.pending, b)
		default:
			kind, value, ok := strings.Cut(string(p.pending[len(prefix):]), ";")
			p.pending = p.pending[:0]
			if !ok {
				continue
			}
			switch kind {
			case "C":
				if command, ok := decode(value, MaxCommandRunes); ok && command != "" {
					p.hooked = true
					p.open = &Event{Kind: KindCommand, StartedAt: at, Command: command}
				}
			case "D":
				status, rawCwd, ok := strings.Cut(value, ";")
				code, err := strconv.ParseUint(status, 10, 8)
				if !ok || err != nil {
					continue
				}
				cwd, ok := decode(rawCwd, MaxCwdRunes)
				if !ok {
					continue
				}
				p.hooked = true
				if p.open != nil {
					exit, end := int(code), at
					p.seq++
					p.open.Seq, p.open.EndedAt, p.open.ExitCode, p.open.Cwd = p.seq, &end, &exit, cwd
					events = append(events, *p.open)
					p.open = nil
					if p.seq > MaxEventsPerSession {
						return events
					}
				}
			}
		}
	}
	return events
}

// Close ends the session: an open command becomes an event with GapDisconnected; a session that
// reported nothing at all yields one GapHookUnavailable event. Returns those events.
func (p *Parser) Close(at time.Time) []Event {
	p.pending = nil
	if p.open != nil {
		event := *p.open
		p.open = nil
		p.seq++
		event.Seq, event.Kind, event.Gap = p.seq, KindGap, GapDisconnected
		return []Event{event}
	}
	if !p.hooked {
		p.hooked = true
		p.seq++
		return []Event{{Seq: p.seq, Kind: KindGap, Gap: GapHookUnavailable, StartedAt: at}}
	}
	return nil
}
