package edge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

// secEnv is where the checks look: the machine, or a sample directory in tests.
type secEnv struct {
	root         string
	proc         string
	rootFallback bool
	// run returns the combined output of a fixed program; nil means no program can be run.
	run func(ctx context.Context, argv []string) ([]byte, error)
	now func() time.Time

	cache sync.Map

	accountsOnce      sync.Once
	accounts          []secAccount
	accountsErr       error
	accountsTruncated bool

	configOnce sync.Once
	config     secConfig

	sshVersionOnce sync.Once
	sshVersion     string
	sshRootDefault string

	authOnce  sync.Once
	authCheck edgeproto.SecurityCheck
	auth      map[netip.Addr]*secAuthAddress
}

type secOnce[T any] struct {
	once  sync.Once
	value T
}

// secCached runs load once per scan for key and shares its result among the rules of that scan.
// Concurrent callers of one key wait for the first.
func secCached[T any](e *secEnv, key string, load func() T) T {
	entry, _ := e.cache.LoadOrStore(key, &secOnce[T]{})
	cached := entry.(*secOnce[T])
	cached.once.Do(func() { cached.value = load() })
	return cached.value
}

// secSocket is one TCP socket from a /proc net table.
type secSocket struct {
	Local, Remote netip.AddrPort
	Listen        bool
	Established   bool
	Inode         string
}

