// Package redact masks credentials in text before it reaches a model or is stored: tool results,
// action output, what a page shows, alerts. The rules are generic shapes (a key that names a
// credential and its value, a bearer token, the password of a URL, a private key block, a JWT, the
// key formats of the common clouds and code hosts), never a particular system. A rule replaces only
// the secret, keeping the key name and what surrounds it, with Placeholder, and Redact counts what it
// replaced.
//
// The built-in rules are found from literal triggers (the word "password", "://", "-----BEGIN"…)
// with a cheap look at what surrounds each; only the rules a trigger stands for are then tried,
// anchored where the trigger says the match starts, on a bounded stretch. The cost follows the
// triggers, not the size of the text, and no input makes it quadratic. Patterns of one's own have
// no trigger and run once over the whole text. Trace IDs, hashes, UUIDs and plain numbers match no
// rule: hex and digits alone are never taken for a secret.
//
// The site chooses the rules in catalog.d/redaction/ (site.go): patterns of its own, built-in rules
// turned off. The package imports nothing of Picus but the catalog loader, so any package may use it
// (the agent engine, the action notices, the MCP server, workflows, an evaluation export).
package redact

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
)

// Placeholder is what a secret is replaced with.
const Placeholder = "[REDACTED]"

// quotedPlaceholder replaces a bare JSON value (a number, say), so the JSON stays valid.
const quotedPlaceholder = `"` + Placeholder + `"`

// Config chooses the rules: the built-in ones (Builtin, less those named in Disabled) and Patterns
// of one's own. A pattern replaces its first group when it has one, else all it matches; groups
// named s are replaced instead, as the built-in rules do.
// Names gives each pattern's name at the same index. Missing or blank names default to pattern_N.
type Config struct {
	Builtin  bool
	Disabled []string
	Patterns []string
	Names    []string
}

// Rule names of the built-in rules, as Config.Disabled takes them.
const (
	RuleKeyValue   = "key_value"    // password=…, "api_key": "…", <password>…<, --password …, YAML blocks
	RuleBearer     = "bearer"       // Bearer … anywhere
	RuleURLPass    = "url_password" // scheme://user:pass@host, scheme://:pass@host
	RulePrivateKey = "private_key"  // PEM private key blocks, also base64-encoded as Kubernetes keeps them
	RuleJWT        = "jwt"          // eyJ….eyJ….sig
	RuleCloudKey   = "cloud_key"    // AKIA…, ghp_…, xoxb-…, AIza…, LTAI…, AKID…, sk-…, glpat-…
)

// BuiltinRules lists the names of the built-in rules.
func BuiltinRules() []string {
	return []string{RuleKeyValue, RuleBearer, RuleURLPass, RulePrivateKey, RuleJWT, RuleCloudKey}
}

// credentialWords end a key that names a credential. The key may have a prefix (db_password,
// X-Api-Key, client_secret, tls.key) but must end there: max_tokens, secretName or sort_key do not;
// a dotted .key only after a name that says what key it is (tls.key, not routing.key).
// pass, auth and sig count alone or after a separator only (DB_PASS, &sig=), never inside a word
// (bypass, oauth, signal).
const credentialWords = `(?:password|passwd|pwd|passphrase|secret|secret[_\-]?key|token|api[_\-]?key|access[_\-]?key|account[_\-]?key` +
	`|(?:encryption|signing|master|ssh|client)[_\-]?key|private[_\-]?key|key[_\-]data|authorization|credentials?|cookie)`

// A dotted .key counts only after a name that says what key it is (tls.key, not routing.key).
const keyAlternatives = `[A-Za-z0-9_.\-]{0,64}` + credentialWords + `|[A-Za-z0-9_.\-]{0,64}[_.\-](?:pass|auth)` +
	`|(?:[A-Za-z0-9_\-]{0,48}[_.\-])?(?:tls|ssl|ssh|client|server|private|signing)\.key|pass|auth|sig`

const keyName = `(?P<k>` + keyAlternatives + `)`

