package knowledge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
	"picus/internal/textutil"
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
	traceHitsPerStep   = 10 // matching commits listed per interval, newest first
	traceDiffsPerStep  = 5  // diffs fetched per interval to look for a symbol
	traceMessageScan   = 8 << 10
	traceRefsMax       = 20
	traceTitleRunes    = 300
	investigatorUser   = "picus-investigator"
)

// The hard limits of a whole trace; variables for the tests to lower.
var (
	traceMaxIntervals       = 40
	traceMaxBytes     int64 = 64 << 20
	traceMaxDuration        = 10 * time.Minute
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
	// Version is the version in use the trace started from, and Last the To of the last interval
	// looked at: the next call finds its place in the plan by Last, and refuses to go on when the
	// version in use changed or that interval is no longer in the plan (its tags moved). Done
	// counts the intervals looked at, for the limit.
	// NeedsAnswer: the cursor came back at the end of a batch, and going on needs the person's answer
	// to a question that carried it (see checkAnswer). UntilFound: the person chose to go on until
	// the cause is found; the cursors after that need no answer, within the hard limits.
	// Left: intervals still due of a batch a call ended early (its tool's time was running out); the
	// cursor of such a call goes on without a new answer, for those intervals only.
	NeedsAnswer bool          `json:"a,omitempty"`
	UntilFound  bool          `json:"f,omitempty"`
	Left        int           `json:"i,omitempty"`
	Version     string        `json:"v"`
	Last        string        `json:"l,omitempty"`
	Seen        string        `json:"h,omitempty"`
	Done        int           `json:"n"`
	Bytes       int64         `json:"b"`
	Elapsed     time.Duration `json:"t"`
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
func tracePlan(direction, inUse string, tags, branches []string) []traceStep {
	plan := []traceStep{}
	use := parseSemver(inUse)
	if !use.ok {
		return plan
	}
	releases := []string{}
	for _, tag := range tags {
		v := parseSemver(tag)
		if v.ok && (v.pre == "" || use.pre != "") {
			releases = append(releases, tag)
		}
	}
	sortTags(releases)
	beforeLine := func(version semver) string {
		for _, tag := range releases {
			v := parseSemver(tag)
			if v.major < version.major || v.major == version.major && v.minor < version.minor {
				return tag
			}
		}
		return ""
	}
	versions := mapVersions(inUse, releases, branches)
	if direction == "back" {
		to := inUse
		for _, from := range versions.Previous {
			v := parseSemver(to)
			if v.patch == 0 && v.pre == "" {
				break
			}
			plan = append(plan, traceStep{From: from, To: to, Line: use.line()})
			to = from
		}
		return append(plan, traceStep{From: beforeLine(use), To: to, Line: use.line()})
	}
	from := inUse
	for _, to := range versions.Next {
		plan = append(plan, traceStep{From: from, To: to, Line: use.line()})
		from = to
	}
	if versions.LineBranch != "" {
		plan = append(plan, traceStep{From: from, To: versions.LineBranch, Line: use.line()})
	}
	for _, line := range versions.NewerLines {
		from = beforeLine(parseSemver(line.Latest))
		for i := len(releases) - 1; i >= 0; i-- {
			to := releases[i]
			if parseSemver(to).line() == line.Line {
				plan = append(plan, traceStep{From: from, To: to, Line: line.Line})
				from = to
			}
		}
	}
	return plan
}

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
	Refs        []string `json:"refs,omitempty"`
	RefsOmitted bool     `json:"refs_omitted,omitempty"`
}

