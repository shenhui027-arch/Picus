package changeskill

import (
	"time"

	"picus/internal/changes"
)

// Candidate kinds.
const (
	CandidateCheck  = "check"  // an observation kept as a precheck, version evidence or verification
	CandidateWrite  = "write"  // a write kept on the main path
	CandidateManual = "manual" // kept for a person: identity switch, editor, unknown, masked, compound
)

// Why a candidate is kept or needs review (CandidateStep.Reasons).
const (
	ReasonEvidence     = "evidence"      // the observation proves a version, health or config (CommandRule.Evidence)
	ReasonPrecheck     = "precheck"      // the last observation on the host before a write
	ReasonPostcheck    = "postcheck"     // the first observation on the host after a write
	ReasonFailureCause = "failure-cause" // an observation right after a failed write
	ReasonRetried      = "retried"       // a write that succeeded after failed attempts (they are side evidence)
	ReasonRollback     = "rollback"      // a write that undoes an earlier one (same mapping, versions swapped)
	ReasonCompound     = "compound"      // pipes, &&, ;, redirections or command substitution with a write or unknown part
	ReasonMasked       = "masked"        // the command contains redact.Placeholder
	ReasonIdentity     = "identity"      // su, ssh, docker exec, an interactive client
	ReasonEdit         = "edit"          // an interactive editor: intent only through a config diff
	ReasonUnknown      = "unknown"       // no rule matched
	ReasonNoExitCode   = "no-exit-code"  // a write without an exit code (disconnected, background)
	ReasonUnmapped     = "unmapped"      // a write no ActionMapping takes
)

// Why an event is folded out of the candidates (FoldedEvent.Reason).
const (
	FoldBrowse  = "browse"  // ClassBrowse
	FoldCwd     = "cwd"     // ClassCwd: its directory became a later step's Cwd
	FoldObserve = "observe" // an observation that proves nothing for the skill
	FoldRepeat  = "repeat"  // the same read-only observation again, adjacent, same host, dir and args
)

// Why an event is side evidence (SideEvidence.Reason).
const (
	SideFailedAttempt = "failed-attempt" // a failed write later retried successfully
	SideTempFile      = "temp-file"      // a write whose targets are all under Entry.TempPaths
	SideExploration   = "exploration"    // a failed observation or a write on a path abandoned later
)

// DenoiseInput is one change's timeline as Denoise reads it.
type DenoiseInput struct {
	// Events in timeline order (changes.Detail.Events), commands and gaps.
	Events []changes.Event
	// SessionStarts give the replay offset of each event (changes.Snapshot.SessionStarts).
	SessionStarts map[int64]time.Time
	// Component selects the entry whose rules are tried before the common ones.
	Component string
}

// DenoiseResult is the evidence map of a draft: every event of the input lands in exactly one of
// Steps (as Ref, or among Repeats), Folded, Side or Gaps, so the review page can show each
// command record once and what became of it.
type DenoiseResult struct {
	Steps  []CandidateStep `json:"steps"`
	Folded []FoldedEvent   `json:"folded"`
	Side   []SideEvidence  `json:"side"`
	Gaps   []GapEvidence   `json:"gaps"`
}

// CandidateStep is a command kept for the proposal, in timeline order.
type CandidateStep struct {
	Index      int    `json:"index"` // 1-based, timeline order; the model refers to steps by Ref.EventID
	Kind       string `json:"kind"`  // Candidate* constant
	Class      string `json:"class"` // Class* constant
	Program    string `json:"program,omitempty"`
	Subcommand string `json:"subcommand,omitempty"`
	// Evidence is what a check proves (Evidence* constant), "" for writes.
	Evidence string `json:"evidence,omitempty"`
	// Mapping is the ActionMapping.Name the rules matched for a write, "" when none did; Action
	// is its action id. A suggestion for the model and the reviewer only.
	Mapping string `json:"mapping,omitempty"`
	Action  string `json:"action,omitempty"`
	// Cwd is the working directory (the event's, or the last cd folded before it).
	Cwd      string      `json:"cwd,omitempty"`
	Command  string      `json:"command"` // as stored: masked and clipped
	ExitCode *int        `json:"exit_code,omitempty"`
	Ref      EvidenceRef `json:"ref"`
	// Repeats are the identical observations folded into this one (FoldRepeat), oldest first.
	Repeats     []EvidenceRef `json:"repeats,omitempty"`
	Reasons     []string      `json:"reasons"`
	NeedsReview bool          `json:"needs_review"`
}

// FoldedEvent is a command left out of the candidates; the timeline still shows it.
type FoldedEvent struct {
	Ref     EvidenceRef `json:"ref"`
	Command string      `json:"command"`
	Reason  string      `json:"reason"` // Fold* constant
}

// SideEvidence is a command moved off the main path but kept as evidence.
type SideEvidence struct {
	Ref      EvidenceRef `json:"ref"`
	Command  string      `json:"command"`
	ExitCode *int        `json:"exit_code,omitempty"`
	Reason   string      `json:"reason"` // Side* constant
	// RetriedBy is the CandidateStep.Index of the successful retry of a failed attempt.
	RetriedBy int `json:"retried_by,omitempty"`
}

// GapEvidence is a capture gap of the change (changes.Gap* reasons), carried into provenance.
type GapEvidence struct {
	Ref EvidenceRef `json:"ref"`
	Gap string      `json:"gap"`
}