// value is what follows a key and its separator: quoted (a quote left open runs to the end of the
// line), a header with its scheme, a YAML block (masked line by line, see blockLines), or bare.
const value = `(?:` +
	`\\"(?P<s>(?:[^"\\\n]|\\[^"\n])*)(?:\\")?` + // an escaped quote inside a JSON string
	`|"(?:(?:Bearer|Basic|Digest|Token)[ \t]+)?(?P<s>(?:[^"\\\n]|\\.)*)"?` + // the scheme of a header stays
	`|'(?P<s>[^'\n]*)'?` +
	`|(?:Bearer|Basic|Digest|Token)[ \t]+(?P<s>[^\s"',;}\]]+)` +
	`|(?P<blk>[|>][-+]?[0-9]?)[ \t]*(?:\r?\n|\z)` +
	`|(?P<b>[^\s"',;&}\]\\{\[|>][^\s"',;&}\]\\]*))` // not an object or list: its own keys are looked at

// A builtin is one expression of a rule, with the triggers that may start it.
type builtin struct {
	rule     string
	expr     string
	triggers []trigger
	check    func(value string) bool // a match whose value fails it is not a secret; nil: all are
	// keyed: the key is found and checked against keyRe apart, and expr matches what follows it.
	keyed bool
}

// keyRe is the whole of a key that names a credential.
var keyRe = regexp.MustCompile(`^(?i:` + keyAlternatives + `)$`)

// A trigger is a lower-case literal one of which every match of an expression holds near its start,
// with a cheap test of what is around it and where the match then starts.
type trigger struct {
	word  string
	ok    func(lower string, p int) bool // p: where word starts in lower; nil: always
	start func(lower string, p int) int  // nil: at p
}

var keyTriggerWords = []string{"pass", "pwd", "secret", "token", "key", "auth", "credential", "cookie", "sig"}

func keyTriggers(ok func(string, int) bool, start func(string, int) int) []trigger {
	ts := make([]trigger, len(keyTriggerWords))
	for i, w := range keyTriggerWords {
		ts[i] = trigger{w, ok, start}
	}
	return ts
}

func wordTriggers(words ...string) []trigger {
	ts := make([]trigger, len(words))
	for i, w := range words {
		ts[i] = trigger{w, wordStart, nil}
	}
	return ts
}

var builtins = []builtin{
	// key: value, key=value, "key": "value", 'key' => 'value', key: |\n  block
	{RuleKeyValue, `(?i)(?:\\?["'])?[ \t]*(?:=>|[:=])[ \t]*\[?[ \t]*` + value, keyTriggers(keyFollows, nil), nil, true},
	// <password>value</password>
	{RuleKeyValue, `(?i)<` + keyName + `>(?P<s>[^<\n]+)</`, keyTriggers(xmlFollows, xmlStart), nil, false},
	// --password value, --password "value", --password 'value' (a command line)
	{RuleKeyValue, `(?i)--` + keyName + `[ \t]+(?:"(?P<s>(?:[^"\\\n]|\\.)*)"?|'(?P<s>[^'\n]*)'?|(?P<s>[^\s\-"'][^\s"']*))`, keyTriggers(flagFollows, flagStart), nil, false},
	// requirepass value (a configuration file of a key-value store)
	{RuleKeyValue, `(?i)(?:requirepass|masterauth)[ \t]+(?P<s>[^\s"']+)`, wordTriggers("requirepass", "masterauth"), nil, false},
	// An environment variable as a container spec lists it: {"name":"DB_PASSWORD","value":"…"},
	// or name: DB_PASSWORD / value: … in YAML.
	{RuleKeyValue, `(?i)(?:"name"[ \t]*:[ \t]*"` + keyName + `"[ \t]*,[ \t]*"value"[ \t]*:[ \t]*"(?P<s>[^"\n]*)"` +
		`|name:[ \t]*["']?` + keyName + `["']?[ \t]*\r?\n[ \t]*value:[ \t]*["']?(?P<s>[^\s"']+))`, keyTriggers(nameFollows, nameStart), nil, false},
	// A user and password given on a command line: curl -u user:pass (also quoted), mysql -ppass.
	{RuleKeyValue, `(?:-u|--user)[ \t=]+(?:"[^\s:"]+:(?P<s>(?:[^"\\\n]|\\.)*)"?|'[^\s:']+:(?P<s>[^'\n]*)'?|[^\s:'"]+:(?P<s>[^\s'"]+))`, []trigger{{"-u ", spaceBefore, nil}, {"--user", spaceBefore, nil}}, nil, false},
	{RuleKeyValue, `(?:mysql|mysqldump|mysqladmin)[^\n]{0,200}?[ \t]-p(?P<s>[^\s'"]+)`, wordTriggers("mysql"), nil, false},
	{RuleBearer, `(?i)bearer[ \t]+(?P<s>[A-Za-z0-9\-._~+/]{8,}=*)`, wordTriggers("bearer"), tokenLike, false},
	// The user may be empty (redis://:pass@host).
	{RuleURLPass, `[A-Za-z][A-Za-z0-9+.\-]*://[^\s:/@"'<>]*:(?P<s>[^\s@/"'<>]+)@`, []trigger{{"://", userinfoFollows, schemeStart}}, nil, false},
	{RulePrivateKey, `-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?P<s>[\s\S]*?)(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`,
		[]trigger{{"-----begin", privateKeyFollows, nil}}, nil, false},
	// The same block base64-encoded, as Kubernetes secrets and kubeconfig keep it.
	// Folded over lines (base64 wraps at 76 columns), every line of it.
	{RulePrivateKey, `LS0tLS1CRUdJTi[A-Za-z0-9+/]{16,}={0,2}(?:\r?\n[ \t]*[A-Za-z0-9+/]{16,}={0,2})*`, wordTriggers("ls0tls1crudjti"), encodedPrivateKey, false},
	{RuleJWT, `eyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`, wordTriggers("eyj"), nil, false},
	{RuleCloudKey, `(?:` +
		`(?:AKIA|ASIA)[0-9A-Z]{16}` + // AWS access key id
		`|gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{40,}` + // GitHub
		`|glpat-[0-9A-Za-z_\-]{20,}` + // GitLab
		`|xox[abprs]-[A-Za-z0-9\-]{10,}` + // Slack
		`|AIza[0-9A-Za-z\-_]{35}` + // Google API key
		`|LTAI[0-9A-Za-z]{12,20}` + // Alibaba Cloud AccessKey ID
		`|AKID[0-9A-Za-z]{13,40}` + // Tencent Cloud SecretId
		// Model service API keys: a dash only after a known kind, so host and pod names
		// starting with sk- are not taken.
		`|sk-(?:(?:ant|proj|svcacct)-[A-Za-z0-9_\-]{20,}|[A-Za-z0-9]{20,})` +
		`|(?:sk|rk)_live_[0-9A-Za-z]{16,}` + // payment service live keys
		`)\b`,
		wordTriggers("akia", "asia", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "xox", "aiza", "ltai", "akid", "sk-", "sk_live_", "rk_live_"), nil, false},
}

