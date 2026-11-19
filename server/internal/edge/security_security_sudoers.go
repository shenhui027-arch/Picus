package edge

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"

	"picus/internal/edgeproto"
)

const (
	secSudoersPath = "/etc/sudoers"
	secSudoersDir  = "/etc/sudoers.d"
)

type secSudoersLine struct {
	filename, hash, text string
	number               int
	noPasswordAll        bool
}

func secReadSudoers(ctx context.Context, env *secEnv) ([]secSudoersLine, edgeproto.SecurityCheck) {
	type result struct {
		lines []secSudoersLine
		check edgeproto.SecurityCheck
	}
	snapshot := secCached(env, "security:sudoers", func() result {
		const maxFileBytes = 1 << 20
		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: secSudoersPath}
		primary, err := secSecurityOpenFile(ctx, env, secSudoersPath)
		if errors.Is(err, fs.ErrNotExist) {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "not_found"
			return result{check: out}
		}
		readAny := false
		var lines []secSudoersLine
		remaining := int64(8 << 20)
		add := func(filename string, source *os.File) bool {
			defer source.Close()
			var logical strings.Builder
			var quote byte
			start := 1
			hideEvidence, clipped, full := false, false, false
			size, truncated, err := secSecurityReadLines(ctx, source, min(remaining, maxFileBytes), func(number int, physical string, long bool) {
				if full {
					return
				}
				hideEvidence = hideEvidence || strings.Contains(strings.ToUpper(physical), "PRIVATE KEY-----")
				physical, quote = secSudoersWithoutComment(physical, quote, logical.Len() == 0)
				physical = strings.TrimSuffix(physical, "\r")
				continued := !long && (len(physical)-len(strings.TrimRight(physical, "\\")))%2 == 1
				if continued {
					physical = physical[:len(physical)-1]
				}
				room := secSecurityMaxLine - logical.Len()
				logical.WriteString(physical[:min(len(physical), room)])
				clipped = clipped || long || len(physical) > room
				if continued {
					return
				}
				line := secSudoersNormalize(logical.String())
				if line != "" {
					if len(lines) == 4000 {
						secSecurityProblem(&out, secDetail("truncated", filename), true)
						full = true
						return
					}
					display := "***"
					prefix, _, heredoc := strings.Cut(line, "<<")
					if !hideEvidence {
						display = secRedact(prefix)
						equals := secSudoersDelimiter(display, "=")
						if equals < len(display) && secSecurityHasEnvValue(display[equals+1:]) {
							display = display[:equals+1]
						}
						display = secSecurityText(display)
					}
					hideEvidence = hideEvidence || heredoc
					lines = append(lines, secSudoersLine{
						filename: filename, number: start, hash: secSecurityHash(line),
						text: display, noPasswordAll: secSudoersAllowsPasswordlessAll(line),
					})
				}
				hideEvidence = hideEvidence || clipped
				logical.Reset()
				start, quote = number+1, 0
				clipped = false
			})
			remaining -= size
			readAny = readAny || err == nil || size > 0
			if truncated {
				secSecurityProblem(&out, secDetail("truncated", filename), true)
			}
			if err != nil {
				secSecurityProblem(&out, secSecurityError(err, filename), false)
			}
			return !full && ctx.Err() == nil
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, secSudoersPath), false)
		} else if !add(secSudoersPath, primary) {
			return result{lines: lines, check: out}
		}
		entries, truncated, err := secSecurityReadDir(ctx, env, secSudoersDir, 1024)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			secSecurityProblem(&out, secSecurityError(err, secSudoersDir), false)
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", secSudoersDir), true)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || strings.Contains(name, ".") || strings.HasSuffix(name, "~") {
				continue
			}
			filename := path.Join(secSudoersDir, name)
			if remaining == 0 {
				secSecurityProblem(&out, secDetail("truncated", filename), true)
				break
			}
			source, err := secSecurityOpenFile(ctx, env, filename)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					secSecurityProblem(&out, secSecurityError(err, filename), false)
				}
				if ctx.Err() != nil {
					break
				}
				continue
			}
			if !add(filename, source) {
				break
			}
		}
		if !readAny && !out.Truncated {
			out.State = edgeproto.SecurityFailed
		}
		return result{lines: lines, check: out}
	})
	return snapshot.lines, snapshot.check
}

func secSudoersInclude(line string) bool {
	first, _ := secField(line, false)
	switch first {
	case "#include", "#includedir", "@include", "@includedir":
		return true
	default:
		return false
	}
}

