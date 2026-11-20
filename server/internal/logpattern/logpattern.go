// Package logpattern turns log lines into templates and compares two time windows of them.
//
// It is pure: no I/O, no clock. The caller (telemetry) decides which lines to fetch; this package
// masks the variable parts of each line, groups lines that differ only in those parts, counts each
// group per window, and ranks the groups by how much they changed against the baseline.
//
// The method follows the published idea of Drain (bucket by token count, merge by similarity)
// with the rules the evaluation in docs/设计/排障算法.md calls for:
//   - similarity counts constant words only, and lines of different levels never merge;
//   - variable words are masked, while status classes and short codes remain evidence;
//   - the bucket does not depend on the first word when that word is a variable;
//   - JSON lines contribute their message and error fields, logfmt lines lose their time, level
//     and trace keys;
//   - Chinese text, which has no spaces, is cut by character class and then into fixed pieces;
//   - only the first line of a multi-line entry makes the template; the sample keeps all of it;
//   - a (service, level) whose lines nearly all differ falls back to recurring signatures.
package logpattern

import (
	"regexp"
	"strings"
	"time"
)

// SuspectPattern keeps level-less problem text available to both Go and Loki filters.
const SuspectPattern = `(?i)error|fail|exception|panic|fatal|warn|refused|timed out|timeout|denied|unavailable|unable to|cannot|失败|错误|异常|超时|拒绝|无法|不可用|告警|警告|HTTP/\d(\.\d)?" 5\d\d|status(_code)?["=: ]+5\d\d|exit(ed)?( with)? (code|status) [1-9]`

var suspectPattern = regexp.MustCompile(SuspectPattern)

// Suspect reports whether raw matches SuspectPattern.
func Suspect(raw string) bool { return suspectPattern.MatchString(raw) }

// Windows of a comparison. They index Template.Count and friends.
const (
	Baseline = 0
	Fault    = 1
)

// Levels as this package names them. NormalizeLevel maps what stores call them onto these.
const (
	LevelFatal   = "fatal"
	LevelError   = "error"
	LevelWarn    = "warn"
	LevelInfo    = "info"
	LevelDebug   = "debug"
	LevelTrace   = "trace"
	LevelUnknown = "unknown"
)

// Limits of the miner.
const (
	// MaxTokens is how many tokens of a line take part in its template; the rest is ignored.
	MaxTokens = 48
	// MaxLineTokens bounds how far LineShape and TailShapes read past MaxTokens.
	MaxLineTokens = 512
	// SimilarityThreshold is the share of constant words a line must have in common with a
	// template of its bucket to join it.
	SimilarityThreshold = 0.6
	// A (service, level) is not mergeable when, after UnmergeableMinLines of its lines, it has
	// more templates than UnmergeableShare of its lines, or more than MaxTemplatesPerStream at all.
	UnmergeableMinLines   = 200
	UnmergeableShare      = 0.5
	MaxTemplatesPerStream = 300
	// MaxSamples is how many raw lines a template keeps per window: the first seen, the latest,
	// and one in between.
	MaxSamples = 3
	MaxSingles = 5
	// HanPiece is the length in characters of the pieces a run of Chinese characters is cut into.
	HanPiece = 2
)

// Token is one piece of a parsed line or of a template.
type Token struct {
	Text string // the text; "<*>" for a wildcard
	Wild bool   // a variable position
	Glue bool   // no space between this token and the one before it, when displayed
}

// Wildcard is the text of a wildcard token.
const Wildcard = "<*>"

// Entry is one log line handed to the miner.
type Entry struct {
	NS      int64  // timestamp, Unix nanoseconds
	Raw     string // the line as stored, all its physical lines included
	Level   string // the level the store reports; "" when it reports none
	Service string
	Window  int // Baseline or Fault
	// Weight is how many lines of the window this one stands for: 1 for a line fetched in full,
	// more for a line of a sample. 0 is taken as 1.
	Weight float64
}

// Sample is a raw line kept as proof of a template.
type Sample struct {
	NS  int64
	Raw string
}

// Template is a group of lines that differ only in their variable parts.
type Template struct {
	Tokens  []Token
	Level   string // one of the Level constants
	Service string
	Suspect bool // the level is unknown but the first line seen matched SuspectPattern
	// Count is the weighted number of lines per window; Seen the lines actually handed in;
	// Estimated says the count of that window includes a weight other than 1.
	Count     [2]float64
	Seen      [2]int
	Estimated [2]bool
	// FirstNS and LastNS bound the lines seen in the fault window, or in the baseline when the
	// fault window has none. 0 when no line was seen.
	FirstNS, LastNS int64
	// Samples are raw lines of the fault window (of the baseline when the fault window has none),
	// oldest first, at most MaxSamples.
	Samples []Sample
}

