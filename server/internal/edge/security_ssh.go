package edge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

const secSSHDConfigPath = "/etc/ssh/sshd_config"

var secOpenSSHVersion = regexp.MustCompile("OpenSSH_([0-9]+)\\.([0-9]+)")

type secConfig struct {
	values              map[string][2]string
	keyFiles            []string
	rootLoginSummary    string
	matchBlocks         bool
	matchAuthorizedKeys bool
	detail              string
	err                 error
}

func (e *secEnv) readSecConfig(ctx context.Context) secConfig {
	e.configOnce.Do(func() {
		e.config = e.parseSecConfig(ctx)
	})
	return e.config
}

func (e *secEnv) parseSecConfig(ctx context.Context) secConfig {
	config := secConfig{values: make(map[string][2]string)}
	recordIssue := func(reason, filename string) {
		if config.detail == "" {
			config.detail = secDetail(reason, filename)
		}
	}
	var readConfig func(string, int) error
	readConfig = func(filename string, depth int) error {
		data, truncated, err := secReadLines(e.path(filename), 1<<20)
		if err != nil {
			return err
		}
		if truncated {
			recordIssue("truncated", filename)
		}
		lineNumber := 0
		inMatch := false
		for line := range strings.SplitSeq(string(data), "\n") {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lineNumber++
			text := strings.TrimSpace(line)
			end := strings.IndexAny(text, " \t=#")
			if end < 0 {
				end = len(text)
			}
			key := strings.ToLower(text[:end])
			if inMatch {
				if key == "authorizedkeysfile" || key == "authorizedkeyscommand" {
					config.matchAuthorizedKeys = true
				}
				continue
			}
			args := strings.TrimSpace(text[end:])
			args = strings.TrimPrefix(args, "=")
			switch key {
			case "match":
				inMatch = true
				config.matchBlocks = true
			case "include":
				for {
					pattern, rest := secField(args, true)
					if pattern == "" {
						break
					}
					args = rest
					pattern = strings.Trim(pattern, "\"'")
					if pattern == "" {
						continue
					}
					if !path.IsAbs(pattern) {
						pattern = path.Join("/etc/ssh", pattern)
					}
					if depth >= 4 {
						recordIssue("truncated", pattern)
						continue
					}
					// Glob ignores missing matches, but a literal include can report its read error.
					matches := []string{e.path(pattern)}
					if strings.ContainsAny(pattern, "*?[") {
						matches, _ = filepath.Glob(e.path(pattern))
					}
					for _, match := range matches {
						hostPath := strings.TrimPrefix(filepath.ToSlash(match), filepath.ToSlash(e.root))
						if err := readConfig(hostPath, depth+1); err != nil {
							recordIssue("permission_denied", hostPath)
						}
						if ctx.Err() != nil {
							return ctx.Err()
						}
					}
				}
			case "authorizedkeysfile":
				if config.keyFiles != nil {
					continue
				}
				for args != "" {
					field, rest := secField(args, true)
					args = rest
					if field = strings.Trim(field, "\"'"); field != "" {
						config.keyFiles = append(config.keyFiles, field)
					}
				}
			case "passwordauthentication", "permitemptypasswords", "permitrootlogin", "authorizedkeyscommand":
				if _, found := config.values[key]; found {
					continue
				}
				value, _ := secField(args, true)
				if value = strings.ToLower(strings.Trim(value, "\"'")); value != "" {
					end := secUnquotedIndex(line, true, func(r rune) bool { return r == '#' })
					evidence := strings.TrimRightFunc(line[:end], unicode.IsSpace)
					config.values[key] = [2]string{value, fmt.Sprintf("%s:%d: %s", filename, lineNumber, evidence)}
					if key == "permitrootlogin" {
						config.rootLoginSummary = strings.TrimSpace(evidence)
					}
				}
			}
		}
		return nil
	}

	config.err = readConfig(secSSHDConfigPath, 0)
	return config
}

