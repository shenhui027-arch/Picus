package changeskill

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/changes"
	"picus/internal/redact"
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
	return classify(line, rules, component, "")
}

func classify(line string, rules *Rules, component, cwd string) Classification {
	segments, redirects, compound, output, opaque := commandWords(line)
	result := Classification{Class: ClassBrowse, Compound: compound, Masked: strings.Contains(line, redact.Placeholder)}
	entry := rules.Components[component]
	for i, words := range segments {
		words = unwrap(words, rules.Common.Wrappers)
		if len(words) == 0 {
			continue
		}
		p := path.Base(words[0])
		args := words[1:]
		class, sub, evidence := classifyProgram(p, args, entry.Commands, rules.Common.Commands)
		if i == 0 {
			result.Program, result.Subcommand, result.Args, result.Evidence = p, sub, args, evidence
		} else if result.Evidence == "" {
			result.Evidence = evidence
		}
		switch {
		case class != ClassBrowse && class != ClassObserve:
			if result.Class == ClassBrowse || result.Class == ClassObserve || class == ClassUnknown {
				result.Class = class
			}
		case class == ClassObserve && result.Class == ClassBrowse:
			result.Class = class
		}
		for j, arg := range args {
			// Bare file operands are meaningful for file writes and editors. A sed expression
			// can look like a relative path, so use the input operand in that form.
			fileOperand := class == ClassEdit || slices.Contains([]string{"cp", "mv", "rm", "ln", "mkdir", "rmdir", "touch", "tee", "rsync", "truncate"}, p) ||
				p == "sed" && j == len(args)-1 && j > 0
			if path.IsAbs(arg) || fileOperand && !strings.HasPrefix(arg, "-") {
				result.Paths = addPath(result.Paths, cwd, arg)
			}
		}
	}
	for _, target := range redirects {
		result.Paths = addPath(result.Paths, cwd, target)
	}
	switch {
	case opaque:
		result.Class = ClassUnknown
	case output && result.Class != ClassIdentity && result.Class != ClassEdit:
		result.Class = ClassWrite
	case compound && result.Class == ClassCwd:
		result.Class = ClassUnknown
	}
	if result.Class != ClassObserve {
		result.Evidence = ""
	}
	return result
}

// commandWords reads shell words without expanding them. Substitutions and malformed input
// are opaque evidence rather than inputs to an action mapping.
func commandWords(line string) (segments [][]string, redirects []string, compound, output, opaque bool) {
	var words []string
	var word strings.Builder
	var quote byte
	var started, redirect bool
	flush := func() {
		if !started {
			return
		}
		if redirect {
			redirects = append(redirects, word.String())
			redirect = false
		} else {
			words = append(words, word.String())
		}
		word.Reset()
		started = false
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '\\' && quote != '\'' {
			if i+1 == len(line) {
				opaque = true
				break
			}
			next := line[i+1]
			if quote == 0 || strings.ContainsRune("$`\"\\\n", rune(next)) {
				i++
				if next != '\n' {
					word.WriteByte(next)
					started = true
				}
				continue
			}
		}
		if quote != '\'' && (c == '`' || c == '$' && i+1 < len(line) && line[i+1] == '(') {
			compound, opaque = true, true
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote, started = c, true
		case ' ', '\t', '\r':
			flush()
		case '|', '&', ';', '\n':
			flush()
			compound, opaque = true, opaque || redirect || len(words) == 0
			if len(words) > 0 {
				segments = append(segments, words)
			}
			words, redirect = nil, false
			if i+1 < len(line) && c != '\n' && line[i+1] == c {
				i++
			}
		case '<', '>':
			if started && word.Len() == 1 && word.String()[0] >= '0' && word.String()[0] <= '9' {
				word.Reset()
				started = false
			}
			flush()
			compound, output, opaque, redirect = true, output || c == '>', opaque || redirect, true
			if i+1 < len(line) && c == line[i+1] {
				opaque = opaque || c == '<'
				i++
			}
		default:
			word.WriteByte(c)
			started = true
		}
	}
	flush()
	if len(words) > 0 {
		segments = append(segments, words)
	}
	return segments, redirects, compound, output, opaque || quote != 0 || redirect
}

