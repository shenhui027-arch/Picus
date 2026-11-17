// Package redact masks credentials in text before it reaches a model or is stored: tool results,
// action output, what a page shows. The rules are generic shapes (a key that names a credential and
// its value, a bearer token, the password of a URL, a private key block, a JWT, the key formats of
// the common clouds and code hosts), never a particular system. A rule replaces only the secret,
// keeping the key name and what surrounds it, with Placeholder, and Redact counts what it replaced.
//
// All rules run as one regular expression, so a text is scanned once whatever its size, in time
// linear in it (Go's regexp never backtracks). Trace IDs, hashes, UUIDs and plain numbers match no
// rule: hex and digits alone are never taken for a secret.
//
// The package imports nothing of Picus, so any package may use it (the agent engine, the action
// notices, an evaluation export).
package redact

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
)

// Placeholder is what a secret is replaced with.
const Placeholder = "[REDACTED]"

// Config chooses the rules: the built-in ones (Builtin, less those named in Disabled) and Patterns
// of one's own. A pattern replaces its first group when it has one, else all it matches; groups
// named s are replaced instead, as the built-in rules do.
type Config struct {
	Builtin  bool
	Disabled []string
	Patterns []string
}

// Rule names of the built-in rules, as Config.Disabled takes them.
const (
	RuleKeyValue   = "key_value"    // password=…, "api_key": "…", Authorization: Bearer …
	RuleBearer     = "bearer"       // Bearer … anywhere
	RuleURLPass    = "url_password" // scheme://user:pass@host
	RulePrivateKey = "private_key"  // -----BEGIN … PRIVATE KEY----- blocks
	RuleJWT        = "jwt"          // eyJ….eyJ….sig
	RuleCloudKey   = "cloud_key"    // AKIA…, ghp_…, xoxb-…, AIza…, LTAI…, AKID…, sk-…, glpat-…
)

// credentialKey is the end of a key that names a credential; the key may have a prefix
// (db_password, X-Api-Key, client_secret) but must end there: max_tokens or secretName do not.
const credentialKey = `(?:password|passwd|pwd|secret|token|api[_\-]?key|access[_\-]?key|authorization|credentials?|private[_\-]?key)`

var builtins = []struct{ name, expr string }{
	{RuleKeyValue, `(?i)(?P<k>[A-Za-z0-9_.-]*` + credentialKey + `)(?:\\?["'])?\s*[:=]\s*\[?\s*(?:` +
		`\\"(?P<s>[^"\\]*)\\"` + // an escaped quote inside a JSON string
		`|"(?:(?:Bearer|Basic|Digest|Token)\s+)?(?P<s>(?:[^"\\]|\\.)*)"|'(?P<s>[^']*)'` + // the scheme of a header stays
		`|(?:Bearer|Basic|Digest|Token)\s+(?P<s>[^\s"',;}\]]+)` +
		`|(?P<s>[^\s"',;&}\]\\{\[][^\s"',;&}\]\\]*))`}, // not an object or list: its own keys are looked at
	{RuleBearer, `(?i)\bBearer\s+(?P<s>[A-Za-z0-9\-._~+/]{8,}=*)`},
	{RuleURLPass, `\b[A-Za-z][A-Za-z0-9+.\-]*://[^\s:/@"'<>]+:(?P<s>[^\s@/"'<>]+)@`},
	{RulePrivateKey, `-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?P<s>[\s\S]*?)(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`},
	{RuleJWT, `\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`},
	{RuleCloudKey, `\b(?:` +
		`(?:AKIA|ASIA)[0-9A-Z]{16}` + // AWS access key id
		`|gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{40,}` + // GitHub
		`|glpat-[0-9A-Za-z_\-]{20,}` + // GitLab
		`|xox[abprs]-[A-Za-z0-9\-]{10,}` + // Slack
		`|AIza[0-9A-Za-z\-_]{35}` + // Google API key
		`|LTAI[0-9A-Za-z]{12,20}` + // Alibaba Cloud AccessKey ID
		`|AKID[0-9A-Za-z]{13,40}` + // Tencent Cloud SecretId
		`|sk-(?:ant-|proj-)?[A-Za-z0-9_\-]{20,}` + // model service API keys
		`|(?:sk|rk)_live_[0-9A-Za-z]{16,}` + // payment service live keys
		`)\b`},
}