func secSudoersWithoutComment(line string, quote byte, first bool) (string, byte) {
	firstToken := len(line) - len(strings.TrimLeft(line, " \t"))
	directive := first && quote == 0 && secSudoersInclude(line)
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case ch == '\\' && i+1 < len(line):
			i++
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '#':
			if directive && i == firstToken {
				continue
			}
			// Numeric user IDs and group IDs also start with '#'.
			if i+1 < len(line) && line[i+1] >= '0' && line[i+1] <= '9' &&
				(i == 0 || strings.ContainsRune(" \t%,(:!", rune(line[i-1]))) {
				continue
			}
			return line[:i], quote
		}
	}
	return line, quote
}

func secSudoersNormalize(line string) string {
	var out strings.Builder
	var quote byte
	space := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote == 0 && (ch == ' ' || ch == '\t') {
			space = out.Len() > 0
			continue
		}
		if space {
			out.WriteByte(' ')
			space = false
		}
		out.WriteByte(ch)
		switch {
		case ch == '\\' && i+1 < len(line):
			i++
			out.WriteByte(line[i])
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		}
	}
	return out.String()
}

func secSudoersDelimiter(line, delimiters string) int {
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case ch == '\\' && i+1 < len(line):
			i++
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case strings.IndexByte(delimiters, ch) >= 0:
			return i
		}
	}
	return len(line)
}

func secSudoersAllowsPasswordlessAll(line string) bool {
	head, _, _ := strings.Cut(line, " ")
	switch head {
	case "", "Defaults", "User_Alias", "Runas_Alias", "Host_Alias", "Cmnd_Alias":
		return false
	}
	qualifier, hasDefaults := strings.CutPrefix(head, "Defaults")
	if (hasDefaults && qualifier != "" && strings.ContainsAny(qualifier[:1], ":@>!")) || secSudoersInclude(line) {
		return false
	}
	equals := secSudoersDelimiter(line, "=")
	if equals == len(line) {
		return false
	}

	noPassword := false
	for spec := strings.TrimSpace(line[equals+1:]); spec != ""; {
		if spec[0] == '(' {
			end := secSudoersDelimiter(spec, ")")
			if end == len(spec) {
				return false
			}
			spec = strings.TrimSpace(spec[end+1:])
		}
	options:
		for equals := secSudoersDelimiter(spec, "=,:"); equals < len(spec) && spec[equals] == '='; equals = secSudoersDelimiter(spec, "=,:") {
			switch strings.TrimSpace(spec[:equals]) {
			case "CWD", "CHROOT", "TIMEOUT", "NOTBEFORE", "NOTAFTER":
				value := strings.TrimSpace(spec[equals+1:])
				end := secSudoersDelimiter(value, " ,:")
				spec = strings.TrimSpace(value[end:])
			default:
				break options
			}
		}
	tags:
		for end := secSudoersDelimiter(spec, ":,"); end < len(spec) && spec[end] == ':'; end = secSudoersDelimiter(spec, ":,") {
			switch strings.TrimSpace(spec[:end]) {
			case "NOPASSWD":
				noPassword = true
			case "PASSWD":
				noPassword = false
			case "NOEXEC", "EXEC", "INTERCEPT", "NOINTERCEPT", "SETENV", "NOSETENV", "LOG_INPUT", "NOLOG_INPUT",
				"LOG_OUTPUT", "NOLOG_OUTPUT", "MAIL", "NOMAIL", "FOLLOW", "NOFOLLOW":
			default:
				break tags
			}
			spec = strings.TrimSpace(spec[end+1:])
		}
		end := secSudoersDelimiter(spec, ",:")
		if end < len(spec) && spec[end] == ':' {
			switch spec[:end] {
			case "sha224", "sha256", "sha384", "sha512":
				end += 1 + secSudoersDelimiter(spec[end+1:], ",:")
			}
		}
		if noPassword && strings.TrimSpace(spec[:end]) == "ALL" {
			return true
		}
		if end == len(spec) {
			break
		}
		if spec[end] == ':' {
			// A new host specification starts with its own password policy.
			noPassword = false
			equals := secSudoersDelimiter(spec[end+1:], "=")
			end += equals + 1
			if end == len(spec) {
				break
			}
		}
		spec = strings.TrimSpace(spec[end+1:])
	}
	return false
}

func secSudoersRules(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secSudoersCheck(ctx, env, false)
}

func secSudoersNOPASSWD(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	return secSudoersCheck(ctx, env, true)
}

func secSudoersCheck(ctx context.Context, env *secEnv, noPasswordOnly bool) edgeproto.SecurityCheck {
	lines, out := secReadSudoers(ctx, env)
	for _, line := range lines {
		if !noPasswordOnly || line.noPasswordAll {
			summary := line.text
			if noPasswordOnly {
				summary = line.filename + " NOPASSWD: ALL"
			}
			out.Items = append(out.Items, edgeproto.SecurityItem{
				Key:      line.filename + "#" + line.hash,
				Summary:  summary,
				Evidence: []string{secSecurityEvidence(line.filename, line.number, line.text)},
			})
		}
	}
	return out
}
