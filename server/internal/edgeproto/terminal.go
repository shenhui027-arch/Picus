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
// that.
//
// Windows. An approval is a time window, not one shell: within it its requester opens and closes as
// many terminals as they like, all as the same user. Every term.open (and file.open, see file.go)
// names its window (Window, chosen by the server: the approval's id) and says how long the window
// still lasts (RemainingSeconds). The Edge keeps its own clock per window id, in memory, for as long
// as the id stays in its table (a tunnel that reconnects does not reset it): the first open of a
// window sets the deadline to now + min(RemainingSeconds, TermMaxWindow); every later open may only
// bring it closer, never push it out. Ids are the server's: a window that is over and idle may be
// dropped, and an id the Edge does not know starts afresh. The Edge cannot verify the approval, so
// this does not hold back a compromised server that changes ids; the owner's scope (the switches,
// the user, the size limits, TermMaxWindow per id) is the Edge's hard boundary. At the deadline the Edge kills every shell and transfer of the
// window ("window_expired") and refuses new ones. A window holds at most TermMaxPerWindow shells,
// an Edge at most TermMaxSessions in all and TermMaxWindows windows it keeps track of.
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
	TermMaxChunk     = 16 << 10
	TermWindow       = 256 << 10
	TermInputQueue   = 256
	TermMaxSessions  = 8 // shells on one Edge, all windows together
	TermMaxPerWindow = 6 // shells of one window at once
	TermMaxWindows   = 32
	TermMaxWindow    = 8 * time.Hour
	TermOpenTimeout  = 10 * time.Second
	// Bounds of a window size; anything outside is clamped by the Edge.
	TermMinCols, TermMaxCols = 20, 500
	TermMinRows, TermMaxRows = 5, 200
)

// Reasons in TermClose.Reason. The first group is how a running shell ended, the second why the
// Edge refused to start one.
const (
	TermReasonExit          = "exit"           // the shell exited; ExitCode is set
	TermReasonClosed        = "closed"         // the server asked for it
	TermReasonWindowExpired = "window_expired" // the Edge's own clock for the window ran out
	TermReasonInputOverflow = "input_overflow" // input arrived faster than the shell read it
	TermReasonProtocol      = "protocol"       // a frame broke the rules above
	TermReasonTunnelLost    = "tunnel_lost"    // never on the wire: what the Edge logs

	TermReasonDisabled     = "terminal_disabled"
	TermReasonUnsupported  = "unsupported_platform"
	TermReasonTooMany      = "too_many_sessions" // the Edge's total, or the windows it keeps track of
	TermReasonWindowFull   = "window_full"       // TermMaxPerWindow shells of this window run already
	TermReasonBadRequest   = "invalid_request"
	TermReasonSpawnFailed  = "spawn_failed"
	TermReasonScopeChanged = "scope_changed"
)

// TerminalScope is what the machine's owner allows: reported in HostFacts, enforced by the Edge.
type TerminalScope struct {
	Enabled bool   `json:"enabled"`
	User    string `json:"user"`  // the system user every shell runs as
	Shell   string `json:"shell"` // absolute path of the shell
	// Unavailable is a human-readable reason an enabled terminal cannot open on this machine now;
	// an empty string means it is available.
	Unavailable string `json:"unavailable,omitempty"`
	// Privileged: the user is root, or in a group that amounts to root on the host (docker, lxd,
	// disk, gid 0 ...). The owner had to say --terminal-allow-root for the Edge to start this way.
	Privileged bool `json:"privileged,omitempty"`
	// Upload and Download are separate switches of the owner (--terminal-allow-upload,
	// --terminal-allow-download), both off by default: a terminal does not imply file transfer.
	// Browsing directories needs either. The two limits are the Edge's own, in bytes.
	Upload         bool  `json:"upload,omitempty"`
	Download       bool  `json:"download,omitempty"`
	MaxFileBytes   int64 `json:"max_file_bytes,omitempty"`   // one file
	MaxWindowBytes int64 `json:"max_window_bytes,omitempty"` // all transfers of one window, both directions
	// Edge 认识 PathRaw，非 UTF-8 的路径可以用。
	RawPaths bool `json:"raw_paths,omitempty"`
}

type TermOpen struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
	// Window and RemainingSeconds: see "Windows" above. Both are required.
	Window           string `json:"window"`
	RemainingSeconds int    `json:"remaining_seconds"`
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