// BuiltinRules lists the names of the built-in rules.
func BuiltinRules() []string {
	names := make([]string, len(builtins))
	for i, b := range builtins {
		names[i] = b.name
	}
	return names
}

// A trigger is a lower-case word one of which every match of a built-in rule holds near its start,
// with a cheap test of what is around it: the full expression only runs on the text around the
// triggers that pass (windows), so prose that merely says "passed" or "token" costs a byte scan.
type trigger struct {
	word string
	ok   func(lower string, p int) bool // p: where word starts in lower
	back func(lower string, p int) int  // where the match starts, when before the word
}

var triggers = func() []trigger {
	var ts []trigger
	for _, w := range []string{"pass", "pwd", "secret", "token", "key", "authoriz", "credential"} {
		ts = append(ts, trigger{w, keyFollows, keyStart})
	}
	ts = append(ts,
		trigger{"bearer", wordStart, nil},
		trigger{"://", userinfoFollows, schemeStart},
		trigger{"-----begin", nil, nil},
		trigger{"eyj", wordStart, nil},
	)
	for _, w := range []string{"akia", "asia", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "xox", "aiza", "ltai", "akid", "sk-", "sk_live_", "rk_live_"} {
		ts = append(ts, trigger{w, wordStart, nil})
	}
	return ts
}()

// keyFollows: the word ends a key (more name characters, then a quote, spaces and : or =).
func keyFollows(lower string, p int) bool {
	i, end := p, min(len(lower), p+64)
	for i < end && keyByte(lower[i]) {
		i++
	}
	if i < end && lower[i] == '\\' {
		i++
	}
	if i < end && (lower[i] == '"' || lower[i] == '\'') {
		i++
	}
	for i < end && (lower[i] == ' ' || lower[i] == '\t') {
		i++
	}
	return i < end && (lower[i] == ':' || lower[i] == '=')
}

// userinfoFollows: an @ comes before the end of the authority of the URL.
func userinfoFollows(lower string, p int) bool {
	for i, end := p+3, min(len(lower), p+3+256); i < end; i++ {
		switch lower[i] {
		case '@':
			return true
		case '/', ' ', '\t', '\n', '"', '\'', '<', '>':
			return false
		}
	}
	return false
}

// wordStart: the word does not continue one before it.
func wordStart(lower string, p int) bool {
	return p == 0 || !(lower[p-1] >= 'a' && lower[p-1] <= 'z' || lower[p-1] >= '0' && lower[p-1] <= '9' || lower[p-1] == '_')
}

const (
	windowAfter = 4 << 10 // a value longer than this is cut
)

type rule struct {
	name   string
	group  int   // the group of the whole rule in its expression
	secret []int // its groups to replace; none: the whole match
	key    int   // its key group (key_value), 0 when none
}

// set is rules joined in one expression.
type set struct {
	re    *regexp.Regexp
	rules []rule
	// anchored is re anchored at its start, for rules tried where their triggers are (the built-in
	// ones); nil: re runs on the whole text (patterns of one's own, which have no triggers).
	anchored *regexp.Regexp
}

// Redactor masks what its rules match. The zero value and nil mask nothing.
type Redactor struct {
	sets []set
}

// New builds the redactor cfg describes. An unknown rule name or a pattern that does not compile
// is an error naming it.
func New(cfg Config) (*Redactor, error) {
	known := BuiltinRules()
	for _, name := range cfg.Disabled {
		if !contains(known, name) {
			return nil, fmt.Errorf("redaction: unknown built-in rule %q (known: %s)", name, strings.Join(known, ", "))
		}
	}
	r := &Redactor{}
	if cfg.Builtin {
		var names, exprs []string
		for _, b := range builtins {
			if !contains(cfg.Disabled, b.name) {
				names, exprs = append(names, b.name), append(exprs, b.expr)
			}
		}
		if s, err := newSet(names, exprs, false); err != nil {
			return nil, err
		} else if s != nil {
			s.anchored = regexp.MustCompile(`^(?:` + s.re.String() + `)`)
			r.sets = append(r.sets, *s)
		}
	}
	var names, exprs []string
	for i, p := range cfg.Patterns {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if _, err := regexp.Compile(p); err != nil {
			return nil, fmt.Errorf("redaction: pattern %d %q: %w", i+1, p, err)
		}
		names, exprs = append(names, fmt.Sprintf("pattern_%d", i+1)), append(exprs, p)
	}
	s, err := newSet(names, exprs, true)
	if err != nil {
		return nil, err
	}
	if s != nil {
		r.sets = append(r.sets, *s)
	}
	return r, nil
}

