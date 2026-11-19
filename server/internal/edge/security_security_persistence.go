package edge

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"

	"picus/internal/edgeproto"
)

const secSecurityMaxConfigBytes = 1 << 20

func secCronEntriesNew(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "crontab, anacrontab, cron.d, cron spool, periodic scripts"}
	seen := make(map[string]bool)
	read := false
	add := func(name string, item edgeproto.SecurityItem) {
		if seen[item.Key] {
			return
		}
		if len(out.Items) == edgeproto.MaxSecurityItems {
			secSecurityProblem(&out, secDetail("truncated", name), true)
			return
		}
		seen[item.Key] = true
		out.Items = append(out.Items, item)
	}
	scanFile := func(name string, script, spool bool, uid uint32) {
		if ctx.Err() != nil {
			return
		}
		var f *os.File
		var err error
		if spool {
			// Per-user spool directories must not redirect a privileged content read.
			f, _, err = secOpenKeyFile(env.root, name, uid)
		} else {
			f, err = secSecurityOpenFile(ctx, env, name)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, name), false)
			return
		}
		defer f.Close()
		if script {
			data, truncated, err := secSecurityReadBounded(f, secSecurityMaxConfigBytes)
			switch {
			case err != nil:
				secSecurityProblem(&out, secSecurityError(err, name), false)
			case truncated:
				read = true
				secSecurityProblem(&out, secDetail("truncated", name), true)
			default:
				read = true
				add(name, edgeproto.SecurityItem{Key: name, Summary: name, Fingerprint: secSecurityHash(string(data))})
			}
			return
		}
		hideEvidence := false
		size, truncated, err := secSecurityReadLines(ctx, f, secSecurityMaxConfigBytes, func(lineNo int, raw string, long bool) {
			line := strings.TrimSpace(raw)
			prefix, _, heredoc := strings.Cut(raw, "<<")
			privateKey := strings.Contains(strings.ToUpper(raw), "PRIVATE KEY-----")
			allowEvidence := !hideEvidence && !privateKey
			hideEvidence = hideEvidence || heredoc || long || privateKey
			if line == "" || strings.HasPrefix(line, "#") {
				return
			}
			item := edgeproto.SecurityItem{
				Key:     name + "#" + secSecurityHash(secSecurityNormalizeCron(line, spool, name == "/etc/anacrontab")),
				Summary: name,
			}
			if allowEvidence {
				// A crontab environment entry may contain a secret under any name.
				if key, _, ok := strings.Cut(prefix, "="); ok && strings.IndexAny(strings.TrimSpace(key), " \t") < 0 {
					prefix = key + "=***"
				}
				display := secRedact(strings.TrimSuffix(prefix, "\r"))
				if !secSecurityHasEnvValue(display) {
					item.Evidence = []string{secSecurityEvidence(name, lineNo, display)}
				}
			}
			add(name, item)
		})
		read = read || err == nil || size > 0
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, name), false)
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", name), true)
		}
	}
	scanFile("/etc/crontab", false, false, 0)
	scanFile("/etc/anacrontab", false, false, 0)
	const maxEntries = 4096
	remaining := maxEntries
	for _, dir := range []struct {
		path   string
		script bool
		spool  bool
	}{
		{path: "/etc/cron.d"},
		{path: "/var/spool/cron", spool: true},
		{path: "/var/spool/cron/crontabs", spool: true},
		{path: "/var/spool/cron/tabs", spool: true},
		{path: "/etc/cron.hourly", script: true},
		{path: "/etc/cron.daily", script: true},
		{path: "/etc/cron.weekly", script: true},
		{path: "/etc/cron.monthly", script: true},
	} {
		if ctx.Err() != nil {
			break
		}
		entries, truncated, err := secSecurityReadDir(ctx, env, dir.path, remaining)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, dir.path), false)
		} else {
			read = true
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", dir.path), true)
		}
		remaining -= len(entries)
		for _, entry := range entries {
			if ctx.Err() != nil {
				break
			}
			name := path.Join(dir.path, entry.Name())
			if !dir.spool {
				if entry.Type().IsRegular() || entry.Type()&fs.ModeSymlink != 0 {
					scanFile(name, dir.script, false, 0)
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					secSecurityProblem(&out, secSecurityError(err, name), false)
				}
				continue
			}
			uid, _, _, _, _ := secSecurityStat(info)
			if uid == 0 {
				// A root-owned spool file is valid only if it has no hard-link alias.
				uid = ^uint32(0)
			}
			scanFile(name, false, true, uid)
		}
	}
	if !read && !out.Truncated {
		if out.Detail == "" {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "not_found"
		} else {
			out.State = edgeproto.SecurityFailed
		}
	}
	return out
}