var wrapperOptionValues = map[string][]string{
	"sudo":    {"-u", "-g", "-h", "-p", "-C", "-r", "-t", "-D", "--user", "--group", "--host", "--prompt", "--chdir"},
	"env":     {"-u", "--unset", "-C", "--chdir"},
	"time":    {"-f", "--format", "-o", "--output"},
	"nice":    {"-n", "--adjustment"},
	"ionice":  {"-c", "--class", "-n", "--classdata"},
	"stdbuf":  {"-i", "-o", "-e", "--input", "--output", "--error"},
	"timeout": {"-k", "--kill-after", "-s", "--signal"},
}

func unwrap(words, wrappers []string) []string {
	for len(words) > 0 {
		p := path.Base(words[0])
		if p != "env" && !slices.Contains(wrappers, p) {
			return words
		}
		i := 1
		for ; i < len(words); i++ {
			w := words[i]
			if p == "sudo" && (w == "-i" || w == "-s" || w == "--login" || w == "--shell") {
				return words
			}
			if w == "--" {
				i++
				break
			}
			if strings.HasPrefix(w, "-") {
				if slices.Contains(wrapperOptionValues[p], w) {
					i++
				}
				continue
			}
			if p == "env" || p == "sudo" {
				if _, _, assignment := strings.Cut(w, "="); assignment {
					continue
				}
			}
			if p == "timeout" {
				i++
			}
			break
		}
		if i >= len(words) {
			return words
		}
		words = words[i:]
	}
	return words
}

func classifyProgram(program string, args []string, component, common []CommandRule) (class, sub, evidence string) {
	if program == "sudo" {
		return ClassIdentity, "", ""
	}
	for _, rules := range [][]CommandRule{component, common} {
		for _, rule := range rules {
			if !slices.Contains(rule.Programs, program) {
				continue
			}
			equal := func(a, b string) bool { return a == b || rule.CaseInsensitive && strings.EqualFold(a, b) }
			var operands []string
			for i := 0; i < len(args); i++ {
				word := args[i]
				option, _, attached := strings.Cut(word, "=")
				if slices.Contains(rule.WriteArgs, option) || program == "sed" && strings.HasPrefix(option, "-i") {
					return ClassWrite, "", ""
				}
				if slices.Contains(rule.OptionsWithValue, option) {
					if !attached {
						i++
					}
					continue
				}
				if strings.HasPrefix(word, "-") {
					matched := false
					for _, words := range rule.Subcommands {
						matched = matched || slices.ContainsFunc(words, func(s string) bool { return equal(s, word) })
					}
					if !matched {
						continue
					}
				}
				operands = append(operands, word)
			}
			class = rule.Class
			if class == "" {
				class = ClassUnknown
			}
			if len(operands) == 0 && rule.InteractiveWithoutArgs {
				return ClassIdentity, "", ""
			}
			for count := 2; count > 0 && rule.SubcommandAt >= 0; count-- {
				if rule.SubcommandAt > len(operands)-count {
					continue
				}
				candidate := strings.Join(operands[rule.SubcommandAt:rule.SubcommandAt+count], " ")
				for _, kind := range []string{ClassWrite, ClassIdentity, ClassEdit, ClassUnknown, ClassObserve, ClassCwd, ClassBrowse} {
					if slices.ContainsFunc(rule.Subcommands[kind], func(s string) bool { return equal(s, candidate) }) {
						class, sub = kind, candidate
						break
					}
				}
				if sub != "" {
					break
				}
			}
			if class == ClassObserve {
				evidence = rule.Evidence["*"]
				for key, value := range rule.Evidence {
					if equal(key, sub) {
						evidence = value
						break
					}
				}
			}
			return class, sub, evidence
		}
	}
	return ClassUnknown, "", ""
}

func addPath(paths []string, cwd, operand string) []string {
	if operand == "" || strings.Contains(operand, "://") {
		return paths
	}
	if path.IsAbs(operand) {
		return append(paths, path.Clean(operand))
	}
	if path.IsAbs(cwd) {
		return append(paths, path.Join(cwd, operand))
	}
	return paths
}