// newSet joins exprs in one expression; nil when there are none. A custom expression without
// groups named s has its first group replaced, or all it matches.
func newSet(names, exprs []string, custom bool) (*set, error) {
	if len(exprs) == 0 {
		return nil, nil
	}
	parts := make([]string, len(exprs))
	for i, e := range exprs {
		parts[i] = "(" + e + ")"
	}
	re, err := regexp.Compile(strings.Join(parts, "|"))
	if err != nil {
		return nil, fmt.Errorf("redaction: %w", err)
	}
	s := &set{re: re}
	groupNames := re.SubexpNames()
	group := 1
	for i, e := range exprs {
		own := regexp.MustCompile(e).NumSubexp()
		ru := rule{name: names[i], group: group}
		for g := group + 1; g <= group+own; g++ {
			switch groupNames[g] {
			case "s":
				ru.secret = append(ru.secret, g)
			case "k":
				ru.key = g
			}
		}
		if custom && len(ru.secret) == 0 && own > 0 {
			ru.secret = []int{group + 1}
		}
		s.rules = append(s.rules, ru)
		group += own + 1
	}
	return s, nil
}

// Redact returns s with every secret replaced by Placeholder, and how many it replaced.
func (r *Redactor) Redact(s string) (string, int) {
	if r == nil || len(r.sets) == 0 || s == "" {
		return s, 0
	}
	var spans [][2]int
	for i := range r.sets {
		spans = r.sets[i].spans(s, spans)
	}
	if len(spans) == 0 {
		return s, 0
	}
	slices.SortStableFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	var b strings.Builder
	b.Grow(len(s))
	last, n := 0, 0
	for _, sp := range spans {
		if sp[0] < last {
			continue // overlaps a span already replaced
		}
		b.WriteString(s[last:sp[0]])
		b.WriteString(Placeholder)
		last = sp[1]
		n++
	}
	b.WriteString(s[last:])
	return b.String(), n
}

// spans adds to out the spans of s to replace.
func (st *set) spans(s string, out [][2]int) [][2]int {
	if st.anchored == nil {
		for _, m := range st.re.FindAllStringSubmatchIndex(s, -1) {
			out = st.collect(s, 0, m, out)
		}
		return out
	}
	// The built-in rules start where their trigger says: each is tried there alone, anchored, on a
	// stretch long enough for any value, so the cost follows the triggers, not the text.
	last := 0
	for _, c := range candidates(s) {
		if c[0] < last {
			continue
		}
		m := st.anchored.FindStringSubmatchIndex(s[c[0]:c[1]])
		if m == nil {
			continue
		}
		out = st.collect(s, c[0], m, out)
		last = c[0] + m[1]
	}
	return out
}

// collect adds the spans to replace of match m, found in s from offset from.
func (st *set) collect(s string, from int, m []int, out [][2]int) [][2]int {
	ru := st.ruleOf(m)
	if ru == nil {
		return out
	}
	found := [][2]int{{m[0], m[1]}}
	if len(ru.secret) > 0 {
		found = found[:0]
		for _, g := range ru.secret {
			if m[2*g] >= 0 {
				found = append(found, [2]int{m[2*g], m[2*g+1]})
			}
		}
	}
	for _, sp := range found {
		value := s[from+sp[0] : from+sp[1]]
		if !secretLike(value) || ru.key > 0 && m[2*ru.key] >= 0 && pathOfPwd(keyAt(s, from+m[2*ru.key], from+m[2*ru.key+1]), value) {
			continue
		}
		out = append(out, [2]int{from + sp[0], from + sp[1]})
	}
	return out
}

