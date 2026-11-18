package edgeproto

import "time"

// Restart records: every time a systemd service, a container or a bare process on this machine went
// down and came back, the Edge keeps a record. Without journal access, unit properties can only
// reveal the last run between polls, with counters counting missed restarts on systemd 235+.
// The Edge watches on its own (the journal or unit properties, the container runtime's event stream,
// its listening processes) and keeps the records in memory under a sequence number; the server pulls them:
//
//	restarts.list   RestartsListParams -> RestartsList
//
// The sequence starts again at 1 whenever the Edge process starts, under a new Epoch. The server
// keeps (Epoch, last Seq) per device and sends them back; a different Epoch in the answer means
// "start from the beginning". Records are idempotent on the server (object + down time / up time),
// so asking twice for the same range is harmless. The server marks restarts unobservable when the
// negotiated link lacks the feature or the Edge answers with CodeUnimplemented.
const MethodRestartsList = "restarts.list"

const (
	// MaxRestartBuffer is how many records the Edge keeps; older ones are dropped and the answer
	// says Lost.
	MaxRestartBuffer = 2000
	// MaxRestartsPerCall is how many records one answer carries; More says there are others.
	MaxRestartsPerCall = 500
	// MaxRestartGaps is how many unobservable stretches the Edge remembers, newest kept.
	MaxRestartGaps = 100
)

// Restart forms: how the thing that restarted runs.
const (
	FormSystemd   = "systemd"   // a systemd service unit
	FormContainer = "container" // a container of the runtime the owner let the Edge read
	FormProcess   = "process"   // a listening process no service manager or container runtime owns
)

// What brought the object back (or, for a manual one, took it down).
const (
	TriggerAuto    = "auto"    // the service manager or the restart policy
	TriggerManual  = "manual"  // a person or a tool: systemctl stop/restart, docker stop/restart
	TriggerUnknown = "unknown" // cannot be told apart
)

// Reasons it went down, normalized from systemd's Result= and the runtimes' exit details.
const (
	ReasonExitCode   = "exit-code"       // exited with a non-zero status
	ReasonSignal     = "signal"          // killed by a signal
	ReasonCoreDump   = "core-dump"       // killed by a signal and dumped core
	ReasonOOMKill    = "oom-kill"        // killed by the OOM killer
	ReasonWatchdog   = "watchdog"        // the service manager's watchdog timed out
	ReasonTimeout    = "timeout"         // a start or stop operation timed out
	ReasonStartLimit = "start-limit-hit" // restarted too often: the service manager gave up
	ReasonSuccess    = "success"         // exited cleanly (status 0)
	ReasonStopped    = "stopped"         // stopped on request (manual)
	ReasonUnknown    = "unknown"
)

// Where a record came from.
const (
	RestartPassive  = "passive"  // watched live: the journal, unit properties, the runtime's event stream
	RestartHook     = "hook"     // written by the picus restart hook the owner installed into the unit
	RestartBackfill = "backfill" // read back after the Edge was not running: journal entries, properties, runtime events
)

// How exact the times of a record are.
const (
	PrecisionExact = "exact" // both times as the service manager or the runtime recorded them
	// PrecisionDownBound: DownAt is only the moment the Edge noticed (an upper bound); UpAt is exact.
	PrecisionDownBound = "down_upper_bound"
	// PrecisionCountOnly: a counter or start time changed; DownAt is unknown, UpAt is the current run's start.
	PrecisionCountOnly = "count_only"
)

// Observer reason codes: why a form cannot be observed on this machine. The server also uses
// list_truncated when a pod list reaches its limit.
const (
	ObserverNotApplicable   = "not_applicable"     // nothing of this form here (no systemd, container collection off)
	ObserverJournalDenied   = "journal_denied"     // the Edge's user may not read the system journal (not in systemd-journal)
	ObserverJournalMissing  = "journal_missing"    // no journalctl on this machine
	ObserverStreamFailed    = "stream_failed"      // the event source broke and is being retried; Detail says how
	ObserverEventsMissing   = "events_unsupported" // the runtime has no event stream (CRI): only counter changes are seen
	ObserverRuntimeNotFound = "runtime_not_found"
	ObserverUnsupportedOS   = "unsupported_os"
	ObserverReadFailed      = "read_failed" // listening processes could not be listed
)

type RestartsListParams struct {
	Epoch string   `json:"epoch"`           // of the last answer; "" the first time
	After uint64   `json:"after"`           // the last Seq received under Epoch
	Check []string `json:"check,omitempty"` // tracked object keys to check for deletion
}