func (e *secEnv) readSecSSHVersion(ctx context.Context) [][]byte {
	for _, filename := range []string{"/usr/sbin/sshd", "/usr/local/sbin/sshd"} {
		f, _, err := secOpenRegular(e.path(filename))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, 8<<20))
		f.Close()
		if err == nil {
			if match := secOpenSSHVersion.FindSubmatch(data); match != nil {
				return match
			}
		}
	}
	if e.run != nil {
		if data, err := e.run(ctx, []string{"ssh", "-V"}); err == nil {
			return secOpenSSHVersion.FindSubmatch(data)
		}
	}
	return nil
}

func secSSHDConfig(keyword, key string) secCheckFunc {
	return func(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: secSSHDConfigPath}
		config := env.readSecConfig(ctx)
		if config.err != nil {
			if errors.Is(config.err, fs.ErrNotExist) {
				out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_sshd"
			} else {
				out.State, out.Detail = edgeproto.SecurityFailed, secDetail("permission_denied", secSSHDConfigPath)
			}
			return out
		}
		if config.detail != "" {
			out.State, out.Detail = edgeproto.SecurityDegraded, config.detail
		}

		env.sshVersionOnce.Do(func() {
			env.sshVersion = "unknown"
			env.sshRootDefault = "prohibit-password"
			if match := env.readSecSSHVersion(ctx); match != nil {
				env.sshVersion = string(match[1]) + "." + string(match[2])
				if major, err := strconv.Atoi(string(match[1])); err == nil && major < 7 {
					env.sshRootDefault = "yes"
				}
			}
		})
		setting := func(name, fallback string) (value, evidence string) {
			if option, ok := config.values[strings.ToLower(name)]; ok {
				return option[0], option[1]
			}
			return fallback, "(default) " + name + " " + fallback
		}
		fallback := "yes"
		switch keyword {
		case "PermitEmptyPasswords":
			fallback = "no"
		case "PermitRootLogin":
			fallback = env.sshRootDefault
		}
		value, evidence := setting(keyword, fallback)
		rootLogin := keyword == "PermitRootLogin"
		if value != "yes" && !(rootLogin && (value == "prohibit-password" || value == "without-password")) {
			return out
		}

		item := edgeproto.SecurityItem{
			Key:      key,
			Summary:  keyword + " " + value,
			Evidence: []string{evidence},
			Attrs:    map[string]string{"openssh": env.sshVersion},
		}
		if config.matchBlocks {
			item.Attrs["match_blocks"] = "true"
		}
		if rootLogin {
			if config.rootLoginSummary != "" {
				item.Summary = config.rootLoginSummary
			}
			if value == "without-password" {
				value = "prohibit-password"
			}
			item.Fingerprint = value
			item.Attrs["value"] = value
			password, passwordEvidence := setting("PasswordAuthentication", "yes")
			item.Attrs["password_auth"] = "no"
			if password == "yes" {
				item.Attrs["password_auth"] = "yes"
			}
			item.Evidence = append(item.Evidence, passwordEvidence)
		}
		out.Items = []edgeproto.SecurityItem{item}
		return out
	}
}

type secAccount struct {
	name, home string
	uid        uint32
}

const secPasswdPath = "/etc/passwd"

func (e *secEnv) readSecAccounts(ctx context.Context) {
	e.accountsOnce.Do(func() {
		data, truncated, err := secReadLines(e.path(secPasswdPath), 4<<20)
		if err != nil {
			e.accountsErr = err
			return
		}
		e.accountsTruncated = truncated
		for line := range strings.SplitSeq(string(data), "\n") {
			if ctx.Err() != nil {
				e.accountsErr = ctx.Err()
				return
			}
			fields := strings.Split(line, ":")
			if len(fields) != 7 || fields[0] == "" || strings.ContainsAny(fields[0][:1], "+-") {
				continue
			}
			uid, uidErr := strconv.ParseUint(fields[2], 10, 32)
			_, gidErr := strconv.ParseUint(fields[3], 10, 32)
			if uidErr != nil || gidErr != nil {
				continue
			}
			if len(e.accounts) == 2000 {
				e.accountsTruncated = true
				return
			}
			e.accounts = append(e.accounts, secAccount{name: fields[0], home: fields[5], uid: uint32(uid)})
		}
	})
}