// TraceInterval is what one interval held.
type TraceInterval struct {
	From             string     `json:"from"`
	To               string     `json:"to"`
	Line             string     `json:"line"`
	Commits          int        `json:"commits"`
	Linear           bool       `json:"linear"`
	Truncated        bool       `json:"truncated"`
	Hits             []TraceHit `json:"hits"`
	MoreHits         int        `json:"more_hits"`           // matching commits beyond traceHitsPerStep
	ToBranch         bool       `json:"to_branch,omitempty"` // To is the line branch, not a tag
	SymbolCandidates int        `json:"symbol_candidates,omitempty"`
	SymbolChecked    int        `json:"symbol_checked,omitempty"`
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
	// Stop says why this call stopped: "batch" (N intervals looked at; Cursor goes on, on the person's
	// answer), "pause" (the caller's time was running out before the batch was done; Cursor goes on
	// with the rest of it, no answer needed), "end" (the
	// plan is done), "line_start" (back at x.y.0), "limit_intervals", "limit_bytes", "limit_time".
	Stop   string `json:"stop"`
	Cursor string `json:"cursor,omitempty"`
	// CursorExpires is when Cursor stops being accepted.
	CursorExpires *time.Time `json:"cursor_expires_at,omitempty"`
	// UntilFound: the person chose to go on until the cause is found. Ask, at a batch's end when
	// going on needs an answer: the options of the question to ask, ids fixed (more, until_found,
	// stop), labels to put in the conversation's language.
	UntilFound bool          `json:"until_found"`
	Ask        []traceOption `json:"ask,omitempty"`
}

type traceOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// QuestionLookup finds the person's answer to a question asked with ask_user: the option chosen on
// the question that carried cursor, in the conversation of the reply run belongs to, owned by
// user; "" when there is none. It is the assistant module.
type QuestionLookup interface {
	AnsweredOption(ctx context.Context, user auth.User, runID int64, cursor string) (string, error)
}

// UseQuestions lets a trace go on only on the person's answer.
func (m *Module) UseQuestions(q QuestionLookup) { m.questions = q }

// checkAnswer decides whether a cursor that needs an answer may go on. The model's word for what was
// chosen is not taken (an answer block can be forged in any text it reads): within an agent run, the
// question that carried exactly this cursor must have been answered by its owner in that run's
// conversation. Everything else has no answer and stops: a run with no conversation (an
// investigation, IM), a workflow step or a plain request, which carry no run at all.
func (m *Module) checkAnswer(ctx context.Context, user auth.User, cursor string, state *traceState) error {
	runID, inRun := agent.RunID(ctx)
	option := ""
	if inRun && m.questions != nil {
		var err error
		if option, err = m.questions.AnsweredOption(ctx, user, runID, cursor); err != nil {
			return err
		}
	}
	switch option {
	case "more":
	case "until_found":
		state.UntilFound = true
	case "stop":
		return userErrorCode("knowledge.trace_stopped", "用户选择了停止追溯")
	default:
		return userErrorCode("knowledge.trace_needs_answer", "继续追溯要用户确认：在控制台对话里用 ask_user 带上这个游标询问（选项 more / until_found / stop）。没有 ask_user 的场景（自动调查、IM、工作流）到此停止：已追溯 %d 个版本区间，未继续。", state.Done)
	}
	state.NeedsAnswer = false
	return nil
}

// MarshalJSON presents the whole trace's elapsed time in milliseconds.
func (r TraceResult) MarshalJSON() ([]byte, error) {
	type result TraceResult
	return json.Marshal(struct {
		result
		ElapsedMs int64 `json:"elapsed_ms"`
	}{result: result(r), ElapsedMs: r.Elapsed.Milliseconds()})
}

