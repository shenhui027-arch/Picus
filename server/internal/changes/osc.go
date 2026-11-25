package changes

import "time"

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
	return nil // TODO(codex)
}

// Close ends the session: an open command becomes an event with GapDisconnected; a session that
// reported nothing at all yields one GapHookUnavailable event. Returns those events.
func (p *Parser) Close(at time.Time) []Event {
	return nil // TODO(codex)
}