func secSecurityNormalizeCron(line string, spool, anacron bool) string {
	if name, value, ok := strings.Cut(line, "="); ok {
		name = strings.TrimSpace(name)
		if name != "" && !strings.ContainsAny(name, " \t") {
			return name + "=" + strings.TrimSpace(value)
		}
	}
	scheduleFields := 6
	if spool {
		scheduleFields--
	}
	if anacron {
		scheduleFields = 3
	} else if strings.HasPrefix(line, "@") {
		scheduleFields -= 4
	}
	// Normalize schedule separators without changing the command's arguments.
	var fields []string
	for range scheduleFields {
		field, rest := secField(line, false)
		if field == "" {
			break
		}
		fields = append(fields, field)
		line = rest
	}
	if tail := strings.TrimLeft(line, " \t"); tail != "" {
		fields = append(fields, tail)
	}
	return strings.Join(fields, " ")
}

// Arbitrarily named shell variables can carry secrets the shared redactor cannot identify.
func secSecurityHasEnvValue(command string) bool {
	for field := range strings.FieldsFuncSeq(command, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("'\"();&|", r)
	}) {
		name, value, assignment := strings.Cut(field, "=")
		name = strings.TrimSuffix(name, "+")
		if assignment && value != "***" && name != "" && (name[0] < '0' || name[0] > '9') &&
			strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") == "" {
			return true
		}
	}
	return false
}

func secSystemdUnitsNew(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "local systemd units"}
	remaining := 8192
	read := false
	var scanDir func(string, int, bool, *uint32)
	scanDir = func(dir string, depth int, initD bool, homeUID *uint32) {
		if ctx.Err() != nil {
			return
		}
		entries, truncated, err := secSecurityReadDir(ctx, env, dir, remaining)
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, dir), false)
		} else {
			read = true
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", dir), true)
		}
		remaining -= len(entries)
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			name := path.Join(dir, entry.Name())
			if entry.IsDir() {
				if depth > 1 {
					scanDir(name, depth-1, initD, homeUID)
				}
				continue
			}
			ext := path.Ext(name)
			if !initD && ext != ".service" && ext != ".timer" && ext != ".socket" && ext != ".path" && ext != ".conf" {
				continue
			}
			item := edgeproto.SecurityItem{Key: name, Summary: name}
			if initD {
				item.Key = path.Join("/etc/init.d", entry.Name())
				item.Summary = item.Key
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				target, err := os.Readlink(env.path(name))
				if err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						secSecurityProblem(&out, secSecurityError(err, name), false)
					}
					continue
				}
				item.Fingerprint = "-> " + secRedact(target)
			} else if entry.Type().IsRegular() {
				var f *os.File
				var err error
				if homeUID == nil {
					f, err = secSecurityOpenFile(ctx, env, name)
				} else {
					// A user's unit may be swapped while the Edge runs with host privileges.
					f, _, err = secOpenKeyFile(env.root, name, *homeUID)
				}
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					secSecurityProblem(&out, secSecurityError(err, name), false)
					continue
				}
				digest := sha256.New()
				var truncated bool
				if ext == ".service" && !initD {
					var exec string
					exec, truncated, err = secSecurityExecStart(ctx, io.TeeReader(f, digest))
					item.Attrs = map[string]string{"exec": exec}
				} else {
					var size int64
					size, err = io.Copy(digest, io.LimitReader(f, secSecurityMaxConfigBytes+1))
					truncated = size > secSecurityMaxConfigBytes
				}
				f.Close()
				if err != nil {
					secSecurityProblem(&out, secSecurityError(err, name), false)
					continue
				}
				if truncated {
					secSecurityProblem(&out, secDetail("truncated", name), true)
					continue
				}
				item.Fingerprint = fmt.Sprintf("%x", digest.Sum(nil)[:8])
			} else {
				continue
			}
			if len(out.Items) == edgeproto.MaxSecurityItems {
				secSecurityProblem(&out, secDetail("truncated", dir), true)
				return
			}
			out.Items = append(out.Items, item)
		}
	}
	if !secHostHas(env, "/run/systemd/system") {
		out.Source = "/etc/init.d"
		dir, info, err := secSecurityResolve(ctx, env, out.Source)
		switch {
		case errors.Is(err, fs.ErrNotExist), err == nil && !info.IsDir():
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_systemd"
		case err != nil:
			out.State, out.Detail = edgeproto.SecurityFailed, secSecurityError(err, out.Source)
		default:
			scanDir(dir, 1, true, nil)
			if !read && out.State == edgeproto.SecurityDegraded && !out.Truncated {
				out.State = edgeproto.SecurityFailed
			} else if !read && out.State == edgeproto.SecurityOK {
				out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_systemd"
			}
		}
		return out
	}
	for _, dir := range []string{"/etc/systemd/system", "/usr/local/lib/systemd/system", "/root/.config/systemd/user"} {
		scanDir(dir, 2, false, nil)
	}
	homes, truncated, err := secSecurityReadDir(ctx, env, "/home", 2048)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		secSecurityProblem(&out, secSecurityError(err, "/home"), false)
	}
	if truncated {
		secSecurityProblem(&out, secDetail("truncated", "/home"), true)
	}
	for _, home := range homes {
		if ctx.Err() != nil {
			break
		}
		if !home.IsDir() {
			continue
		}
		info, err := home.Info()
		dir := path.Join("/home", home.Name())
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				secSecurityProblem(&out, secSecurityError(err, dir), false)
			}
			continue
		}
		uid, _, _, _, _ := secSecurityStat(info)
		if uid == 0 {
			uid = ^uint32(0)
		}
		config := dir
		for _, component := range []string{".config", "systemd", "user"} {
			config = path.Join(config, component)
			info, err = os.Lstat(env.path(config))
			if err != nil || !info.IsDir() {
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					secSecurityProblem(&out, secSecurityError(err, config), false)
				}
				break
			}
			if component == "user" {
				scanDir(config, 2, false, &uid)
			}
		}
	}
	if !read && !out.Truncated && out.State == edgeproto.SecurityDegraded {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

func secSecurityExecStart(ctx context.Context, source io.Reader) (string, bool, error) {
	var command strings.Builder
	found, done := false, false
	_, truncated, err := secSecurityReadLines(ctx, source, secSecurityMaxConfigBytes, func(_ int, raw string, long bool) {
		if done {
			return
		}
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			return
		}
		if !found {
			name, value, ok := strings.Cut(line, "=")
			if !ok || strings.TrimSpace(name) != "ExecStart" {
				return
			}
			found, line = true, strings.TrimSpace(value)
		}
		part, continued := strings.CutSuffix(line, "\\")
		part, _, heredoc := strings.Cut(part, "<<")
		if strings.Contains(strings.ToUpper(part), "PRIVATE KEY-----") {
			command.Reset()
			command.WriteString("***")
			done = true
			return
		}
		command.WriteString(part[:min(len(part), secSecurityMaxLine-command.Len())])
		done = !continued || long || heredoc || command.Len() == secSecurityMaxLine
		if !done {
			command.WriteByte(' ')
		}
	})
	exec := secRedact(strings.TrimSpace(command.String()))
	if secSecurityHasEnvValue(exec) {
		exec, _ = secField(exec, false)
		if secSecurityHasEnvValue(exec) {
			exec = ""
		}
	}
	return secSecurityText(exec), truncated, err
}