func secAuthorizedKeys(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "authorized_keys"}
	env.readSecAccounts(ctx)
	if env.accountsErr != nil {
		reason := "permission_denied"
		if errors.Is(env.accountsErr, fs.ErrNotExist) {
			reason = "not_found"
		}
		out.State, out.Detail = edgeproto.SecurityFailed, secDetail(reason, secPasswdPath)
		return out
	}
	degrade := func(reason, filename string) {
		if out.Detail == "" {
			out.State, out.Detail = edgeproto.SecurityDegraded, secDetail(reason, filename)
		}
	}
	if env.accountsTruncated {
		degrade("truncated", secPasswdPath)
	}
	config := env.readSecConfig(ctx)
	if config.matchAuthorizedKeys {
		out.State, out.Detail = edgeproto.SecurityDegraded, secDetail("match_blocks", secSSHDConfigPath)
	} else if command := config.values["authorizedkeyscommand"][0]; command != "" && command != "none" {
		out.State, out.Detail = edgeproto.SecurityDegraded, "keys_command"
	} else if config.err != nil && !errors.Is(config.err, fs.ErrNotExist) {
		degrade("permission_denied", secSSHDConfigPath)
	} else if config.detail != "" && out.Detail == "" {
		out.State, out.Detail = edgeproto.SecurityDegraded, config.detail
	}
	keyFiles := config.keyFiles
	if keyFiles == nil {
		keyFiles = []string{".ssh/authorized_keys", ".ssh/authorized_keys2"}
	}
	for _, account := range env.accounts {
		if ctx.Err() != nil {
			return out
		}
		home := path.Clean(account.home)
		if !path.IsAbs(home) || home == "/" || home == "/nonexistent" || home == "/dev/null" {
			continue
		}
		expand := strings.NewReplacer("%h", home, "%u", account.name, "%%", "%")
		for _, keyFile := range keyFiles {
			if ctx.Err() != nil {
				return out
			}
			if strings.EqualFold(keyFile, "none") {
				continue
			}
			filename := expand.Replace(keyFile)
			if path.IsAbs(filename) {
				filename = path.Clean(filename)
			} else {
				filename = path.Join(home, filename)
			}
			data, reason := env.secReadKeys(filename, account.uid)
			if reason != "" {
				degrade(reason, filename)
				continue
			}
			lineNumber := 0
			for line := range strings.SplitSeq(string(data), "\n") {
				if ctx.Err() != nil {
					return out
				}
				lineNumber++
				if item, ok := secKeyItem(account.name, filename, lineNumber, line); ok {
					out.Items = append(out.Items, item)
				}
			}
		}
	}
	return out
}

func (e *secEnv) secReadKeys(filename string, uid uint32) ([]byte, string) {
	const maxBytes = 1 << 20
	dir, err := os.Lstat(e.path(path.Dir(filename)))
	if err != nil || !dir.IsDir() {
		return nil, ""
	}
	f, size, err := secOpenKeyFile(e.root, filename, uid)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	if err != nil {
		return nil, "permission_denied"
	}
	defer f.Close()
	if size > maxBytes {
		return nil, "truncated"
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, "permission_denied"
	}
	if len(data) > maxBytes {
		return nil, "truncated"
	}
	return data, ""
}

