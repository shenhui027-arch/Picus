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
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"picus/internal/edgeproto"
)

// secEnv is where the checks look: the machine, or a sample directory in tests.
type secEnv struct {
	root string
	proc string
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
		env = &secEnv{root: env.root, proc: env.proc, run: env.run, now: func() time.Time { return at }}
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
			if checkCtx.Err() == nil {
				out = check(checkCtx, env, p)
			}
			if checkCtx.Err() != nil {
				out.State = edgeproto.SecurityFailed
				if len(out.Items) != 0 {
					out.State = edgeproto.SecurityDegraded
				}
				out.Detail = "timeout"
			}
		}
		result.Checks[i] = finishSecurityCheck(id, start, out)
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

func finishSecurityCheck(id string, start time.Time, out edgeproto.SecurityCheck) edgeproto.SecurityCheck {
	out.ID = id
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