// windowAfter bounds the stretch a match is tried on; a value that runs past it is masked to its
// end all the same (extend).
const windowAfter = 4 << 10

// rule is one compiled expression.
type rule struct {
	name     string
	re       *regexp.Regexp // anchored for a built-in rule
	triggers []trigger      // none: re runs over the whole text
	secret   []int          // groups to replace; none: the whole match
	bare     int            // the bare value group, 0 when none
	block    int            // the YAML block marker group, 0 when none
	key      int            // the key group, 0 when none
	check    func(string) bool
	keyRe    *regexp.Regexp // set when the key is checked apart (builtin.keyed)
}

// Redactor masks what its rules match. The zero value and nil mask nothing.
type Redactor struct {
	rules []rule
	// words are the trigger words of the built-in rules; first[c] lists those starting with byte c
	// and byWord the rules of each, so the text is scanned for all of them in one pass.
	words  []string
	first  [256][]int
	byWord map[string][]int
	// containers: the key_value rule is on, so a credential key masks a list or an object under it whole.
	containers bool
}

// New builds the redactor cfg describes. An unknown rule name or a pattern that does not compile
// is an error naming it.
func New(cfg Config) (*Redactor, error) {
	known := BuiltinRules()
	for _, name := range cfg.Disabled {
		if !slices.Contains(known, name) {
			return nil, fmt.Errorf("redaction: unknown built-in rule %q (known: %s)", name, strings.Join(known, ", "))
		}
	}
	r := &Redactor{byWord: map[string][]int{}}
	if cfg.Builtin {
		for _, b := range builtins {
			if slices.Contains(cfg.Disabled, b.rule) {
				continue
			}
			re := regexp.MustCompile(`^(?:` + b.expr + `)`)
			ru := groups(rule{name: b.rule, re: re, triggers: b.triggers, check: b.check}, false)
			if b.keyed {
				ru.keyRe = keyRe
				r.containers = true
			}
			r.addTriggered(ru)
		}
	}
	for i, p := range cfg.Patterns {
		if strings.TrimSpace(p) == "" {
			continue
		}
		var name string
		if i < len(cfg.Names) && strings.TrimSpace(cfg.Names[i]) != "" {
			name = cfg.Names[i]
		}
		re, err := compilePattern(p)
		if err != nil {
			if name != "" {
				return nil, fmt.Errorf("redaction: pattern %q: %w", name, err)
			}
			return nil, fmt.Errorf("redaction: pattern %d: %w", i+1, err)
		}
		if name == "" {
			name = fmt.Sprintf("pattern_%d", i+1)
		}
		r.rules = append(r.rules, groups(rule{name: name, re: re}, true))
	}
	return r, nil
}