func secKeyItem(user, filename string, lineNumber int, line string) (edgeproto.SecurityItem, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return edgeproto.SecurityItem{}, false
	}
	for remaining := line; remaining != ""; {
		keyType, rest := secField(remaining, false)
		if !strings.HasPrefix(keyType, "ssh-") && !strings.HasPrefix(keyType, "ecdsa-") && !strings.HasPrefix(keyType, "sk-") {
			remaining = strings.TrimSpace(rest)
			continue
		}
		encoded, comment := secField(rest, false)
		blob, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(blob) == 0 {
			return edgeproto.SecurityItem{}, false
		}
		hash := sha256.Sum256(blob)
		fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:])
		item := edgeproto.SecurityItem{
			Key:      user + " " + fingerprint,
			Summary:  user + ": " + keyType + " " + fingerprint,
			Evidence: []string{fmt.Sprintf("%s:%d", filename, lineNumber)},
			Attrs:    map[string]string{"user": user, "type": keyType, "file": filename},
		}
		if comment = strings.TrimSpace(comment); comment != "" {
			item.Summary += " " + comment
		}
		if options := strings.TrimSpace(line[:len(line)-len(remaining)]); options != "" {
			hash := sha256.Sum256([]byte(options))
			item.Fingerprint = hex.EncodeToString(hash[:8])
			var names []string
			for options != "" {
				end := secUnquotedIndex(options, true, func(r rune) bool { return r == ',' })
				name, _, _ := strings.Cut(options[:end], "=")
				name = strings.TrimSpace(name)
				if name != "" && strings.IndexFunc(name, func(r rune) bool {
					return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-')
				}) == -1 {
					names = append(names, name)
				}
				if end == len(options) {
					break
				}
				options = options[end+1:]
			}
			if len(names) != 0 {
				item.Evidence = append(item.Evidence, "options: "+strings.Join(names, ","))
			}
		}
		return item, true
	}
	return edgeproto.SecurityItem{}, false
}

type secAuthEvent struct {
	at       time.Time
	address  netip.Addr
	user     string
	line     string
	count    int64
	accepted bool
}

type secAuthAddress struct {
	failed, failedBefore, accepted, acceptedAfter int64
	users, acceptedUsers                          map[string]struct{}
	first, last                                   time.Time
	failureLines, successLines                    []string
}

// secAuthTag ends the syslog prefix of an sshd, sshd-session or sshd-auth line.
var secAuthTag = regexp.MustCompile(`\bsshd(?:-session|-auth)?(?:\[[0-9]+\])?: `)

// secAuthMessage reads one message from its start. The user name is the client's to choose, so the
// address is the last "from <addr> port <n>": greedy (.+) leaves only sshd's own tail to it.
var secAuthMessage = regexp.MustCompile(`^(Accepted [^[:space:]]+|Failed password|Failed keyboard-interactive[^[:space:]]*) for (invalid user )?(.+) from ([^[:space:]]+) port [0-9]+`)

func (e *secEnv) readSecAuth(ctx context.Context, windowSeconds int) (edgeproto.SecurityCheck, map[netip.Addr]*secAuthAddress) {
	e.authOnce.Do(func() {
		now := e.now()
		start := now.Add(-time.Duration(windowSeconds) * time.Second)
		data, tail, out := e.secAuthLog(ctx, start)
		e.authCheck = out
		if out.State != edgeproto.SecurityOK && out.State != edgeproto.SecurityDegraded {
			return
		}
		var events []secAuthEvent
		for line := range strings.SplitSeq(string(data), "\n") {
			if ctx.Err() != nil {
				break
			}
			if tail && secAuthTag.MatchString(line) {
				if at := secAuthTime(line, now); !at.IsZero() {
					tail = false
					if at.After(start) {
						e.authCheck.State = edgeproto.SecurityDegraded
						e.authCheck.Detail = secDetail("truncated", out.Source)
					}
				}
			}
			if event, ok := secParseAuthLine(line, start, now); ok {
				events = append(events, event)
			}
		}
		// Preserve file order when timestamps have only second precision.
		slices.SortStableFunc(events, func(a, b secAuthEvent) int { return a.at.Compare(b.at) })
		addresses := make(map[netip.Addr]*secAuthAddress)
		for _, event := range events {
			if ctx.Err() != nil {
				break
			}
			stat := addresses[event.address]
			if stat == nil {
				stat = &secAuthAddress{users: make(map[string]struct{})}
				addresses[event.address] = stat
			}
			stat.users[event.user] = struct{}{}
			if event.accepted {
				stat.accepted += event.count
				if stat.failed > 0 {
					if stat.acceptedAfter == 0 {
						stat.failedBefore = stat.failed
					}
					stat.acceptedAfter += event.count
					stat.successLines = secRecentLine(stat.successLines, event.line, 2)
					if stat.acceptedUsers == nil {
						stat.acceptedUsers = make(map[string]struct{})
					}
					stat.acceptedUsers[event.user] = struct{}{}
				}
				continue
			}
			if stat.failed == 0 {
				stat.first = event.at
			}
			stat.failed += event.count
			stat.last = event.at
			stat.failureLines = secRecentLine(stat.failureLines, event.line, 3)
		}
		if ctx.Err() != nil {
			e.authCheck.State, e.authCheck.Detail = edgeproto.SecurityFailed, "timeout"
			return
		}
		e.auth = addresses
	})
	return e.authCheck, e.auth
}

