package edgeproto

import "time"

// # Terminal streams
//
// A terminal is the only way the platform runs arbitrary commands on a machine, so it is off unless
// the machine's owner starts the Edge with --allow-terminal and names the system user the shell
// runs as (--terminal-user). The Edge reports that in HostFacts.Terminal and enforces it on its
// own: whatever the server sends, an Edge without the switch answers term.close "terminal_disabled",
// and the user and shell are never taken from the server.
//
// A terminal is not a request: it does not take one of the Edge's request slots, so inspections,
// actions and topology calls keep working while one is open. It is a stream of frames that share
// the tunnel, all carrying the stream's id in Envelope.ID (chosen by the server, unique within one
// tunnel):
//
//	server -> Edge   term.open     TermOpen     start a shell on a new pty
//	Edge -> server   term.opened   TermOpened   the shell runs
//	server -> Edge   term.data     TermData     keystrokes
//	Edge -> server   term.data     TermData     what the pty printed
//	server -> Edge   term.ack      TermAck      output bytes the server has taken (flow control)
//	server -> Edge   term.resize   TermResize   the window changed size
//	either way       term.close    TermClose    the stream is over; nothing follows it
//
// Limits. A term.data frame carries at most TermMaxChunk bytes. The Edge keeps at most TermWindow
// bytes of output unacknowledged: once that much is on its way it stops reading the pty until a
// term.ack arrives, which blocks the program writing to the terminal rather than the tunnel.
// The Edge queues at most TermInputQueue input frames and closes the stream ("input_overflow") past
// that. An Edge runs at most TermMaxSessions terminals at once and ends each after MaxSeconds, never
// more than TermMaxDuration.
//
// A terminal dies with its tunnel: when the tunnel drops, the Edge kills the shell and everything
// in its session. There is no reattaching to a running shell.
//
// An Edge too old to know these frames ignores them, so the server gives up after TermOpenTimeout.
const (
	TypeTermOpen   = "term.open"
	TypeTermOpened = "term.opened"
	TypeTermData   = "term.data"
	TypeTermAck    = "term.ack"
	TypeTermResize = "term.resize"
	TypeTermClose  = "term.close"
)

const (
	TermMaxChunk    = 16 << 10
	TermWindow      = 256 << 10
	TermInputQueue  = 256
	TermMaxSessions = 2
	TermMaxDuration = 2 * time.Hour
	TermOpenTimeout = 10 * time.Second
	// Bounds of a window size; anything outside is clamped by the Edge.
	TermMinCols, TermMaxCols = 20, 500
	TermMinRows, TermMaxRows = 5, 200
)

// Reasons in TermClose.Reason. The first group is how a running shell ended, the second why the
// Edge refused to start one.
const (
	TermReasonExit          = "exit"           // the shell exited; ExitCode is set
	TermReasonClosed        = "closed"         // the server asked for it
	TermReasonMaxDuration   = "max_duration"   // the Edge's own clock ran out
	TermReasonInputOverflow = "input_overflow" // input arrived faster than the shell read it
	TermReasonProtocol      = "protocol"       // a frame broke the rules above
	TermReasonTunnelLost    = "tunnel_lost"    // never on the wire: what the Edge logs

	TermReasonDisabled     = "terminal_disabled"
	TermReasonUnsupported  = "unsupported_platform"
	TermReasonTooMany      = "too_many_sessions"
	TermReasonBadRequest   = "invalid_request"
	TermReasonSpawnFailed  = "spawn_failed"
	TermReasonScopeChanged = "scope_changed"
)

// TerminalScope is what the machine's owner allows: reported in HostFacts, enforced by the Edge.
type TerminalScope struct {
	Enabled bool   `json:"enabled"`
	User    string `json:"user"`  // the system user every shell runs as
	Shell   string `json:"shell"` // absolute path of the shell
	// Privileged: the user is root, or in a group that amounts to root on the host (docker, lxd,
	// disk, gid 0 ...). The owner had to say --terminal-allow-root for the Edge to start this way.
	Privileged bool `json:"privileged,omitempty"`
}

type TermOpen struct {
	Cols       int `json:"cols"`
	Rows       int `json:"rows"`
	MaxSeconds int `json:"max_seconds"` // the Edge ends the shell after this long
	// User and Shell are what the approver saw. The Edge never uses them to start anything: it
	// compares them with its own configuration and refuses ("scope_changed") when they differ, so
	// a machine reconfigured between the approval and the opening needs a new approval.
	User  string `json:"user"`
	Shell string `json:"shell"`
}

type TermOpened struct {
	User  string `json:"user"`
	Shell string `json:"shell"`
}

// TermData carries raw terminal bytes (base64 in JSON), at most TermMaxChunk of them.
type TermData struct {
	Data []byte `json:"data"`
}

type TermAck struct {
	Bytes int `json:"bytes"`
}

type TermResize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

type TermClose struct {
	Reason   string `json:"reason"`
	ExitCode *int   `json:"exit_code,omitempty"`
}