func (r *Redactor) addTriggered(ru rule) {
	r.rules = append(r.rules, ru)
	for _, t := range ru.triggers {
		if _, seen := r.byWord[t.word]; !seen {
			r.first[t.word[0]] = append(r.first[t.word[0]], len(r.words))
			r.words = append(r.words, t.word)
		}
		r.byWord[t.word] = append(r.byWord[t.word], len(r.rules)-1)
	}
}

// Rules lists the names of the rules r applies, built-in ones once each, in order.
func (r *Redactor) Rules() []string {
	if r == nil {
		return nil
	}
	var names []string
	for _, ru := range r.rules {
		if ru.triggers != nil && slices.Contains(names, ru.name) {
			continue
		}
		names = append(names, ru.name)
	}
	return names
}

// compilePattern compiles a pattern of one's own.
func compilePattern(p string) (*regexp.Regexp, error) {
	if strings.TrimSpace(p) == "" {
		return nil, fmt.Errorf("正则不能为空")
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return nil, fmt.Errorf("正则 %q 编译不过：%w", p, err)
	}
	return re, nil
}

// groups finds the named groups of ru: s (and b, the bare value) are replaced, blk marks a YAML
// block, k is the key. A custom pattern without them has its first group replaced.
func groups(ru rule, custom bool) rule {
	for g, name := range ru.re.SubexpNames() {
		switch name {
		case "s":
			ru.secret = append(ru.secret, g)
		case "b":
			ru.secret, ru.bare = append(ru.secret, g), g
		case "blk":
			ru.block = g
		case "k":
			ru.key = g
		}
	}
	if custom && len(ru.secret) == 0 && ru.re.NumSubexp() > 0 {
		ru.secret = []int{1}
	}
	return ru
}

// span is a stretch of the text to replace, and with what.
type span struct {
	from, to int
	with     string
}

type sourceKey struct{}

// WithSource enables source masking on an internal code read using the agent's process redactor.
func WithSource(ctx context.Context) context.Context {
	return context.WithValue(ctx, sourceKey{}, Default())
}

// Source applies the same rules as Redact while preserving line endings and byte offsets.
func Source(ctx context.Context, s string) string {
	r, _ := ctx.Value(sourceKey{}).(*Redactor)
	masked, _ := r.redact(s, true)
	return masked
}

func sourceMask(s string) string {
	mask := []byte(s)
	for i, b := range mask {
		if b != '\r' && b != '\n' {
			mask[i] = '*'
		}
	}
	return string(mask)
}