func (e *secEnv) secAuthLog(ctx context.Context, start time.Time) ([]byte, bool, edgeproto.SecurityCheck) {
	for _, filename := range []string{"/var/log/auth.log", "/var/log/secure"} {
		data, tail, err := secReadAuthTail(e.path(filename))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, false, edgeproto.SecurityCheck{
				State:  edgeproto.SecurityFailed,
				Source: filename,
				Detail: secDetail("permission_denied", filename),
			}
		}
		return data, tail, edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: filename}
	}
	if e.run != nil {
		const source = "journalctl"
		args := []string{source, "--no-pager", "-o", "short-iso", "--since", start.Format("2006-01-02 15:04:05"), "_COMM=sshd", "_COMM=sshd-session", "_COMM=sshd-auth"}
		data, err := e.run(ctx, args)
		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: source}
		switch {
		case err == nil:
			return data, false, out
		case errors.Is(err, errSecOutputLimit):
			out.State, out.Detail = edgeproto.SecurityDegraded, secDetail("truncated", source)
			return data, false, out
		case !errors.Is(err, exec.ErrNotFound):
			firstLine, _, _ := strings.Cut(err.Error(), "\n")
			out.State, out.Detail = edgeproto.SecurityFailed, secDetail(source, strings.TrimSuffix(firstLine, "\r"))
			return nil, false, out
		}
	}
	return nil, false, edgeproto.SecurityCheck{State: edgeproto.SecurityNotApplicable, Detail: "no_auth_log"}
}

func secReadAuthTail(filename string) ([]byte, bool, error) {
	const limit = 8 << 20
	f, size, err := secOpenRegular(filename)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	start := max(size-limit, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, start, size-start))
	if start > 0 {
		// The first line after seeking may be missing its timestamp.
		i := slices.Index(data, byte('\n'))
		if i < 0 {
			return nil, true, err
		}
		data = data[i+1:]
	}
	return data, start > 0, err
}

func secParseAuthLine(line string, start, now time.Time) (secAuthEvent, bool) {
	tag := secAuthTag.FindStringIndex(line)
	if tag == nil {
		return secAuthEvent{}, false
	}
	at := secAuthTime(line, now)
	if at.IsZero() || at.Before(start) || at.After(now) {
		return secAuthEvent{}, false
	}
	body, count := line[tag[1]:], int64(1)
	// Only a repeat notice at the start of the message is syslog's own; one in a user name is not.
	if repeat, ok := strings.CutPrefix(body, "message repeated "); ok {
		n, inner, found := strings.Cut(repeat, " times: [")
		total, err := strconv.ParseInt(n, 10, 32)
		if !found || err != nil || total <= 0 || !strings.HasSuffix(strings.TrimSpace(inner), "]") {
			return secAuthEvent{}, false
		}
		body, count = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(inner), "]")), total
	}
	match := secAuthMessage.FindStringSubmatch(body)
	if match == nil {
		return secAuthEvent{}, false
	}
	address, err := netip.ParseAddr(match[4])
	if err != nil {
		return secAuthEvent{}, false
	}
	return secAuthEvent{
		at:       at,
		address:  address,
		user:     match[3],
		line:     line,
		count:    count,
		accepted: strings.HasPrefix(match[1], "Accepted "),
	}, true
}

