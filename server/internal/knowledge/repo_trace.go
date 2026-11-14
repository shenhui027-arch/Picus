package knowledge

import (
	"context"
	"net/http"
	"time"

	"picus/internal/auth"
	"picus/internal/gitfetch"
)

// Version tracing: starting at the version in use, walk release intervals one after another,
// backward to find where a problem came in, or forward to find where it was fixed, and list in each
// interval the commits that match what is being looked for. One call looks at up to N intervals
// (the site's TraceIntervals, default 5) and returns a cursor to go on from; the model decides
// whether a commit is the cause, the route only fetches and filters.
//
// Hard limits hold for a whole trace, across all its calls: 40 intervals, 64 MB fetched, 10 minutes
// spent, or the start of the release line (x.y.0) going back. Reaching one ends the trace: there is
// no cursor to go on from, whatever the caller asks.
//
// The state of a trace lives in its cursor, not in a table: sealed with the server's credential box
// (purpose traceCursorPurpose), so neither the model nor a user can read or change it, and bound
// to the source (id and a hash of its URL), to the user who started it and to an expiry. It never
// holds a token. A cursor that does not open, has expired, belongs to another user, or names a
// source that was deleted or moved to another URL is refused with its own reason. A trace started
// by an unattended investigation (investigatorUser) may be continued by anyone who can read the
// source.

const (
	traceCursorPurpose = "knowledge.trace.cursor"
	traceCursorTTL     = 24 * time.Hour
	traceMaxIntervals  = 40
	traceMaxBytes      = 64 << 20
	traceMaxDuration   = 10 * time.Minute
	traceHitsPerStep   = 10 // matching commits listed per interval, newest first
	traceDiffsPerStep  = 5  // diffs fetched per interval to look for a symbol
	investigatorUser   = "picus-investigator"
)

// traceState is what a cursor carries.
type traceState struct {
	Repo      int64     `json:"r"`
	URLHash   string    `json:"u"` // hex sha256 of the source's URL when the trace started
	User      string    `json:"w"`
	Expires   time.Time `json:"e"`
	Direction string    `json:"d"` // "back" or "forward"
	Path      string    `json:"p,omitempty"`
	Keyword   string    `json:"k,omitempty"`
	Symbol    string    `json:"s,omitempty"`
	// Done is how many intervals of the plan (tracePlan) were looked at; the next call starts there.
	Done    int           `json:"n"`
	Bytes   int64         `json:"b"`
	Elapsed time.Duration `json:"t"`
}

// traceStep is one release interval: the commits of To that From does not have.
type traceStep struct {
	From, To string // tag names; To may be the line branch (unreleased fixes) going forward
	Line     string
}

// tracePlan lays out the intervals of a trace from the version in use, in the order they are looked
// at. back: the release line's intervals downward from the version in use, ending with the one that
// ends at x.y.0 (from the newest release of the line before). forward: the line's later releases
// upward, then the line branch after its newest release when there is one, then each newer line's
// releases upward from its x.y.0 (from the newest release of the line before it). Releases only;
// pre-releases when the version in use is one. A version in use that is not a semantic version
// gives an empty plan (the caller says to trace between two named references instead).
func tracePlan(direction, inUse string, tags, branches []string) []traceStep { panic("TODO") }

// TraceHit is a commit of an interval that matches the trace.
type TraceHit struct {
	Hash    string    `json:"hash"`
	Title   string    `json:"title"`
	Author  string    `json:"author"`
	Time    time.Time `json:"time"`
	Matched []string  `json:"matched"`         // "keyword", "path", "symbol"
	Files   []string  `json:"files,omitempty"` // the changed files under the path, at most 10
	// Refs are the PR and issue numbers the message names (#1234), to match a fix with its
	// backports on other lines: the same number in a commit of another line.
	Refs []string `json:"refs,omitempty"`
}

// TraceInterval is what one interval held.
type TraceInterval struct {
	From      string     `json:"from"`
	To        string     `json:"to"`
	Line      string     `json:"line"`
	Commits   int        `json:"commits"`
	Linear    bool       `json:"linear"`
	Truncated bool       `json:"truncated"`
	Hits      []TraceHit `json:"hits"`
	MoreHits  int        `json:"more_hits"` // matching commits beyond traceHitsPerStep
}

// TraceResult answers one call.
type TraceResult struct {
	Direction string          `json:"direction"`
	InUse     string          `json:"in_use"`
	Intervals []TraceInterval `json:"intervals"`
	// Looked is how many intervals the whole trace has looked at, Planned how many it could; Bytes
	// and Elapsed are the whole trace's.
	Looked  int           `json:"looked"`
	Planned int           `json:"planned"`
	Bytes   int64         `json:"bytes"`
	Elapsed time.Duration `json:"elapsed_ms"`
	// Stop says why this call stopped: "batch" (N intervals looked at; Cursor goes on), "end" (the
	// plan is done), "line_start" (back at x.y.0), "limit_intervals", "limit_bytes", "limit_time".
	Stop   string `json:"stop"`
	Cursor string `json:"cursor,omitempty"`
}

// traceRoutes: GET /api/v1/knowledge/repos/{id}/trace?direction=&path=&keyword=&symbol=&cursor=.
// With a cursor, direction and the filters come from it (others given are ignored). At least one
// of path, keyword, symbol is required to start.
func (m *Module) traceVersions(w http.ResponseWriter, r *http.Request, user auth.User) { panic("TODO") }

// runTrace looks at the plan's intervals from state.Done on, up to the batch size, within the hard
// limits, and returns what it found with the updated state. A commit matches when the message
// contains every keyword word (case-insensitive), when it changed a file under path (a prefix or
// the file itself; this fetches the interval's trees), or when its diff adds or removes a line
// containing symbol (looked for in at most traceDiffsPerStep commits per interval that matched by
// path, or, without a path, by naming the symbol in the message).
func (m *Module) runTrace(ctx context.Context, row repoRow, src gitfetch.Source, state traceState, batch int) (TraceResult, traceState, error) {
	panic("TODO")
}

// sealCursor and openCursor turn a state into a cursor and back, checking expiry, user and source.
func (m *Module) sealCursor(state traceState) (string, error) { panic("TODO") }

func (m *Module) openCursor(ctx context.Context, cursor string, id int64, user auth.User) (traceState, repoRow, error) {
	panic("TODO")
}