// maskCredentialContainers replaces non-empty objects and arrays under credential keys.
func maskCredentialContainers(s string, source bool, record func(start, end int)) (string, int) {
	trimmed := strings.TrimSpace(s)
	if !(strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) || !json.Valid([]byte(s)) {
		return s, 0
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var rebuilt bytes.Buffer
	last, n := 0, 0
	var walk func(key string, insideMask bool)
	walk = func(key string, insideMask bool) {
		tok, _ := dec.Token()
		delim, ok := tok.(json.Delim)
		if !ok {
			return
		}
		start := int(dec.InputOffset()) - 1
		replace := !insideMask && dec.More() && keyRe.MatchString(key)
		for dec.More() {
			var childKey string
			if delim == '{' {
				name, _ := dec.Token()
				childKey = name.(string)
			}
			walk(childKey, insideMask || replace)
		}
		_, _ = dec.Token()
		if replace {
			// Copy the original spelling of untouched tokens for the text rules that follow.
			rebuilt.WriteString(s[last:start])
			last = int(dec.InputOffset())
			if record != nil {
				record(start, last)
			}
			if source {
				rebuilt.WriteString(sourceMask(s[start:last]))
			} else {
				rebuilt.WriteString(quotedPlaceholder)
			}
			n++
		}
	}
	walk("", false)
	if n == 0 {
		return s, 0
	}
	rebuilt.WriteString(s[last:])
	return rebuilt.String(), n
}

// Redact returns s with every secret replaced by Placeholder, and how many it replaced.
func (r *Redactor) Redact(s string) (string, int) {
	return r.redact(s, false)
}

func (r *Redactor) redact(s string, source bool) (string, int) {
	if r == nil || len(r.rules) == 0 || s == "" {
		return s, 0
	}
	n0 := 0
	if r.containers {
		s, n0 = maskCredentialContainers(s, source, nil)
	}
	spans := r.findSpans(s)
	if len(spans) == 0 {
		return s, n0
	}
	// Rules may overlap: what any of them would replace is replaced, in one piece.
	merged := mergeSpans(spans)
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, sp := range merged {
		b.WriteString(s[last:sp.from])
		if source {
			b.WriteString(sourceMask(s[sp.from:sp.to]))
		} else {
			b.WriteString(sp.with)
		}
		last = sp.to
	}
	b.WriteString(s[last:])
	return b.String(), n0 + len(merged)
}

func (r *Redactor) findSpans(s string) []span {
	var spans []span
	if len(r.words) > 0 {
		spans = r.triggered(s, spans)
	}
	for i := range r.rules {
		if r.rules[i].triggers == nil {
			for _, m := range r.rules[i].re.FindAllStringSubmatchIndex(s, -1) {
				spans, _ = r.rules[i].collect(s, 0, len(s), m, -1, -1, spans)
			}
		}
	}
	return spans
}

func mergeSpans(spans []span) []span {
	if len(spans) == 0 {
		return spans
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	merged := spans[:1]
	for _, sp := range spans[1:] {
		last := &merged[len(merged)-1]
		if sp.from < last.to {
			last.to = max(last.to, sp.to)
			continue
		}
		merged = append(merged, sp)
	}
	return merged
}

// triggered finds the spans of the built-in rules: each is tried where one of its triggers says it
// starts, anchored, once per start.
func (r *Redactor) triggered(s string, spans []span) []span {
	lower := asciiLower(s)
	var ends []int // where the "-----end" markers are, found once when first needed
	endsFound := false
	type candidate struct{ start, end, rule, key0, key1 int }
	var cs []candidate
	for p := 0; p < len(lower); p++ {
		for _, wi := range r.first[lower[p]] {
			word := r.words[wi]
			if !strings.HasPrefix(lower[p:], word) {
				continue
			}
			for _, ri := range r.byWord[word] {
				ru := &r.rules[ri]
				t := ru.triggerOf(word)
				if t.ok != nil && !t.ok(lower, p) {
					continue
				}
				c := candidate{start: p, rule: ri, key0: -1, key1: -1}
				if t.start != nil {
					c.start = t.start(lower, p)
				}
				if ru.keyRe != nil {
					// The key is checked here on its own; the expression starts after it.
					c.key0, c.key1 = keyStart(lower, p), keyEnd(lower, p)
					if !ru.keyRe.MatchString(lower[c.key0:c.key1]) {
						continue
					}
					c.start = c.key1
				}
				c.end = min(len(s), c.start+windowAfter)
				if word == "-----begin" {
					if !endsFound {
						ends, endsFound = markerEnds(lower), true
					}
					c.end = len(s)
					if k := sort.SearchInts(ends, p); k < len(ends) {
						c.end = min(len(s), ends[k]+64)
					}
				}
				cs = append(cs, c)
			}
		}
	}
	slices.SortFunc(cs, func(a, b candidate) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.rule - b.rule
	})
	cs = slices.Compact(cs)
	covered := 0
	for _, c := range cs {
		if c.start < covered {
			continue
		}
		ru := &r.rules[c.rule]
		m := ru.re.FindStringSubmatchIndex(s[c.start:c.end])
		if m == nil {
			continue
		}
		// What a match took up, masked or found not to be a secret (a path, a reference), is not
		// tried again from the triggers inside it: each byte is read by the expressions about once.
		spans, covered = ru.collect(s, c.start, c.end, m, c.key0, c.key1, spans)
	}
	return spans
}

// triggerOf is the trigger of ru for word.
func (ru *rule) triggerOf(word string) trigger {
	for _, t := range ru.triggers {
		if t.word == word {
			return t
		}
	}
	return trigger{word: word}
}

// collect adds the spans to replace of match m, found in s[from:end]; key0:key1 is the key when the
// rule checked it apart (-1: the key group of m, if any). consumed is where what the match took up
// ends, its values run on to their own end included, whether they were masked or not.
func (ru *rule) collect(s string, from, end int, m []int, key0, key1 int, out []span) (_ []span, consumed int) {
	consumed = from + m[1]
	if key0 < 0 && ru.key > 0 && m[2*ru.key] >= 0 {
		key0, key1 = from+m[2*ru.key], from+m[2*ru.key+1]
	}
	if ru.block > 0 && m[2*ru.block] >= 0 {
		// key: |  — the secret is the block of lines indented deeper than the key (the key's
		// column, so "- password: |" in a list counts from the key, not the dash).
		lineStart := strings.LastIndexByte(s[:from], '\n') + 1
		indent := indentOf(s[lineStart:])
		if key0 >= lineStart {
			indent = key0 - lineStart
		}
		if a, b := blockLines(s, from+m[1], indent); a < b {
			out = append(out, span{a, b, Placeholder})
			consumed = max(consumed, b)
		}
		return out, consumed
	}
	key := ""
	if key0 >= 0 {
		key = strings.ToLower(s[key0:key1])
	}
	found := []span{{from + m[0], from + m[1], Placeholder}}
	if len(ru.secret) > 0 {
		found = found[:0]
		for _, g := range ru.secret {
			if m[2*g] < 0 {
				continue
			}
			sp := span{from + m[2*g], from + m[2*g+1], Placeholder}
			if g == ru.bare && cookieHeader(s, key, key1) {
				sp.to = headerEnd(s, sp.from)
			}
			if g == ru.bare && jsonKey(s, key0, key1, sp.from) {
				sp.with = quotedPlaceholder
			}
			found = append(found, sp)
		}
	}
	for _, sp := range found {
		// A value cut by the end of the stretch it was tried on runs on to its own end: a quoted one
		// to its closing quote, a bare one to the first separator.
		if sp.to == end && end < len(s) {
			if sp.from > 0 && (s[sp.from-1] == '"' || s[sp.from-1] == '\'') {
				sp.to = quotedEnd(s, end, s[sp.from-1])
			} else {
				sp.to = valueEnd(s, end)
			}
		}
		consumed = max(consumed, sp.to)
		v := s[sp.from:sp.to]
		if !secretLike(v) || ru.check != nil && !ru.check(v) || notASecret(s, key, key0, sp.from, v) {
			continue
		}
		out = append(out, sp)
	}
	return out, consumed
}

// quotedEnd is where a quoted value that runs past i closes: its closing quote or the end of the
// line. Only double-quoted values have backslash escapes.
func quotedEnd(s string, i int, quote byte) int {
	for ; i < len(s); i++ {
		if s[i] == quote || s[i] == '\n' {
			return i
		}
		if quote == '"' && s[i] == '\\' {
			i++
		}
	}
	return len(s)
}

// cookieHeader reports a Cookie or Set-Cookie header (the key right before its colon, not a quoted
// key): its value is all of the cookies, to the end of the header.
func cookieHeader(s, key string, key1 int) bool {
	return (key == "cookie" || key == "set-cookie") && key1 < len(s) && s[key1] == ':'
}

// headerEnd is where a header value ends: a line break, or a quote or backslash that closes the
// argument or string the header is written in.
func headerEnd(s string, i int) int {
	if j := strings.IndexAny(s[i:], "\r\n\"'\\"); j >= 0 {
		return i + j
	}
	return len(s)
}

// jsonKey reports a key (k0:k1) written in double quotes and followed by a colon, as JSON has it:
// its bare value (a number, say), starting at at, is replaced by a quoted placeholder so the JSON
// stays valid.
func jsonKey(s string, k0, k1, at int) bool {
	return k0 > 0 && s[k0-1] == '"' && k1 < at && s[k1] == '"' && strings.Contains(s[k1:at], ":")
}

// valueEnd is where a value that starts before i ends: at the first quote, separator or space.
func valueEnd(s string, i int) int {
	if j := strings.IndexAny(s[i:], "\"'\n\r\t ,;&}]<"); j >= 0 {
		return i + j
	}
	return len(s)
}

// blockLines is the YAML block after from: the lines indented deeper than the key's (indent), as
// one stretch without the leading spaces of the first and the newline of the last.
func blockLines(s string, from, indent int) (int, int) {
	start, end := -1, -1
	for i := from; i < len(s); {
		next := strings.IndexByte(s[i:], '\n')
		line := s[i:]
		if next >= 0 {
			line = s[i : i+next]
		}
		if strings.TrimSpace(line) != "" {
			if indentOf(line) <= indent {
				break
			}
			if start < 0 {
				start = i + indentOf(line)
			}
			end = i + len(strings.TrimRight(line, "\r"))
		}
		if next < 0 {
			break
		}
		i += next + 1
	}
	return start, end
}

// indentOf counts the spaces and tabs a line starts with.
func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

// markerEnds are where the "-----end" markers of lower are, in order.
func markerEnds(lower string) []int {
	var ends []int
	for i := 0; ; {
		j := strings.Index(lower[i:], "-----end")
		if j < 0 {
			return ends
		}
		ends = append(ends, i+j)
		i += j + len("-----end")
	}
}

// keyFollows: the word ends a key (more name characters, then a quote, spaces and : = or =>).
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

// keyStart is where the key a credential word is in begins (db_password, X-Api-Key), at most 64
// characters back, as far as the expressions look.
func keyStart(lower string, p int) int {
	for floor := max(0, p-64); p > floor && keyByte(lower[p-1]); {
		p--
	}
	return p
}

// keyEnd is where the key a credential word is in ends, at most 64 characters on.
func keyEnd(lower string, p int) int {
	for ceil := min(len(lower), p+64); p < ceil && keyByte(lower[p]); {
		p++
	}
	return p
}

// xmlFollows: the word ends the name of an element opened just before it.
func xmlFollows(lower string, p int) bool {
	k := keyStart(lower, p)
	i := p
	for i < len(lower) && i < p+64 && keyByte(lower[i]) {
		i++
	}
	return k > 0 && lower[k-1] == '<' && i < len(lower) && lower[i] == '>'
}

func xmlStart(lower string, p int) int { return keyStart(lower, p) - 1 }

// flagFollows: the word ends a command-line flag (--password) given its value after a space.
func flagFollows(lower string, p int) bool {
	i := p
	for i < len(lower) && i < p+64 && keyByte(lower[i]) {
		i++
	}
	return strings.HasPrefix(lower[flagStart(lower, p):], "--") && i < len(lower) && (lower[i] == ' ' || lower[i] == '\t')
}

// flagStart is where the dashes of the flag the word is in begin (the name scanned back over takes
// them in, as - is a name character).
func flagStart(lower string, p int) int {
	k := keyStart(lower, p)
	for k < p && lower[k] == '-' {
		k++
	}
	return max(0, k-2)
}

// userinfoFollows: an @ comes before the end of the authority of the URL, within the window the
// expression is tried on. Each :// has its own /, so scans of adjacent triggers do not overlap:
// the total cost is linear.
func userinfoFollows(lower string, p int) bool {
	for i, end := p+3, min(len(lower), p+windowAfter); i < end; i++ {
		switch lower[i] {
		case '@':
			return true
		case '/', ' ', '\t', '\n', '"', '\'', '<', '>':
			return false
		}
	}
	return false
}

// schemeStart is where the scheme of the URL whose "://" is at p begins.
func schemeStart(lower string, p int) int {
	for p > 0 && (lower[p-1] >= 'a' && lower[p-1] <= 'z' || lower[p-1] >= '0' && lower[p-1] <= '9' || lower[p-1] == '+' || lower[p-1] == '.' || lower[p-1] == '-') {
		p--
	}
	return p
}

// privateKeyFollows: the marker opens a private key.
func privateKeyFollows(lower string, p int) bool {
	head := lower[p:min(len(lower), p+64)]
	end := strings.Index(head[len("-----begin"):], "-----")
	return end >= 0 && strings.Contains(head[:len("-----begin")+end], "private key")
}

// wordStart: the word does not continue one before it.
func wordStart(lower string, p int) bool {
	return p == 0 || !(lower[p-1] >= 'a' && lower[p-1] <= 'z' || lower[p-1] >= '0' && lower[p-1] <= '9' || lower[p-1] == '_')
}

// tokenLike: a bearer token has a digit or punctuation in it, or is long; "Bearer authentication
// failed" names none.
func tokenLike(v string) bool {
	return len(v) >= 16 || strings.ContainsAny(v, "0123456789._-/+")
}

// encodedPrivateKey: base64 whose start decodes to a private key marker.
func encodedPrivateKey(v string) bool {
	head := v[:min(len(v), 64)]
	head = head[:len(head)/4*4]
	decoded, err := base64.StdEncoding.DecodeString(head)
	return err == nil && strings.Contains(string(decoded), "PRIVATE KEY")
}

// pagingTokenKeys are complete paging-token key names, without underscores or dashes.
var pagingTokenKeys = []string{"nexttoken", "nextpagetoken", "pagetoken", "continuationtoken", "synctoken", "resumetoken"}

// statusWords are explicit status values for pass, auth and sig.
var statusWords = []string{"ok", "yes", "no", "on", "off", "enabled", "disabled", "success", "failed"}

// notASecret reports the values of credential-named keys that are not credentials: PWD (the working
// directory), paging tokens with complete key names, a secret's name as a metric label has it
// (secret="db-credentials" in {…}), and only counts or status words for pass, auth and sig.
// key0 is where the key starts in s and at where the value does.
func notASecret(s, key string, key0, at int, v string) bool {
	switch {
	case key == "pwd" || key == "oldpwd":
		return strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~")
	case strings.HasSuffix(key, "token"):
		return slices.Contains(pagingTokenKeys, strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), "-", ""))
	case key == "secret":
		return labelValue(s, key0, at) && resourceName(v)
	case key == "pass" || key == "auth" || key == "sig":
		return strings.Trim(v, "0123456789") == "" || slices.Contains(statusWords, strings.ToLower(v))
	}
	return false
}