// ruleOf is the rule whose group took part in match m.
func (st *set) ruleOf(m []int) *rule {
	for i := range st.rules {
		if g := st.rules[i].group; m[2*g] >= 0 {
			return &st.rules[i]
		}
	}
	return nil
}

// candidates are where a built-in rule may start in s, in order, each with the end of the stretch
// it is tried on: the start of the key or URL a trigger is in, else the trigger itself.
func candidates(s string) [][2]int {
	lower := asciiLower(s)
	var cs [][2]int
	for _, tr := range triggers {
		t := tr.word
		for i := 0; ; {
			j := strings.Index(lower[i:], t)
			if j < 0 {
				break
			}
			p := i + j
			i = p + len(t)
			if tr.ok != nil && !tr.ok(lower, p) {
				continue
			}
			start := p
			if tr.back != nil {
				start = tr.back(lower, p)
			}
			end := min(len(s), p+windowAfter)
			if t == "-----begin" {
				if k := strings.Index(lower[p:], "-----end"); k >= 0 {
					end = max(end, min(len(s), p+k+64))
				} else {
					end = len(s)
				}
			}
			cs = append(cs, [2]int{start, end})
		}
	}
	slices.SortFunc(cs, func(a, b [2]int) int { return a[0] - b[0] })
	return slices.CompactFunc(cs, func(a, b [2]int) bool { return a[0] == b[0] })
}

// keyStart is where the key a credential word is in begins (db_password, X-Api-Key).
func keyStart(lower string, p int) int {
	for p > 0 && keyByte(lower[p-1]) {
		p--
	}
	return p
}

// schemeStart is where the scheme of the URL whose "://" is at p begins.
func schemeStart(lower string, p int) int {
	for p > 0 && (lower[p-1] >= 'a' && lower[p-1] <= 'z' || lower[p-1] >= '0' && lower[p-1] <= '9' || lower[p-1] == '+' || lower[p-1] == '.' || lower[p-1] == '-') {
		p--
	}
	return p
}

// asciiLower lower-cases the ASCII letters of s, keeping every byte where it is.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// secretLike reports whether a matched value can be a secret: not empty, not a word that only says
// there is none (null, true, …), not already masked, not a reference to one kept elsewhere (${VAR}).
func secretLike(v string) bool {
	v = strings.TrimSpace(v)
	switch strings.ToLower(v) {
	case "", "null", "nil", "none", "true", "false", "undefined", strings.ToLower(Placeholder), "<redacted>", "redacted":
		return false
	}
	if masked(v) || strings.HasPrefix(v, "${") || strings.HasPrefix(v, "{{") {
		return false
	}
	return true
}

// pathOfPwd reports the one value of a key named like a credential that is not one: PWD, the
// working directory, which an environment listing shows as a path.
func pathOfPwd(key, value string) bool {
	k := strings.ToLower(key)
	return (k == "pwd" || k == "oldpwd") && (strings.HasPrefix(value, "/") || strings.HasPrefix(value, "~"))
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

var builtinOnly = func() *Redactor {
	r, err := New(Config{Builtin: true})
	if err != nil {
		panic(err)
	}
	return r
}()

var current atomic.Pointer[Redactor]

func init() { current.Store(builtinOnly) }

// Default is the redactor of the process: the built-in rules until SetDefault replaces it with the
// configured one at startup.
func Default() *Redactor { return current.Load() }

// SetDefault makes r the redactor of the process (nil: the built-in rules).
func SetDefault(r *Redactor) {
	if r == nil {
		r = builtinOnly
	}
	current.Store(r)
}

// String masks s with the redactor of the process; for any package that stores or sends text it
// did not write (an evaluation export, a notice).
func String(s string) (string, int) { return Default().Redact(s) }

// masked reports a value already masked: only asterisks or bullets, or three or more x.
func masked(v string) bool {
	if strings.Trim(v, "*•") == "" {
		return true
	}
	return len(v) >= 3 && strings.Trim(v, "xX") == ""
}

// keyAt is the whole key whose credential word is s[from:to]: the word with the name characters
// before it (OLDPWD, db_password).
func keyAt(s string, from, to int) string {
	for from > 0 && keyByte(s[from-1]) {
		from--
	}
	return s[from:to]
}

func keyByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
}