type RestartsList struct {
	Epoch string `json:"epoch"`
	// Records are in Seq order, the ones after the asked Seq (all of them when Epoch differs).
	Records []RestartRecord `json:"records"`
	More    bool            `json:"more"` // more records follow the last one; ask again
	// Lost is set when records the server had not received yet were dropped from the full buffer.
	Lost bool `json:"lost"`
	// Through is the time before which every record is already buffered. Taking this page and all
	// following pages catches the server up to Through, even while an observer is replaying history.
	Through time.Time `json:"through"`
	// FormThrough is the per-form replay watermark; Pending supplies object-specific holds.
	FormThrough map[string]time.Time `json:"form_through,omitempty"`
	// Observers says, per form, whether this Edge can observe it right now.
	Observers []RestartObserver `json:"observers"`
	// Gaps are the stretches of this epoch, and of the Edge's downtime before it, in which a form
	// could not be observed. The whole list every time, newest MaxRestartGaps.
	Gaps []RestartGap `json:"gaps"`
	// Removed includes the newest MaxRestartGaps tracked deletions plus confirmations for Check.
	Removed []RestartRemoved `json:"removed"`
	// RemovalChecked means systemd deletions include a check of the unit search paths.
	RemovalChecked bool `json:"removal_checked,omitempty"`
	// Pending are objects currently down and still waiting to come back. The whole list every time.
	Pending []RestartPending `json:"pending"`
	// Running are tracked objects positively observed running after their form's latest gap.
	Running []RestartRunning `json:"running,omitempty"`
	// SelfObjects identifies the Edge's own systemd units even when there are no new records.
	SelfObjects []string `json:"self_objects,omitempty"`
}

// RestartPending is an object whose restart has not completed yet.
type RestartPending struct {
	Form   string `json:"form"`
	Object string `json:"object"`
}

// RestartRunning is the last positive observation of a running object.
type RestartRunning struct {
	Form   string    `json:"form"`
	Object string    `json:"object"`
	At     time.Time `json:"at"`
	Since  time.Time `json:"since"`
}

// RestartRemoved is an object the runtime confirmed no longer exists.
type RestartRemoved struct {
	Form   string    `json:"form"`
	Object string    `json:"object"`
	At     time.Time `json:"at"`
}

// RestartRecord is one down-and-up of one object. A time the Edge does not know is nil.
type RestartRecord struct {
	Seq  uint64 `json:"seq"`
	Form string `json:"form"`
	// Object identifies it on this machine and is stable across restarts: the unit name
	// ("nginx.service"), the container's full id, or for a process "proc:" plus a digest of its
	// executable, command line and listening addresses (the command line itself never leaves the machine).
	Object string `json:"object"`
	// Name is for people: the unit, the container's name, the process name.
	Name string `json:"name"`
	// Image and Runtime describe a container; empty otherwise.
	Image   string `json:"image,omitempty"`
	Runtime string `json:"runtime,omitempty"`
	// Ports are the TCP ports the object listens on, when known: how the server finds the
	// middleware node of a systemd unit or a process.
	Ports []uint16 `json:"ports,omitempty"`

	DownAt   *time.Time `json:"down_at"`
	UpAt     *time.Time `json:"up_at"`            // nil when it did not come back (GaveUp)
	ExitCode *int       `json:"exit_code"`        // the main process's exit status, when it exited
	Signal   string     `json:"signal,omitempty"` // "KILL", "SEGV", ... when it was killed
	Reason   string     `json:"reason"`           // a Reason* constant
	Trigger  string     `json:"trigger"`          // a Trigger* constant
	// Restarts is the service manager's or runtime's own restart counter after this restart
	// (NRestarts, RestartCount); nil when it has none (systemd before 235).
	Restarts *int `json:"restarts"`
	// Missed counts restarts between the previous record and this one that left no detail (a
	// counter jumped by more than one).
	Missed int `json:"missed,omitempty"`
	// GaveUp: the service manager stopped restarting it (start limit hit).
	GaveUp bool `json:"gave_up,omitempty"`
	// Self identifies the Edge's own systemd unit. Device connection state already represents its
	// downtime, so this record is kept without opening an incident or starting an investigation.
	Self      bool   `json:"self,omitempty"`
	Source    string `json:"source"`    // RestartPassive, RestartHook, RestartBackfill
	Precision string `json:"precision"` // Precision*
}

// RestartObserver is whether one form can be observed on this machine.
type RestartObserver struct {
	Form       string `json:"form"`
	Observable bool   `json:"observable"`
	Reason     string `json:"reason,omitempty"` // Observer* code when not observable
	Detail     string `json:"detail,omitempty"`
	Mode       string `json:"mode,omitempty"` // "journal" or "properties" for systemd
	// Hooks: the picus restart hook is installed (systemd only).
	Hooks bool `json:"hooks,omitempty"`
}

// RestartGap is a stretch in which one form could not be observed.
type RestartGap struct {
	Form   string    `json:"form"`
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Reason string    `json:"reason"` // edge_down, journal_rotated, stream_failed, buffer_lost; pull_failed on the server
}