type secCheckFunc func(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck

// securityChecks is every rule this Edge implements, by rule ID (package hostrules).
var securityChecks = mergeSecChecks(secSecurityChecks, secFaultChecks, secAnomalyChecks, secMalwareChecks)

func mergeSecChecks(groups ...map[string]secCheckFunc) map[string]secCheckFunc {
	checks := make(map[string]secCheckFunc)
	for _, group := range groups {
		for id, check := range group {
			if _, exists := checks[id]; exists {
				panic("duplicate security rule ID: " + id)
			}
			checks[id] = check
		}
	}
	return checks
}

const (
	securityDeadline    = 50 * time.Second // the whole scan
	securityCheckLimit  = 20 * time.Second // one check
	securityResultLimit = 768 << 10        // leave room for the tunnel response frame
)

var errSecOutputLimit = errors.New("security command output limit exceeded")

// Keep timed-out checks registered until their reads actually return.
var securityChecksRunning sync.Map

// securityScan answers security.scan on the machine.
func securityScan(ctx context.Context, raw json.RawMessage) (any, error) {
	var p *edgeproto.SecurityScanParams
	if json.Unmarshal(raw, &p) != nil || p == nil || len(p.Checks) > 64 {
		return nil, errors.New("invalid_request")
	}
	seen := make(map[string]bool, len(p.Checks))
	for _, id := range p.Checks {
		if seen[id] {
			return nil, errors.New("invalid_request")
		}
		seen[id] = true
	}
	if p.AuthWindowSeconds <= 0 {
		p.AuthWindowSeconds = 1800
	}
	p.AuthWindowSeconds = min(p.AuthWindowSeconds, edgeproto.MaxSecurityAuthWindow)
	return runSecurityScan(ctx, machineSecEnv(), *p), nil
}

// runSecurityScan runs the named checks against env; a nil env is a machine the checks do not apply to.
func runSecurityScan(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityScanResult {
	ctx, cancel := context.WithTimeout(ctx, securityDeadline)
	defer cancel()

	result := edgeproto.SecurityScanResult{Checks: make([]edgeproto.SecurityCheck, len(p.Checks))}
	now := time.Now
	if env != nil {
		if env.now != nil {
			now = env.now
		}
		result.Root = env.root
		if result.Root == "" {
			result.Root = "/"
		}
	}
	at := now()
	result.At = at.UTC()
	if env != nil {
		// Both log checks use the same window and each scan gets fresh read caches.
		env = &secEnv{
			root:         env.root,
			proc:         env.proc,
			rootFallback: env.rootFallback,
			run:          env.run,
			now:          func() time.Time { return at },
		}
	}

	each(len(p.Checks), func(i int) {
		start := time.Now()
		id := p.Checks[i]
		check, ok := securityChecks[id]
		var out edgeproto.SecurityCheck
		switch {
		case !ok:
			out.State = edgeproto.SecurityUnsupported
		case env == nil:
			out.State = edgeproto.SecurityNotApplicable
			out.Detail = "unsupported_os"
		default:
			checkCtx, cancel := context.WithTimeout(ctx, securityCheckLimit)
			defer cancel()
			if _, running := securityChecksRunning.LoadOrStore(id, struct{}{}); running {
				out.State, out.Detail = edgeproto.SecurityFailed, "still_running"
				break
			}
			if checkCtx.Err() != nil {
				securityChecksRunning.Delete(id)
				out.State, out.Detail = edgeproto.SecurityFailed, "timeout"
				break
			}
			// The worker can publish and exit even if the scan has already returned.
			done := make(chan edgeproto.SecurityCheck, 1)
			go func() {
				checked := check(checkCtx, env, p)
				securityChecksRunning.Delete(id)
				done <- checked
			}()
			select {
			case out = <-done:
			case <-checkCtx.Done():
			}
			if checkCtx.Err() != nil {
				out = edgeproto.SecurityCheck{State: edgeproto.SecurityFailed, Detail: "timeout"}
			}
		}
		result.Checks[i] = finishSecurityCheck(id, start, out, env)
	})
	for {
		data, err := json.Marshal(result)
		if err != nil || len(data) <= securityResultLimit {
			break
		}
		largest := -1
		for i, check := range result.Checks {
			if len(check.Items) > 0 && (largest == -1 || len(check.Items) > len(result.Checks[largest].Items)) {
				largest = i
			}
		}
		if largest == -1 {
			// An unsupported check ID comes from the request and can exceed the budget on its own.
			for i := range result.Checks {
				check := &result.Checks[i]
				if len(check.ID) > 512 {
					check.ID = secText(check.ID, 512)
					check.Truncated = true
				}
			}
			result.Root = secText(result.Root, edgeproto.MaxSecurityText)
			break
		}
		check := &result.Checks[largest]
		check.Items = check.Items[:len(check.Items)/2]
		check.Truncated = true
	}
	return result
}

func finishSecurityCheck(id string, start time.Time, out edgeproto.SecurityCheck, env *secEnv) edgeproto.SecurityCheck {
	out.ID = id
	if out.State == edgeproto.SecurityOK && env.hostRootMissing() {
		rule, _ := hostrules.Lookup(id)
		if rule.Source == hostrules.SourceFile || rule.Source == hostrules.SourceLog {
			out.State, out.Detail = edgeproto.SecurityDegraded, "no_host_root"
		}
	}
	out.Detail = secText(out.Detail, edgeproto.MaxSecurityText)
	out.Source = secText(out.Source, edgeproto.MaxSecurityText)
	if out.Items == nil {
		out.Items = []edgeproto.SecurityItem{}
	}
	for i := range out.Items {
		out.Items[i].Key = secText(out.Items[i].Key, 512)
	}
	slices.SortStableFunc(out.Items, func(a, b edgeproto.SecurityItem) int { return cmp.Compare(a.Key, b.Key) })
	out.Items = slices.CompactFunc(out.Items, func(a, b edgeproto.SecurityItem) bool { return a.Key == b.Key })
	if len(out.Items) > edgeproto.MaxSecurityItems {
		out.Items = out.Items[:edgeproto.MaxSecurityItems]
		out.Truncated = true
	}
	for i := range out.Items {
		item := &out.Items[i]
		item.Summary = secText(item.Summary, edgeproto.MaxSecurityText)
		item.Evidence = item.Evidence[:min(len(item.Evidence), edgeproto.MaxSecurityEvidenceLines)]
		for j, line := range item.Evidence {
			item.Evidence[j] = secText(line, edgeproto.MaxSecurityText)
		}
		for k, value := range item.Attrs {
			item.Attrs[k] = secText(value, edgeproto.MaxSecurityText)
		}
	}
	out.DurationMS = time.Since(start).Milliseconds()
	return out
}

func secText(s string, limit int) string {
	s = strings.ToValidUTF8(s[:min(len(s), limit)], "")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func (e *secEnv) path(p string) string { return e.root + p }

// hostRootMissing says the host's filesystem could not be reached through pid 1 and the Edge's
// own root stands in for it: what file rules see may not be the host's.
func (e *secEnv) hostRootMissing() bool { return e != nil && e.rootFallback }

// secHostHas says whether any of the host paths exists through env.path. It distinguishes a
// missing host tool from one the Edge cannot run in its own environment.
func secHostHas(e *secEnv, paths ...string) bool {
	for _, path := range paths {
		if _, err := os.Stat(e.path(path)); err == nil {
			return true
		}
	}
	return false
}

const (
	secCredentialKeyStart  = `(?:^|[\s"'$({\[,;&?])`
	secCredentialSeparator = `["']?[ \t]*[:=][ \t]*`
	secCredentialOption    = `(?:^|[\s;&|(])`
	secCredentialDouble    = `(?:\\.|[^"\\\r\n])*`
	secCredentialSingle    = `[^'\r\n]*`
	secCredentialQuoted    = `(")` + secCredentialDouble + `("?)|(')` + secCredentialSingle + `('?)`
	secCredentialWord      = `(?:\\.|[^\s"'\\;&|()])+`
	secCredentialConfig    = `(?:\\.|[^\s"'\\,;&|)}\]])+`
)

var (
	secCredentialHeader = regexp.MustCompile(`(` + secCredentialOption + `(?:--header(?:[ \t]+|=)|-H[ \t]*))` +
		`(?:("[ \t]*(?i:authorization)[ \t]*:[ \t]*)` + secCredentialDouble + `("?)|('[ \t]*(?i:authorization)[ \t]*:[ \t]*)` + secCredentialSingle + `('?))`)
	secCredentialUser = regexp.MustCompile(`(` + secCredentialOption + `(?:--user(?:[ \t]+|=)|-u[ \t]*))` +
		`(?:("[^":\r\n]*:)` + secCredentialDouble + `("?)|('[^':\r\n]*:)` + secCredentialSingle + `('?)|` +
		`([^\s:"'\\;&|()]*:)(?:` + secCredentialQuoted + `|` + secCredentialWord + `))`)
	secCredentialURL  = regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/?@#"'<>]*:)[^\s/?@#"'<>]*(@)`)
	secCredentialFlag = regexp.MustCompile(`(?i)(` + secCredentialOption +
		`--(?:password|passwd|token|oauth2-bearer)(?:[ \t]+|=))(?:` + secCredentialQuoted + `|` + secCredentialWord + `)`)
	secCredentialAuthScheme = regexp.MustCompile(`(?i)(` + secCredentialKeyStart + `(?:authorization|auth)` +
		secCredentialSeparator + `)(?:basic|bearer|digest|token)[ \t]+` + secCredentialConfig)
	secCredentialAssignment = regexp.MustCompile(`(?i)(` + secCredentialKeyStart +
		`(?:pass|passwd|password|pwd|pass2|secret|token|apikey|api_key|auth|authorization|credential|bearer)` +
		secCredentialSeparator + `)(?:` + secCredentialQuoted + `|` + secCredentialConfig + `)`)
	secCredentialLong = regexp.MustCompile(`[A-Za-z0-9+/=_-]{32,}`)
)

// secRedact masks credential values in configuration and command lines.
func secRedact(line string) string {
	// Keep option names, usernames, and quotes around the replaced values.
	line = secCredentialHeader.ReplaceAllString(line, "$1$2$4***$3$5")
	line = secCredentialUser.ReplaceAllString(line, "${1}${2}${4}${6}${7}${9}***${3}${5}${8}${10}")
	line = secCredentialURL.ReplaceAllString(line, "$1***$2")
	line = secCredentialFlag.ReplaceAllString(line, "$1$2$4***$3$5")
	line = secCredentialAuthScheme.ReplaceAllString(line, "$1***")
	line = secCredentialAssignment.ReplaceAllString(line, "$1$2$4***$3$5")
	return secCredentialLong.ReplaceAllString(line, "***")
}

func secDetail(code, path string) string {
	if path == "" {
		return code
	}
	return code + ": " + path
}

func secOpenRegular(filename string) (*os.File, int64, error) {
	// Reject devices and pipes before opening, and confirm the opened file's type.
	st, err := os.Stat(filename)
	if err != nil {
		return nil, 0, err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, fs.ErrPermission
	}
	f, err := os.OpenFile(filename, os.O_RDONLY|secOpenFlags, 0)
	if err != nil {
		return nil, 0, err
	}
	st, err = f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, 0, fs.ErrPermission
	}
	return f, st.Size(), nil
}

func secReadLines(filename string, limit int64) ([]byte, bool, error) {
	f, size, err := secOpenRegular(filename)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	return data, size > limit, err
}

// secField keeps the original span so key options can be sliced without losing quotes or spacing.
func secField(s string, config bool) (field, rest string) {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	end := secUnquotedIndex(s, config, func(r rune) bool { return unicode.IsSpace(r) || (config && r == '#') })
	if end == len(s) || (config && s[end] == '#') {
		return s[:end], ""
	}
	return s[:end], s[end:]
}

func secUnquotedIndex(s string, singleQuotes bool, delimiter func(rune) bool) int {
	var quote rune
	escaped := false
	for i, r := range s {
		switch {
		case escaped:
			escaped = false
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' {
				escaped = true
			}
		case r == '"' || (singleQuotes && r == '\''):
			quote = r
		case delimiter(r):
			return i
		}
	}
	return len(s)
}