// ID is the stable handle of the template: "T-" and the first 6 hex digits of the SHA-256 of
// service, level and Display(Tokens) joined by NUL bytes. The same template has the same ID in
// every call.
func (t *Template) ID() string { return templateID(t) }

// Text is Display(t.Tokens).
func (t *Template) Text() string { return Display(t.Tokens) }

// SevereLike includes level-less problem text so missing metadata cannot hide a cause.
func (t *Template) SevereLike() bool { return Severe(t.Level) || t.Suspect }

// Anchor is a piece of text that every line of the template holds and few other lines do, fit for
// a Loki line filter (|= "…"): the longest run of neighbouring constant tokens, displayed, that
//   - is at least 6 bytes long and holds a letter or a Chinese character,
//   - holds no double quote, backquote, backslash or line break,
//   - occurs verbatim in every sample of the template.
//
// "" when there is none.
func (t *Template) Anchor() string { return templateAnchor(t) }

// Unmerged counts the lines of a given-up stream that still have no recurring template.
type Unmerged struct {
	Service string
	Level   string
	Count   [2]float64
	Sample  Sample // one raw line of the fault window, or of the baseline when it has none
	// Singles are raw lines of the fault window that occurred once and whose signature never
	// occurred in the baseline: in a stream that cannot be merged, a severe line seen once is
	// often the cause. Only for streams of warn level and above, or of unknown level for lines
	// that read like a problem; at most MaxSingles, lines that match SuspectPattern first, then
	// the earliest.
	Singles []Sample
}

// Miner groups entries into templates.
type Miner struct{ state minerState }

// NewMiner returns an empty miner.
func NewMiner() *Miner { return newMiner() }

// Add puts one entry into its template and returns it, or nil when the (service, level) of the
// entry is still a singleton or only counted in a given-up stream (see Unmerged).
func (m *Miner) Add(e Entry) *Template { return m.add(e) }

// Templates returns every template in first-seen order; a promotion enters at promotion time.
func (m *Miner) Templates() []*Template { return m.templates() }

// Unmerged returns the (service, level) pairs that were given up, in the order that happened.
func (m *Miner) Unmerged() []Unmerged { return m.unmerged() }

// Kinds of change of a template against the baseline.
const (
	ChangeNew    = "new"    // in the fault window, not in the baseline
	ChangeSurge  = "surge"  // much more of it than the other templates of its class grew
	ChangeGone   = "gone"   // steady in the baseline, absent from the fault window
	ChangeSteady = "steady" // nothing worth a line
)

// ChangeUnseen cannot claim novelty because the baseline of its class was not fully read.
const ChangeUnseen = "unseen"

// ChangeUnread cannot claim absence because the fault window of its class was not fully read.
const ChangeUnread = "unread"

// Ranked is a template with its verdict.
type Ranked struct {
	*Template
	Change string
	// Quiet marks a new template of a service that wrote nothing in the baseline and at most
	// quietServiceLines lines in the fault window (see compare.go).
	Quiet bool
	// RateRatio is lines per second in the fault window over lines per second in the baseline;
	// 0 when either is zero.
	RateRatio float64
	// Score orders the templates; it is not a probability.
	Score float64
}

// RankOptions tells RankWith what it cannot know from the templates.
type RankOptions struct {
	// BaselineUnread prevents claiming novelty when a class was sampled or not fully read:
	// index 0 is not SevereLike, index 1 is SevereLike.
	BaselineUnread [2]bool
	// FaultUnread prevents claiming disappearance when a class was sampled or not fully read:
	// index 0 is not SevereLike, index 1 is SevereLike.
	FaultUnread [2]bool
}

// RankWith judges every template against its baseline, prioritizing severe new or surging
// patterns, then the few new lines from normally silent services, then other changes, then steady
// patterns. Within each tier Score is highest first (ties: the earlier FirstNS first). seconds is
// the length of each window. Templates with no line in either window are left out. See compare.go
// for the rules. It accounts for unread baseline lines so absence is not mistaken for novelty.
func RankWith(templates []*Template, seconds [2]float64, opts RankOptions) []Ranked {
	return rankWith(templates, seconds, opts)
}

// Span is a stretch of time.
type Span struct{ Start, End time.Time }