func secRCLocalChanged(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const key = "/etc/rc.local"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "/etc/rc.local, /etc/rc.d/rc.local"}
	var seen []os.FileInfo
	digest := sha256.New()
	var evidence []string
	for _, filename := range []string{key, "/etc/rc.d/rc.local"} {
		name, info, err := secSecurityResolve(ctx, env, filename)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, filename), false)
			continue
		}
		if len(seen) > 0 && os.SameFile(seen[0], info) {
			continue
		}
		f, err := secSecurityOpenFile(ctx, env, name)
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, filename), false)
			continue
		}
		var normalized strings.Builder
		start := len(evidence)
		hideEvidence := false
		_, truncated, err := secSecurityReadLines(ctx, f, secSecurityMaxConfigBytes, func(lineNo int, raw string, long bool) {
			privateKey := strings.Contains(strings.ToUpper(raw), "PRIVATE KEY-----")
			allowEvidence := !hideEvidence && !privateKey
			prefix, _, heredoc := strings.Cut(raw, "<<")
			hideEvidence = hideEvidence || long || privateKey || heredoc
			line := secSecurityScriptLine(raw)
			if line == "" {
				return
			}
			if normalized.Len() != 0 {
				normalized.WriteByte('\n')
			}
			normalized.WriteString(line)
			hideEvidence = hideEvidence || strings.HasSuffix(line, "\\")
			if allowEvidence && len(evidence) < edgeproto.MaxSecurityEvidenceLines {
				display := secRedact(secSecurityScriptLine(prefix))
				if !secSecurityHasEnvValue(display) {
					evidence = append(evidence, secSecurityEvidence(filename, lineNo, display))
				}
			}
		})
		f.Close()
		if err != nil || truncated {
			evidence = evidence[:start]
			if err != nil {
				secSecurityProblem(&out, secSecurityError(err, filename), false)
			} else {
				secSecurityProblem(&out, secDetail("truncated", filename), true)
			}
			continue
		}
		if len(seen) != 0 {
			digest.Write([]byte{0})
		}
		io.WriteString(digest, normalized.String())
		seen = append(seen, info)
	}
	if len(seen) != 0 {
		// Both locations use the canonical item key, even if they hold different scripts.
		out.Items = []edgeproto.SecurityItem{{
			Key: key, Summary: key, Fingerprint: fmt.Sprintf("%x", digest.Sum(nil)[:8]), Evidence: evidence,
		}}
	} else if !out.Truncated && out.Detail != "" {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

func secSecurityScriptLine(raw string) string {
	// A shell comment starts at a word boundary outside quotes or escapes.
	var quote byte
	escaped, boundary := false, true
	for i := range len(raw) {
		c := raw[i]
		switch {
		case escaped:
			escaped, boundary = false, false
		case c == '\\' && quote != '\'':
			escaped, boundary = true, false
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote, boundary = c, false
		case c == '#' && boundary:
			return strings.TrimSpace(raw[:i])
		default:
			boundary = c == ' ' || c == '\t' || strings.ContainsRune(";|&()", rune(c))
		}
	}
	return strings.TrimSpace(raw)
}