func pathsUnder(paths, roots []string) bool {
	return len(paths) != 0 && !slices.ContainsFunc(paths, func(p string) bool {
		return !slices.ContainsFunc(roots, func(root string) bool {
			root = path.Clean(root)
			return path.IsAbs(p) && path.IsAbs(root) && (p == root || strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/"))
		})
	})
}

// MatchAction returns the first mapping whose selectors match.
func MatchAction(c Classification, entry Entry) (ActionMapping, bool) {
	for _, mapping := range entry.Actions {
		m := mapping.Match
		if len(m.Programs) > 0 && !slices.Contains(m.Programs, c.Program) ||
			len(m.Classes) > 0 && !slices.Contains(m.Classes, c.Class) ||
			len(m.Subcommands) > 0 && !slices.Contains(m.Subcommands, c.Subcommand) {
			continue
		}
		args := c.Args
		sub := strings.Fields(c.Subcommand)
		for i := 0; len(sub) > 0 && i+len(sub) <= len(args); i++ {
			if slices.Equal(args[i:i+len(sub)], sub) {
				args = args[i+len(sub):]
				break
			}
		}
		if slices.ContainsFunc(m.Args, func(arg string) bool { return !slices.Contains(args, arg) }) {
			continue
		}
		if m.ConfigRoot != "" && !slices.ContainsFunc(entry.ConfigRoots, func(root ConfigRoot) bool {
			return root.Key == m.ConfigRoot && pathsUnder(c.Paths, root.Paths)
		}) {
			continue
		}
		return mapping, true
	}
	return ActionMapping{}, false
}

var (
	retryPackageVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z.+:_-]*$`)
	retrySedEdit        = regexp.MustCompile(`^s/[^/\\]+/[^/\\]*/[gIi]*$`)
)

// retryWords recognizes literal targets for the mapping's action parameters. Keep the full
// invocation for comparison because options and wrappers can change what the operation does.
func retryWords(command string, c Classification, m ActionMapping, entry Entry) []string {
	if utf8.RuneCountInString(command) >= changes.MaxCommandRunes || strings.ContainsAny(command, "$`~*?[]{}()!#\x00") {
		return nil
	}
	args := c.Args
	switch {
	case m.Params["package"].Param != "" && m.Params["to_version"].Param != "":
		separator, yes := "-", "--assumeyes"
		switch c.Program {
		case "yum", "dnf":
			if c.Subcommand == "localinstall" {
				return nil
			}
		case "apt", "apt-get":
			separator, yes = "=", "--yes"
		default:
			return nil // a local artifact does not identify the package version from its name alone
		}
		operands := slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "-y" || arg == yes })
		if len(operands) != 2 || operands[0] != c.Subcommand || strings.HasSuffix(operands[1], ".rpm") ||
			slices.Contains(entry.Packages, operands[1]) || !slices.ContainsFunc(entry.Packages, func(pkg string) bool {
			version, ok := strings.CutPrefix(operands[1], pkg+separator)
			return ok && retryPackageVersion.MatchString(version)
		}) {
			return nil
		}
	case m.Params["unit"].Param != "":
		switch {
		case c.Program == "systemctl" && len(args) == 2 && args[0] == c.Subcommand && allowedUnit(args[1], entry):
		case c.Program == "service" && len(args) == 2 && args[1] == c.Subcommand && allowedUnit(args[0], entry):
		default:
			return nil
		}
	case m.Match.ConfigRoot != "" && m.Params["root"].Param == m.Match.ConfigRoot:
		switch {
		case m.Action == "config.backup" && c.Program == "cp" && len(args) == 2 && len(c.Paths) == 2:
		case m.Action == "config.apply" && c.Program == "sed" && len(args) == 3 && len(c.Paths) == 1 &&
			(args[0] == "-i" || args[0] == "--in-place") && retrySedEdit.MatchString(args[1]):
		default:
			return nil
		}
	default:
		return nil
	}
	words, _, _, _, _ := commandWords(command)
	return words[0]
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
//  6. Failed retries: a write with a non-zero exit code followed by a successful write with the same
//     literal mapped operation, device, session and cwd -> the failed one(s) go to
//     Side(SideFailedAttempt, RetriedBy) and the success gets ReasonRetried. Gaps and intervening
//     writes or manual steps end the retry chain. Unconfirmed retries stay as CandidateWrite.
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
	type item struct {
		step            CandidateStep
		fold, side, gap string
		repeat, retry   int // index of the originating observation or successful write, plus one
		retryWords      []string
	}
	type host struct {
		cwd            string
		write, observe int // indexes plus one
		failed         []int
	}
	entry := rules.Components[in.Component]
	temps := slices.Concat(rules.Common.TempPaths, entry.TempPaths)
	hosts := map[int64]*host{}
	items := make([]item, len(in.Events))
	for i, e := range in.Events {
		x := &items[i]
		s := &x.step
		s.Ref, s.Command, s.ExitCode = ref(e, in.SessionStarts), e.Command, e.ExitCode
		if e.Kind == changes.KindGap {
			x.gap = e.Gap
			if h := hosts[e.DeviceID]; h != nil {
				h.failed = nil
			}
			continue
		}
		h := hosts[e.DeviceID]
		if h == nil {
			h = &host{}
			hosts[e.DeviceID] = h
		}
		s.Cwd = e.Cwd
		if s.Cwd == "" {
			s.Cwd = h.cwd
		} else {
			h.cwd = s.Cwd
		}
		c := classify(e.Command, rules, in.Component, s.Cwd)
		s.Class, s.Program, s.Subcommand, s.Evidence = c.Class, c.Program, c.Subcommand, c.Evidence
		switch {
		case c.Class == ClassBrowse && !c.Masked:
			x.fold = FoldBrowse
		case c.Class == ClassCwd && !c.Masked:
			x.fold = FoldCwd
			if len(c.Args) == 1 && c.Args[0] != "-" && (e.ExitCode == nil || *e.ExitCode == 0) {
				if target := addPath(nil, s.Cwd, c.Args[0]); len(target) > 0 {
					h.cwd = target[0]
				}
			}
		case c.Class == ClassWrite && !c.Masked && pathsUnder(c.Paths, temps):
			x.side = SideTempFile
			h.failed = nil
		case c.Masked || c.Class == ClassIdentity || c.Class == ClassEdit || c.Class == ClassUnknown || c.Compound && c.Class != ClassObserve:
			s.Kind, s.NeedsReview = CandidateManual, true
			for _, reason := range []struct {
				match bool
				name  string
			}{
				{c.Compound && c.Class != ClassObserve, ReasonCompound}, {c.Masked, ReasonMasked},
				{c.Class == ClassIdentity, ReasonIdentity}, {c.Class == ClassEdit, ReasonEdit}, {c.Class == ClassUnknown, ReasonUnknown},
			} {
				if reason.match {
					s.Reasons = append(s.Reasons, reason.name)
				}
			}
			if c.Class == ClassEdit && !c.Masked && !c.Compound {
				m, _ := MatchAction(c, entry)
				s.Mapping, s.Action = m.Name, m.Action
			}
			h.observe = 0
			h.failed = nil
		case c.Class == ClassWrite:
			s.Kind = CandidateWrite
			if m, ok := MatchAction(c, entry); ok {
				s.Mapping, s.Action = m.Name, m.Action
				if e.SessionID != 0 && !strings.Contains(s.Cwd, redact.Placeholder) && utf8.RuneCountInString(s.Cwd) < changes.MaxCwdRunes {
					x.retryWords = retryWords(e.Command, c, m, entry)
				}
			} else {
				s.Reasons, s.NeedsReview = append(s.Reasons, ReasonUnmapped), true
			}
			if e.ExitCode == nil {
				s.Reasons, s.NeedsReview = append(s.Reasons, ReasonNoExitCode), true
			}
			if len(h.failed) > 0 {
				last := &items[h.failed[len(h.failed)-1]]
				if last.step.Mapping != s.Mapping || last.step.Ref.SessionID != s.Ref.SessionID ||
					last.step.Cwd != s.Cwd || !slices.Equal(last.retryWords, x.retryWords) {
					h.failed = nil
				}
			}
			switch {
			case e.ExitCode == nil || len(x.retryWords) == 0:
				h.failed = nil
			case *e.ExitCode != 0:
				h.failed = append(h.failed, i)
			default:
				if len(h.failed) != 0 {
					s.Reasons = append(s.Reasons, ReasonRetried)
				}
				for _, prev := range h.failed {
					items[prev].side, items[prev].retry = SideFailedAttempt, i+1
				}
				h.failed = nil
			}
			h.write = i + 1
		case c.Class == ClassObserve:
			if h.observe > h.write {
				prior := items[h.observe-1].step
				if prior.Cwd == s.Cwd && prior.Command == s.Command {
					x.repeat = h.observe
				}
			}
			if x.repeat == 0 {
				h.observe = i + 1
			}
		}
	}

	clear(hosts)
	for i := range items {
		x := &items[i]
		s := &x.step
		h := hosts[s.Ref.DeviceID]
		if h == nil {
			h = &host{}
			hosts[s.Ref.DeviceID] = h
		}
		if s.Kind == CandidateWrite && x.side == "" {
			if h.observe > 0 {
				prev := &items[h.observe-1].step
				if !slices.Contains(prev.Reasons, ReasonPostcheck) {
					prev.Reasons = append(prev.Reasons, ReasonPrecheck)
				}
			}
			h.observe, h.write = 0, i+1
		} else if s.Class == ClassObserve && s.Kind == "" && x.repeat == 0 {
			if s.Evidence != "" {
				s.Reasons = append(s.Reasons, ReasonEvidence)
			}
			if h.write > h.observe {
				s.Reasons = append(s.Reasons, ReasonPostcheck)
				if code := items[h.write-1].step.ExitCode; code != nil && *code != 0 {
					s.Reasons = append(s.Reasons, ReasonFailureCause)
				}
			}
			h.observe = i + 1
		}
	}

	out := DenoiseResult{Steps: []CandidateStep{}, Folded: []FoldedEvent{}, Side: []SideEvidence{}, Gaps: []GapEvidence{}}
	for i := range items {
		x := &items[i]
		s := &x.step
		switch {
		case in.Events[i].Kind == changes.KindGap:
			out.Gaps = append(out.Gaps, GapEvidence{Ref: s.Ref, Gap: x.gap})
		case x.side != "":
			out.Side = append(out.Side, SideEvidence{Ref: s.Ref, Command: s.Command, ExitCode: s.ExitCode, Reason: x.side})
		case x.repeat > 0:
			if n := items[x.repeat-1].step.Index; n > 0 {
				out.Steps[n-1].Repeats = append(out.Steps[n-1].Repeats, s.Ref)
			} else {
				out.Folded = append(out.Folded, FoldedEvent{Ref: s.Ref, Command: s.Command, Reason: FoldRepeat})
			}
		case s.Kind != "" || s.Class == ClassObserve && len(s.Reasons) > 0:
			if s.Kind == "" {
				s.Kind = CandidateCheck
			}
			s.Index = len(out.Steps) + 1
			if s.Reasons == nil {
				s.Reasons = []string{} // the API sends an empty list, never null
			}
			out.Steps = append(out.Steps, *s)
		case s.Class == ClassObserve && s.ExitCode != nil && *s.ExitCode != 0:
			out.Side = append(out.Side, SideEvidence{Ref: s.Ref, Command: s.Command, ExitCode: s.ExitCode, Reason: SideExploration})
		default:
			if x.fold == "" {
				x.fold = FoldObserve
			}
			out.Folded = append(out.Folded, FoldedEvent{Ref: s.Ref, Command: s.Command, Reason: x.fold})
		}
	}
	side := 0
	for _, x := range items {
		if side < len(out.Side) && out.Side[side].Ref.EventID == x.step.Ref.EventID {
			if x.retry > 0 {
				out.Side[side].RetriedBy = items[x.retry-1].step.Index
			}
			side++
		}
	}
	return out
}

func ref(e changes.Event, starts map[int64]time.Time) EvidenceRef {
	var offset int64
	if start, ok := starts[e.SessionID]; ok {
		offset = max(0, e.StartedAt.Sub(start).Milliseconds())
	}
	return EvidenceRef{EventID: e.ID, WindowID: e.WindowID, SessionID: e.SessionID, DeviceID: e.DeviceID,
		Seq: e.Seq, StartedAt: e.StartedAt, OffsetMs: offset}
}