// PlanBaseline picks the baseline for a fault window that starts at faultStart: walking back from
// faultStart, it collects the stretches not covered by any busy span until they add up to want,
// or until maxLookback before faultStart is reached. busy are stretches known to be abnormal
// (earlier alerts of the same incident or service); they need not be sorted and may overlap.
// clean is oldest first, with at most maxBaselineSpans stretches (the ones nearest the fault win)
// and none shorter than minBaselineSpan; skipped is what was passed over, oldest first.
func PlanBaseline(faultStart time.Time, want time.Duration, busy []Span, maxLookback time.Duration) (clean, skipped []Span) {
	return planBaseline(faultStart, want, busy, maxLookback)
}

// NormalizeLevel maps a level as a store or a log line writes it onto the Level constants:
// "warning" is warn, "critical", "crit", "emerg", "alert", "panic" are fatal, "err" is error,
// "information", "notice" are info; case does not matter; "" and anything else are unknown.
func NormalizeLevel(level string) string { return normalizeLevel(level) }

// Severe reports whether the level is warn or above.
func Severe(level string) bool {
	return level == LevelWarn || level == LevelError || level == LevelFatal
}

// InferLevel reads the level a line states about itself when the store reports none: a level word
// in capitals among the first 160 bytes (ERROR, WARN, WARNING, FATAL, PANIC, CRITICAL, INFO, DEBUG,
// TRACE), "[error]"-style brackets in any case, or a level=… field. JSON level fields (including
// Serilog @l) are read across the first physical line so field placement cannot hide the level.
// An "E" / "W" / "I" glog-style prefix is not guessed. It returns LevelUnknown otherwise.
func InferLevel(raw string) string { return inferLevel(raw) }

// Parse turns a raw line into tokens: see mask.go for the rules.
func Parse(raw string) []Token { return parse(raw) }

// Display renders tokens as text: tokens are separated by one space unless Glue is set.
func Display(tokens []Token) string { return display(tokens) }

// ShapePattern is an RE2 pattern, fit for a Loki line filter (|~ "…") and Go's regexp alike, that
// matches a physical line with the constant tokens of the template in order and spaced the same
// way (glued, or apart by white space), where each wildcard stands for a run of non-space text,
// optionally followed by further space-separated words that hold a digit (masked variables
// collapse that way). It describes plain text: JSON message extraction, logfmt key removal and SQL
// masking change what the tokens stand for, so a caller checks the pattern against lines of the
// template before relying on it. "" for the empty-line sentinel.
func ShapePattern(tokens []Token) string {
	return shapePatternOf(tokens, len(tokens) >= MaxTokens)
}

// LineShape is the end-anchored shape of the first physical line, including its tail.
// It returns "" for an empty line or one that reaches MaxLineTokens.
func LineShape(raw string) string {
	if end := strings.IndexAny(raw, "\r\n"); end >= 0 {
		raw = raw[:end]
	}
	tokens := parseLimit(raw, MaxLineTokens)
	if len(tokens) >= MaxLineTokens {
		return ""
	}
	return shapePatternOf(tokens, false)
}

// TailShapes extends a template that reached MaxTokens with what its lines hold after the cut, so
// two lines that agree on the first MaxTokens tokens but not on the rest can be told apart. Each
// raw line (its first physical line) is parsed like Parse but up to MaxLineTokens tokens; lines are
// grouped by the tokens past MaxTokens the way the miner joins lines (same count, codes agree, at
// least SimilarityThreshold of the constant words in common, or both without constant words and
// otherwise equal), differing positions becoming wildcards. Each group's pattern is ShapePattern of
// the first MaxTokens tokens of template followed by the joined tail, anchored at the end of the
// line. A line that still has MaxLineTokens tokens yields no group. Patterns come in first-seen
// order of their groups.
func TailShapes(template []Token, raws []string) []string { return tailShapes(template, raws) }

// ParseTemplate is the inverse of Display for the tokens of a template: for every template t,
// ParseTemplate(Display(t.Tokens)) equals t.Tokens.
func ParseTemplate(text string) []Token { return parseTemplate(text) }

// Matches reports whether a raw line belongs to the template: Parse(raw) has as many tokens and
// every constant token of the template equals the token at its position.
func Matches(template []Token, raw string) bool { return matches(template, raw) }

// Continuation reports whether a raw line continues the entry before it rather than starting one:
// a Java or Go stack frame ("\tat …", "    at …", "... 12 more", "Caused by: …", "goroutine 1
// [running]:" and the indented lines under it), a Python traceback line ("Traceback (most recent
// call last):", "  File \"…\", line …" and the indented source line under it), or any line that
// starts with white space while not starting with a digit after it.
func Continuation(raw string) bool { return continuation(raw) }
