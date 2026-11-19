package edge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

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
		var data []byte
		var truncated bool
		var err error
		if spool {
			// Per-user spool directories must not redirect a privileged content read.
			var f *os.File
			f, _, err = secOpenKeyFile(env.root, name, uid)
			if err == nil {
				data, truncated, err = secSecurityReadBounded(f, secSecurityMaxConfigBytes)
				f.Close()
			}
		} else {
			data, truncated, err = secSecurityReadFile(ctx, env, name, secSecurityMaxConfigBytes)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, name), false)
			return
		}
		read = true
		text := string(data)
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", name), true)
			if script {
				return
			}
			text = text[:strings.LastIndexByte(text, '\n')+1]
		}
		if script {
			add(name, edgeproto.SecurityItem{Key: name, Summary: name, Fingerprint: secSecurityHash(text)})
			return
		}
		hideEvidence := strings.Contains(strings.ToUpper(text), "PRIVATE KEY-----")
		lineNo := 0
		for raw := range strings.SplitSeq(text, "\n") {
			if ctx.Err() != nil {
				return
			}
			lineNo++
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			item := edgeproto.SecurityItem{
				Key:     name + "#" + secSecurityHash(secSecurityNormalizeCron(line, spool, name == "/etc/anacrontab")),
				Summary: name,
			}
			if !hideEvidence {
				item.Evidence = []string{fmt.Sprintf("%s:%d: %s", name, lineNo, secSecurityScriptEvidence(strings.TrimSuffix(raw, "\r")))}
			}
			add(name, item)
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

func secSecurityScriptEvidence(line string) string {
	line = secSecurityRedact(line)
	return secSecurityAssignments.ReplaceAllString(line, "$1$2***")
}

func secSystemdUnitsNew(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "local systemd units"}
	remaining := 8192
	read := false
	present := false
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
			present, read = true, true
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
			if entry.Type()&fs.ModeSymlink != 0 {
				target, err := os.Readlink(env.path(name))
				if err != nil {
					if !errors.Is(err, fs.ErrNotExist) {
						secSecurityProblem(&out, secSecurityError(err, name), false)
					}
					continue
				}
				item.Fingerprint = "-> " + secSecurityScriptEvidence(target)
			} else if entry.Type().IsRegular() {
				var data []byte
				var truncated bool
				var err error
				if homeUID == nil {
					data, truncated, err = secSecurityReadFile(ctx, env, name, secSecurityMaxConfigBytes)
				} else {
					// A user's unit may be swapped while the Edge runs with host privileges.
					var f *os.File
					f, _, err = secOpenKeyFile(env.root, name, *homeUID)
					if err == nil {
						data, truncated, err = secSecurityReadBounded(f, secSecurityMaxConfigBytes)
						f.Close()
					}
				}
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					secSecurityProblem(&out, secSecurityError(err, name), false)
					continue
				}
				if truncated {
					secSecurityProblem(&out, secDetail("truncated", name), true)
					continue
				}
				item.Fingerprint = secSecurityHash(string(data))
				if ext == ".service" && !initD {
					item.Attrs = map[string]string{"exec": secSecurityExecStart(string(data))}
				}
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
	if info, err := os.Stat(env.path("/run/systemd/system")); err == nil {
		present = info.IsDir()
	} else if !errors.Is(err, fs.ErrNotExist) {
		secSecurityProblem(&out, secSecurityError(err, "/run/systemd/system"), false)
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
	if !present && !out.Truncated && ctx.Err() == nil {
		out.Source = "/etc/init.d"
		scanDir(out.Source, 1, true, nil)
		if !present && out.Detail == "" {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_systemd"
		}
	}
	if !read && !out.Truncated && out.State == edgeproto.SecurityDegraded {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

func secSecurityExecStart(data string) string {
	var command strings.Builder
	found := false
	for raw := range strings.SplitSeq(data, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if !found {
			name, value, ok := strings.Cut(line, "=")
			if !ok || strings.TrimSpace(name) != "ExecStart" {
				continue
			}
			found, line = true, strings.TrimSpace(value)
		}
		part, continued := strings.CutSuffix(line, "\\")
		command.WriteString(part)
		if !continued {
			break
		}
		command.WriteByte(' ')
	}
	return secSecurityScriptEvidence(strings.TrimSpace(command.String()))
}

func secRCLocalChanged(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const key = "/etc/rc.local"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "/etc/rc.local, /etc/rc.d/rc.local"}
	var seen []os.FileInfo
	var contents []string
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
		data, truncated, err := secSecurityReadFile(ctx, env, name, secSecurityMaxConfigBytes)
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, filename), false)
			continue
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", filename), true)
			continue
		}
		seen = append(seen, info)
		var lines []string
		text := string(data)
		hideEvidence := strings.Contains(strings.ToUpper(text), "PRIVATE KEY-----")
		lineNo := 0
		for raw := range strings.SplitSeq(text, "\n") {
			if ctx.Err() != nil {
				return out
			}
			lineNo++
			line := secSecurityScriptLine(raw)
			if line == "" {
				continue
			}
			lines = append(lines, line)
			if !hideEvidence && len(evidence) < edgeproto.MaxSecurityEvidenceLines {
				evidence = append(evidence, fmt.Sprintf("%s:%d: %s", filename, lineNo, secSecurityScriptEvidence(strings.TrimSuffix(raw, "\r"))))
			}
		}
		contents = append(contents, strings.Join(lines, "\n"))
	}
	if len(contents) != 0 {
		// Both locations use the canonical item key, even if they hold different scripts.
		out.Items = []edgeproto.SecurityItem{{
			Key: key, Summary: key, Fingerprint: secSecurityHash(strings.Join(contents, "\x00")), Evidence: evidence,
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