func secAuthTime(line string, now time.Time) time.Time {
	i := strings.IndexAny(line, " \t")
	if i < 0 {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05-0700"} {
		if at, err := time.Parse(layout, line[:i]); err == nil {
			return at
		}
	}
	const traditional = "Jan _2 15:04:05"
	if len(line) < len(traditional) {
		return time.Time{}
	}
	date := line[:len(traditional)]
	at, err := time.ParseInLocation("2006 "+traditional, strconv.Itoa(now.Year())+" "+date, now.Location())
	if err != nil {
		return time.Time{}
	}
	if at.After(now.Add(24 * time.Hour)) {
		at = at.AddDate(-1, 0, 0)
	}
	return at
}

func secRecentLine(lines []string, line string, limit int) []string {
	if len(lines) < limit {
		return append(lines, line)
	}
	copy(lines, lines[1:])
	lines[len(lines)-1] = line
	return lines
}

func secSSHBruteForce(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out, addresses := env.readSecAuth(ctx, p.AuthWindowSeconds)
	failedMin := secParam(p, hostrules.SSHBruteForce, "failed_min")
	var candidates []netip.Addr
	for address, stat := range addresses {
		if float64(stat.failed) >= failedMin {
			candidates = append(candidates, address)
		}
	}
	slices.SortFunc(candidates, func(a, b netip.Addr) int {
		if n := cmp.Compare(addresses[b].failed, addresses[a].failed); n != 0 {
			return n
		}
		return cmp.Compare(a.String(), b.String())
	})
	if len(candidates) > 100 {
		candidates = candidates[:100]
		out.Truncated = true
	}
	window := strconv.Itoa(p.AuthWindowSeconds)
	for _, address := range candidates {
		stat := addresses[address]
		key := address.String()
		failed, users := strconv.FormatInt(stat.failed, 10), strconv.Itoa(len(stat.users))
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key:      key,
			Summary:  key + " failed=" + failed + " users=" + users,
			Evidence: slices.Clone(stat.failureLines),
			Attrs: map[string]string{
				"failed":         failed,
				"users":          users,
				"window_seconds": window,
				"first":          stat.first.Format(time.RFC3339),
				"last":           stat.last.Format(time.RFC3339),
			},
		})
	}
	return out
}

func secSSHLoginAfterFailures(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out, addresses := env.readSecAuth(ctx, p.AuthWindowSeconds)
	failedMin := secParam(p, hostrules.SSHLoginAfterFailures, "failed_min")
	window := strconv.Itoa(p.AuthWindowSeconds)
	for address, stat := range addresses {
		if ctx.Err() != nil {
			break
		}
		// Match the platform severity attribute by counting failures before login.
		if stat.acceptedAfter <= 0 || float64(stat.failedBefore) < failedMin {
			continue
		}
		acceptedUsers := make([]string, 0, len(stat.acceptedUsers))
		for user := range stat.acceptedUsers {
			acceptedUsers = append(acceptedUsers, user)
		}
		slices.Sort(acceptedUsers)
		users := strings.Join(acceptedUsers, ",")
		evidence := slices.Clone(stat.failureLines[max(0, len(stat.failureLines)-2):])
		evidence = append(evidence, stat.successLines...)
		key, failed := address.String(), strconv.FormatInt(stat.failed, 10)
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key:      key,
			Summary:  key + " failed=" + failed + " then accepted user=" + users,
			Evidence: evidence,
			Attrs: map[string]string{
				"failed":         failed,
				"failed_before":  strconv.FormatInt(stat.failedBefore, 10),
				"accepted":       strconv.FormatInt(stat.acceptedAfter, 10),
				"users":          strconv.Itoa(len(stat.users)),
				"accepted_users": users,
				"window_seconds": window,
			},
		})
	}
	return out
}