// labelValue reports a value written as a label of a metric: key="value" opened by { or , .
func labelValue(s string, key0, at int) bool {
	if key0 <= 0 || at < 2 || s[at-2:at] != `="` {
		return false
	}
	before := strings.TrimRight(s[:key0], " ")
	return strings.HasSuffix(before, "{") || strings.HasSuffix(before, ",")
}

// resourceName: lower-case words joined by dashes, as names of resources are, with at least one
// letter beyond the hex digits, so a UUID or a hex string is never taken for one.
func resourceName(v string) bool {
	if !strings.Contains(v, "-") || strings.HasPrefix(v, "-") || strings.HasSuffix(v, "-") {
		return false
	}
	word := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
		word = word || c >= 'g' && c <= 'z'
	}
	return word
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
	case "", "null", "nil", "none", "true", "false", "undefined", strings.ToLower(Placeholder), strings.ToLower(quotedPlaceholder), "<redacted>", "redacted":
		return false
	}
	if masked(v) || strings.HasPrefix(v, "${") || strings.HasPrefix(v, "{{") {
		return false
	}
	return true
}

// masked reports a value already masked: only asterisks or bullets, or three or more x.
func masked(v string) bool {
	if strings.Trim(v, "*•") == "" {
		return true
	}
	return len(v) >= 3 && strings.Trim(v, "xX") == ""
}

func keyByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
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

// Default is the redactor of the process: the built-in rules until catalog.Activate replaces it, at
// startup, with the one catalog.d/redaction/ describes.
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

// A final label starting with a letter distinguishes email domains from user@IPv4 endpoints.
var evidenceEmail = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@(?:[a-z0-9\-]+\.)+[a-z][a-z0-9\-]*\b`)

// EvidenceText masks credentials and email addresses in event messages and logs, retaining IPs
// as evidence for diagnosis.
func EvidenceText(s string) string {
	s, _ = String(s)
	return evidenceEmail.ReplaceAllString(s, Placeholder)
}

// nameFollows: the word is in the name of an environment variable whose value comes next
// ("name":"DB_PASSWORD","value":… or name: DB_PASSWORD then value: on the next line).
func nameFollows(lower string, p int) bool {
	k := keyStart(lower, p)
	before := strings.TrimRight(lower[:k], " \t\"'")
	return strings.HasSuffix(strings.TrimRight(strings.TrimSuffix(before, ":"), " \t\""), "name") && strings.HasSuffix(before, ":")
}

// nameStart is where the name of the environment variable the word is in is introduced: at
// "name" (with its opening quote in JSON).
func nameStart(lower string, p int) int {
	before := lower[:keyStart(lower, p)]
	i := strings.LastIndex(before, "name")
	if i > 0 && lower[i-1] == '"' {
		i--
	}
	return max(i, 0)
}

// spaceBefore: the word starts the text or follows a space, as a command-line flag does.
func spaceBefore(lower string, p int) bool {
	return p == 0 || lower[p-1] == ' ' || lower[p-1] == '\t'
}