// traceRoutes: GET /api/v1/knowledge/repos/{id}/trace?direction=&path=&keyword=&symbol=&cursor=.
// With a cursor, direction and the filters come from it (others given are ignored). At least one
// of path, keyword, symbol is required to start.
func (m *Module) traceVersions(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	cursor := query.Get("cursor")
	var state traceState
	if cursor != "" {
		var err error
		state, _, err = m.openCursor(r.Context(), cursor, id, user)
		if err == nil && state.NeedsAnswer {
			err = m.checkAnswer(r.Context(), user, cursor, &state)
		}
		if err != nil {
			m.writeHistoryError(w, r, err)
			return
		}
	} else {
		state.Direction = query.Get("direction")
		if state.Direction != "back" && state.Direction != "forward" {
			m.writeHistoryError(w, r, userErrorCode("knowledge.trace_direction_invalid", "direction 须为 back 或 forward"))
			return
		}
		paths, err := normalizeRepoRules([]string{query.Get("path")}, false)
		if err != nil {
			m.writeHistoryError(w, r, err)
			return
		}
		if len(paths) > 0 {
			state.Path = paths[0]
		}
		for _, field := range []struct {
			name string
			into *string
		}{{"keyword", &state.Keyword}, {"symbol", &state.Symbol}} {
			value := query.Get(field.name)
			if utf8.RuneCountInString(value) > 200 || hasControl(value) {
				m.writeHistoryError(w, r, userErrorCode("knowledge.trace_filter_invalid", "%s 最多 200 个字，且不能含控制字符", field.name))
				return
			}
			*field.into = strings.TrimSpace(value)
		}
		if state.Path == "" && state.Keyword == "" && state.Symbol == "" {
			m.writeHistoryError(w, r, userErrorCode("knowledge.trace_filter_required", "开始追溯须至少填写 path、keyword、symbol 中的一项"))
			return
		}
	}
	row, src, err := m.historySource(r.Context(), id)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	if err := m.ensureHistory(r.Context(), row, src, false); err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	if cursor == "" {
		state.Repo, state.URLHash = id, traceURLHash(row.URL)
		state.User, state.Expires = user.Username, m.now().Add(traceCursorTTL)
	}
	// The rest of a batch that was paused, or a whole one.
	batch := m.traceIntervals
	if state.Left > 0 {
		batch = state.Left
	}
	out, state, err := m.runTrace(r.Context(), row, src, state, batch)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	out.UntilFound = state.UntilFound
	state.Left = 0
	if out.Stop == "pause" {
		state.Left = batch - len(out.Intervals)
		if out.Cursor, err = m.sealCursor(state); err != nil {
			m.writeHistoryError(w, r, err)
			return
		}
		out.CursorExpires = &state.Expires
	}
	if out.Stop == "batch" {
		state.NeedsAnswer = !state.UntilFound
		if state.NeedsAnswer {
			out.Ask = []traceOption{
				{ID: "more", Label: fmt.Sprintf("再追溯 %d 个版本", m.traceIntervals)},
				{ID: "until_found", Label: "一直追溯到找到原因"},
				{ID: "stop", Label: "停止"},
			}
		}
		if out.Cursor, err = m.sealCursor(state); err != nil {
			m.writeHistoryError(w, r, err)
			return
		}
		out.CursorExpires = &state.Expires
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

// runTrace looks at the plan's intervals from state.Done on, up to the batch size, within the hard
// limits, and returns what it found with the updated state. A commit matches when the message
// contains every keyword word (case-insensitive), when it changed a file under path (a prefix or
// the file itself; this fetches the interval's trees), or when its diff adds or removes a line
// containing symbol (looked for in at most traceDiffsPerStep commits per interval that matched by
// path, or, without a path, by naming the symbol in the message).
func (m *Module) runTrace(ctx context.Context, row repoRow, src gitfetch.Source, state traceState, batch int) (TraceResult, traceState, error) {
	started, elapsed := time.Now(), state.Elapsed
	if !parseSemver(row.Version).ok {
		return TraceResult{}, state, userErrorCode("knowledge.trace_version_required", "追溯需要来源设置语义化的在用版本")
	}
	refs, _, err := m.history.Refs(ctx, src)
	if err != nil {
		return TraceResult{}, state, err
	}
	tags, branches := historyRefNames(refs)
	if state.Version == "" {
		state.Version = row.Version
	} else if state.Version != row.Version {
		return TraceResult{}, state, userErrorCode("knowledge.trace_version_changed", "追溯开始后在用版本改了，请重新开始追溯")
	}
	plan := tracePlan(state.Direction, row.Version, tags, branches)
	pos := 0
	if state.Last != "" {
		pos = slices.IndexFunc(plan, func(step traceStep) bool { return step.To == state.Last }) + 1
		if pos == 0 || traceSeen(refs, state.Version, plan[:pos]) != state.Seen {
			return TraceResult{}, state, userErrorCode("knowledge.trace_plan_changed", "追溯开始后版本或分支所指的提交变了，请重新开始追溯")
		}
	}
	out := TraceResult{Direction: state.Direction, InUse: row.Version, Intervals: []TraceInterval{}, Planned: len(plan)}
	words := strings.Fields(strings.ToLower(state.Keyword))
	rules := newRepoRules(row.Repo)
	include := func(p string) bool {
		return (rules.match(p) || rules.notes(p)) && !matchesAny(historySecrets, p)
	}
	budgetReached := func() bool {
		return state.Bytes >= traceMaxBytes || elapsed+time.Since(started) >= traceMaxDuration
	}
	for {
		state.Elapsed = elapsed + time.Since(started)
		switch {
		case pos >= len(plan):
			out.Stop = "end"
			if state.Direction == "back" && len(plan) > 0 {
				last := parseSemver(plan[len(plan)-1].To)
				if last.patch == 0 && last.pre == "" {
					out.Stop = "line_start"
				}
			}
		case state.Done >= traceMaxIntervals:
			out.Stop = "limit_intervals"
		case state.Bytes >= traceMaxBytes:
			out.Stop = "limit_bytes"
		case state.Elapsed >= traceMaxDuration:
			out.Stop = "limit_time"
		case len(out.Intervals) >= batch:
			out.Stop = "batch"
		case len(out.Intervals) > 0 && deadlineNear(ctx):
			// The caller (a tool call has 30 to 45 seconds) would give up before another interval is
			// read and lose this call's intervals with its cursor: stop here and hand them over.
			out.Stop = "pause"
		}
		if out.Stop != "" {
			break
		}
		step := plan[pos]
		fromRef, toRef := "", "refs/tags/"+step.To
		if step.From != "" {
			fromRef = "refs/tags/" + step.From
		}
		if !parseSemver(step.To).ok {
			toRef = "refs/heads/" + step.To
		}
		interval, err := m.history.Interval(ctx, src, fromRef, toRef)
		state.Bytes += interval.Bytes
		if err != nil {
			return TraceResult{}, state, err
		}
		item := TraceInterval{
			From: step.From, To: step.To, Line: step.Line, Commits: len(interval.Commits),
			Linear: interval.Linear, Truncated: interval.Truncated, Hits: []TraceHit{}, ToBranch: !parseSemver(step.To).ok,
		}
		var changes map[string][]gitfetch.Change
		if state.Path != "" {
			if budgetReached() {
				item.Truncated = true
			} else {
				hashes := make([]string, len(interval.Commits))
				for i, c := range interval.Commits {
					hashes[i] = c.Hash
				}
				var n int64
				changes, n, err = m.history.Changes(ctx, src, hashes)
				state.Bytes += n
				if err != nil {
					return TraceResult{}, state, err
				}
			}
		}
		for _, c := range interval.Commits {
			matched := []string{}
			message, keywordMatch := strings.ToLower(c.Message), len(words) > 0
			for _, word := range words {
				if !strings.Contains(message, word) {
					keywordMatch = false
					break
				}
			}
			if keywordMatch {
				matched = append(matched, "keyword")
			}
			files := []string{}
			if state.Path != "" {
				for _, change := range changes[c.Hash] {
					p := change.Path
					if !tracePathMatch(p, state.Path) {
						p = change.From
					}
					if tracePathMatch(p, state.Path) {
						files = append(files, p)
					}
				}
				if len(files) > 0 {
					matched = append(matched, "path")
				}
			}
			symbolCandidate := state.Symbol != "" && (len(files) > 0 || state.Path == "" && strings.Contains(c.Message, state.Symbol))
			if symbolCandidate {
				item.SymbolCandidates++
			}
			if symbolCandidate && item.SymbolChecked < traceDiffsPerStep {
				if budgetReached() {
					item.Truncated = true
				} else {
					diff, err := m.history.Diff(ctx, src, c.Hash, include)
					state.Bytes += diff.Bytes
					if err != nil {
						return TraceResult{}, state, err
					}
					item.SymbolChecked++
					item.Truncated = item.Truncated || diff.Truncated
					for _, file := range diff.Files {
						if tracePatchMatch(file.Patch, state.Symbol) {
							matched = append(matched, "symbol")
							break
						}
					}
				}
			}
			if len(matched) == 0 {
				continue
			}
			title, _, _ := strings.Cut(c.Message, "\n")
			hit := TraceHit{
				Hash: c.Hash, Title: textutil.CutRunes(strings.TrimSuffix(title, "\r"), traceTitleRunes), Author: c.Author, Time: c.When,
				Matched: matched, Files: files[:min(10, len(files))],
			}
			hit.Refs, hit.RefsOmitted = traceMessageRefs(c.Message)
			item.Hits = append(item.Hits, hit)
		}
		item.Hits, item.MoreHits = rankHits(item.Hits)
		pos++
		state.Done++
		state.Last = step.To
		out.Intervals = append(out.Intervals, item)
	}
	if out.Stop == "batch" || out.Stop == "pause" {
		state.Seen = traceSeen(refs, state.Version, plan[:pos])
	}
	out.Looked, out.Bytes, out.Elapsed = state.Done, state.Bytes, state.Elapsed
	return out, state, nil
}

func traceMessageRefs(message string) ([]string, bool) {
	omitted := len(message) > traceMessageScan
	message = message[:min(len(message), traceMessageScan)]
	seen := map[string]bool{}
	var refs []string
	for _, ref := range traceRefs.FindAllString(message, -1) {
		if seen[ref] {
			continue
		}
		if len(refs) == traceRefsMax {
			omitted = true
			break
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs, omitted
}

// traceSeen binds the already-read plan to the commits advertised by this call.
func traceSeen(refs []gitfetch.Ref, version string, steps []traceStep) string {
	commits := make(map[string]string, len(refs))
	for _, ref := range refs {
		commits[ref.Name] = ref.Commit
	}
	h := sha256.New()
	write := func(name string) {
		if name != "" {
			fmt.Fprintf(h, "%s=%s\n", name, commits[name])
		}
	}
	write("refs/tags/" + version)
	for _, step := range steps {
		if step.From != "" {
			write("refs/tags/" + step.From)
		}
		prefix := "refs/tags/"
		if !parseSemver(step.To).ok {
			prefix = "refs/heads/"
		}
		write(prefix + step.To)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// traceDeadlineMargin is the time an interval may need: with less left before the caller's deadline,
// a batch pauses rather than start another.
const traceDeadlineMargin = 15 * time.Second

func deadlineNear(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ok && time.Until(deadline) < traceDeadlineMargin
}

// TraceQuestion is the confirmation asked about a cursor that needs an answer, worded here and not by
// the model: what was traced so far and the three choices. ok is false when cursor is not a trace
// cursor at all. params carries the same for the console to word it in its language.
func (m *Module) TraceQuestion(ctx context.Context, user auth.User, cursor string) (text string, options [][2]string, params map[string]any, ok bool, err error) {
	sealed, decodeErr := base64.RawURLEncoding.DecodeString(cursor)
	if decodeErr != nil || m.box == nil {
		return "", nil, nil, false, nil
	}
	plaintext, openErr := m.box.Open(traceCursorPurpose, sealed)
	if openErr != nil {
		return "", nil, nil, false, nil
	}
	var state traceState
	if json.Unmarshal(plaintext, &state) != nil {
		return "", nil, nil, false, nil
	}
	if _, _, err := m.openCursor(ctx, cursor, state.Repo, user); err != nil {
		return "", nil, nil, true, err
	}
	if !state.NeedsAnswer {
		return "", nil, nil, true, userErrorCode("knowledge.trace_no_question", "这个游标不需要用户确认，直接带它继续追溯")
	}
	direction := "更早"
	if state.Direction == "forward" {
		direction = "更新"
	}
	text = fmt.Sprintf("从在用版本 %s 向%s的版本已追溯 %d 个版本区间（到 %s），还没有继续。要继续追溯吗？", state.Version, direction, state.Done, state.Last)
	options = [][2]string{
		{"more", fmt.Sprintf("再追溯 %d 个版本", m.traceIntervals)},
		{"until_found", "一直追溯到找到原因"},
		{"stop", "停止"},
	}
	params = map[string]any{"direction": state.Direction, "version": state.Version, "last": state.Last, "done": state.Done, "n": m.traceIntervals}
	return text, options, params, true, nil
}

// sealCursor and openCursor turn a state into a cursor and back, checking expiry, user and source.
func (m *Module) sealCursor(state traceState) (string, error) {
	plaintext, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	sealed, err := m.box.Seal(traceCursorPurpose, plaintext)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (m *Module) openCursor(ctx context.Context, cursor string, id int64, user auth.User) (traceState, repoRow, error) {
	invalid := userErrorCode("knowledge.trace_cursor_invalid", "追溯游标无效")
	sealed, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return traceState{}, repoRow{}, invalid
	}
	plaintext, err := m.box.Open(traceCursorPurpose, sealed)
	if err != nil {
		return traceState{}, repoRow{}, invalid
	}
	var state traceState
	if err := json.Unmarshal(plaintext, &state); err != nil || state.Repo != id {
		return traceState{}, repoRow{}, invalid
	}
	if !m.now().Before(state.Expires) {
		return traceState{}, repoRow{}, userErrorCode("knowledge.trace_cursor_expired", "追溯游标已过期，请重新开始追溯")
	}
	row, err := m.store.repo(ctx, id)
	if errors.Is(err, errRepoNotFound) {
		return traceState{}, repoRow{}, userErrorCode("knowledge.trace_source_gone", "追溯的来源已删除")
	}
	if err != nil {
		return traceState{}, repoRow{}, err
	}
	if traceURLHash(row.URL) != state.URLHash {
		return traceState{}, repoRow{}, userErrorCode("knowledge.trace_source_moved", "追溯的来源已改地址，请重新开始追溯")
	}
	if state.User != user.Username && state.User != investigatorUser {
		return traceState{}, repoRow{}, userErrorCode("knowledge.trace_cursor_foreign", "这个追溯是别人发起的，不能继续")
	}
	return state, row, nil
}

func traceURLHash(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])
}

func tracePathMatch(file, prefix string) bool {
	return file == prefix || strings.HasPrefix(file, prefix+"/")
}

func tracePatchMatch(patch, symbol string) bool {
	inHunk := false
	for line := range strings.SplitSeq(patch, "\n") {
		if strings.HasPrefix(line, "@@ ") {
			inHunk = true
		} else if inHunk && len(line) > 0 && (line[0] == '+' || line[0] == '-') && strings.Contains(line[1:], symbol) {
			return true
		}
	}
	return false
}

// rankHits keeps the traceHitsPerStep hits listed for an interval and counts the rest: those matching
// more of what was asked (keyword, path, symbol) first, then the newest, so that a fix that also
// names the keyword is not cut by the order alone. The tool says how to narrow an interval with more.
func rankHits(hits []TraceHit) ([]TraceHit, int) {
	slices.SortStableFunc(hits, func(a, b TraceHit) int {
		return cmp.Or(cmp.Compare(len(b.Matched), len(a.Matched)), b.Time.Compare(a.Time))
	})
	if len(hits) <= traceHitsPerStep {
		return hits, 0
	}
	return hits[:traceHitsPerStep], len(hits) - traceHitsPerStep
}

var traceRefs = regexp.MustCompile(`#[0-9]+`)