// Classification is what the rules say about one command line.
type Classification struct {
	Class      string
	Program    string // base name after wrappers
	Subcommand string // the matched subcommand, "" when none
	Args       []string
	Evidence   string
	Compound   bool     // more than one segment, a redirection or command substitution
	Masked     bool     // contains redact.Placeholder
	Paths      []string // absolute path arguments (for TempPaths and CommandMatch.ConfigRoot)
}

// Classify applies the rules to one command line: component rules first, then the common ones.
//
//   - Tokenize like a POSIX shell without expansion: single and double quotes, backslash escapes.
//     Unquoted "|", "||", "&&", ";", "&" split segments; ">", ">>", "<", "2>" and "$(" / "`" mark
//     the line Compound. Each segment is classified on its own; a line whose segments are all
//     browse/observe and that has no output redirection (">", ">>", "tee") is ClassObserve (or
//     ClassBrowse when every segment is). Any write segment makes it ClassWrite, any identity or
//     edit segment that class, any unknown segment or command substitution ClassUnknown.
//   - Strip Entry.Wrappers (sudo and its options: -u <user>, -E, -H, ...; "env A=B"). "sudo -i",
//     "sudo -s", "sudo su", "sudo bash" are ClassIdentity.
//   - The program is the base name of the first word ("/usr/sbin/nginx" -> "nginx").
//   - CommandRule: WriteArgs present -> ClassWrite. Subcommands: skip options (and the values of
//     OptionsWithValue), take the word at SubcommandAt among the rest; try two words first
//     ("CONFIG SET"), CaseInsensitive compares with strings.EqualFold. Subcommand is the matched
//     word(s) as written in the line, joined by one space; "" when no subcommand matched. No subcommand and
//     InteractiveWithoutArgs -> ClassIdentity. Otherwise Class (ClassUnknown when empty).
//   - Evidence: Evidence[subcommand], else Evidence["*"], only for ClassObserve.
//   - Masked: strings.Contains(line, redact.Placeholder).
//   - Paths: absolute path arguments after the program (not URLs), and redirection targets, in
//     order, cleaned; nil when none. Program, Subcommand and Args are those of the first segment.
//
// Never panics on any input; an empty line is ClassBrowse.
func Classify(line string, rules *Rules, component string) Classification {
	// TODO(codex): implement as documented above.
	return Classification{}
}

// MatchAction returns the first ActionMapping of the component entry that takes a classified
// write (programs, subcommands, args, classes, config root paths), or false.
func MatchAction(c Classification, entry Entry) (ActionMapping, bool) {
	// TODO(codex): CommandMatch semantics (rules.go). ConfigRoot: every path in c.Paths is under
	// one of the root's Paths (path.Clean, prefix by whole segments), and there is at least one.
	return ActionMapping{}, false
}

// Denoise turns a change's timeline into the evidence map. Pure: no database, no model.
//
// Per event, in timeline order (per device the order is started_at, session, seq):
//  1. Gap events -> Gaps.
//  2. Classify. ClassBrowse -> Folded(FoldBrowse). ClassCwd -> Folded(FoldCwd) and remember the
//     target (resolved against the previous cwd) as the device's cwd for later steps whose own Cwd
//     is empty. Relative path arguments are resolved against the cwd before MatchAction and the
//     TempPaths check.
//  3. A write (ClassWrite, or a compound line with an output redirection) whose Paths are all
//     under Entry.TempPaths -> Side(SideTempFile). It does not count as a write below.
//  4. ClassIdentity, ClassEdit, ClassUnknown, Masked, or Compound with a non-read part ->
//     CandidateManual with the reason(s) (ReasonIdentity, ReasonEdit, ReasonUnknown, ReasonMasked,
//     ReasonCompound), NeedsReview. An edit under a config root still gets the apply-config
//     Mapping as a suggestion. Manual steps do not count as writes below.
//  5. ClassWrite -> CandidateWrite with MatchAction's Mapping/Action (else ReasonUnmapped,
//     NeedsReview). Without exit code -> ReasonNoExitCode, NeedsReview.
//  6. Failed retries: a write with a non-zero exit code followed, on the same device, by a write of
//     the same program, subcommand and mapping that succeeds before any other write -> the failed
//     one(s) go to Side(SideFailedAttempt, RetriedBy) and the success gets ReasonRetried. A failed
//     write never retried stays a CandidateWrite (the change may have failed there).
//  7. Repeats, before 8: an observation identical to the previous kept or folded observation of
//     the same device (same cwd, same command text) with no write in between is folded into it
//     (FoldRepeat; appended to the kept step's Repeats when the first one was kept). Writes,
//     retries, rollbacks, cross-device steps and manual steps are never merged.
//  8. ClassObserve: kept as CandidateCheck when it has Evidence (ReasonEvidence), is the last
//     observation on the device before a write (ReasonPrecheck), the first after a write
//     (ReasonPostcheck), or the first after a failed write (ReasonFailureCause); Reasons in that
//     order. A failed observation that is none of these -> Side(SideExploration). Otherwise
//     Folded(FoldObserve).
//
// Every EvidenceRef carries the event's ids, StartedAt and OffsetMs = StartedAt - session start
// (0 when the session start is unknown, never negative). Steps get Index 1..n in order. Every
// input event appears exactly once in the result (TestDenoiseCoversEveryEvent).
func Denoise(in DenoiseInput, rules *Rules) DenoiseResult {
	// TODO(codex): implement as documented above.
	return DenoiseResult{}
}

// ref builds the EvidenceRef of an event.
func ref(e changes.Event, starts map[int64]time.Time) EvidenceRef {
	// TODO(codex): OffsetMs = e.StartedAt.Sub(start).Milliseconds(), clamped at 0.
	return EvidenceRef{}
}
