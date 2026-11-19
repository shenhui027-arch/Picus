package edge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"unicode"

	"picus/internal/edgeproto"
)

func secSELinuxDisabled(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const configPath = "/etc/selinux/config"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: configPath}
	source, err := secSecurityOpenFile(ctx, env, configPath)
	if errors.Is(err, fs.ErrNotExist) {
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_selinux"
		return out
	}
	var config, configLine string
	if err == nil {
		var truncated bool
		_, truncated, err = secSecurityReadLines(ctx, source, 64<<10, func(lineNo int, line string, _ bool) {
			setting, _, _ := strings.Cut(line, "#")
			key, value, ok := strings.Cut(setting, "=")
			if !ok || strings.TrimSpace(key) != "SELINUX" {
				return
			}
			switch mode := strings.ToLower(strings.TrimSpace(value)); mode {
			case "disabled", "enforcing", "permissive":
				config = mode
				configLine = secSecurityEvidence(configPath, lineNo, secRedact(setting))
			}
		})
		source.Close()
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", configPath), true)
		}
	}
	configReadable := err == nil
	if !configReadable {
		secSecurityProblem(&out, secSecurityError(err, configPath), false)
	}

	var runtime, runtimePath string
	for _, pathname := range []string{"/sys/fs/selinux/enforce", "/selinux/enforce"} {
		data, truncated, err := secSecurityReadFile(ctx, env, pathname, 64)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			secSecurityProblem(&out, secSecurityError(err, pathname), false)
		case truncated:
			secSecurityProblem(&out, secDetail("truncated", pathname), true)
		default:
			if value := strings.TrimSpace(string(data)); value == "0" || value == "1" {
				runtime, runtimePath = value, pathname
				out.Source += ", " + pathname
			}
		}
		if runtime != "" {
			break
		}
	}
	if !configReadable && runtime == "" && !out.Truncated {
		out.State = edgeproto.SecurityFailed
		return out
	}
	if config == "disabled" || runtime == "0" {
		item := edgeproto.SecurityItem{
			Key:     "selinux",
			Summary: fmt.Sprintf("SELINUX=%s enforce=%s", config, runtime),
			Attrs:   map[string]string{"config": config, "runtime": runtime},
		}
		if configLine != "" {
			item.Evidence = append(item.Evidence, configLine)
		}
		if runtime != "" {
			item.Evidence = append(item.Evidence, secSecurityEvidence(runtimePath, 1, secRedact(runtime)))
		}
		out.Items = append(out.Items, item)
	}
	return out
}

func secASLRDisabled(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const pathname = "/proc/sys/kernel/randomize_va_space"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: pathname}
	data, truncated, err := secSecurityReadFile(ctx, env, pathname, 64)
	switch {
	case err != nil:
		out.State, out.Detail = edgeproto.SecurityFailed, secSecurityError(err, pathname)
		return out
	case truncated:
		secSecurityProblem(&out, secDetail("truncated", pathname), true)
		return out
	}
	value := strings.TrimSpace(string(data))
	number, err := strconv.Atoi(value)
	if err != nil {
		out.State, out.Detail = edgeproto.SecurityFailed, secDetail("not_found", pathname)
		return out
	}
	if number != 2 {
		value = secRedact(value)
		out.Items = []edgeproto.SecurityItem{{
			Key:      "randomize_va_space",
			Summary:  "randomize_va_space=" + value,
			Evidence: []string{secSecurityEvidence(pathname, 1, value)},
		}}
	}
	return out
}

func secNFSExportInsecure(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const mainPath = "/etc/exports"
	const dir = "/etc/exports.d"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: mainPath + ", " + dir}
	entries, truncated, err := secSecurityReadDir(ctx, env, dir, 256)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		secSecurityProblem(&out, secSecurityError(err, dir), false)
	}
	if truncated {
		secSecurityProblem(&out, secDetail("truncated", dir), true)
	}
	paths := []string{mainPath}
	for _, entry := range entries {
		if !entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && strings.HasSuffix(entry.Name(), ".exports") {
			paths = append(paths, path.Join(dir, entry.Name()))
		}
	}

	read := false
	seen := make(map[string]bool)
	for _, pathname := range paths {
		if ctx.Err() != nil {
			break
		}
		source, err := secSecurityOpenFile(ctx, env, pathname)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, pathname), false)
			continue
		}
		size, truncated, err := secNFSExportFile(ctx, &out, seen, pathname, source)
		source.Close()
		read = read || err == nil || size > 0
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, pathname), false)
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", pathname), true)
		}
	}
	if !read && out.State == edgeproto.SecurityDegraded && !out.Truncated {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

func secNFSExportFile(ctx context.Context, out *edgeproto.SecurityCheck, seen map[string]bool, pathname string, source io.Reader) (int64, bool, error) {
	var logical strings.Builder
	var first int
	return secSecurityReadLines(ctx, source, 256<<10, func(lineNo int, line string, long bool) {
		if first == 0 {
			first = lineNo
		}
		end := secUnquotedIndex(line, false, func(r rune) bool { return r == '#' })
		physical := strings.TrimRightFunc(line[:end], unicode.IsSpace)
		part, continued := strings.CutSuffix(physical, "\\")
		logical.WriteString(part[:min(len(part), secSecurityMaxLine-logical.Len())])
		if continued && !long {
			return
		}

		statement := logical.String()
		export, clients := secField(statement, false)
		if strings.HasPrefix(export, "\"") {
			if unquoted, err := strconv.Unquote(export); err == nil {
				export = unquoted
			}
		}
		if path.IsAbs(export) {
			secNFSExportClients(ctx, out, seen, pathname, export, clients, first, statement)
		}
		logical.Reset()
		first = 0
	})
}

func secNFSExportClients(ctx context.Context, out *edgeproto.SecurityCheck, seen map[string]bool, pathname, export, clients string, first int, statement string) {
	defaults := ""
	var evidence []string
	for rest := strings.TrimSpace(clients); rest != ""; rest = strings.TrimSpace(rest) {
		if ctx.Err() != nil {
			return
		}
		end := strings.IndexFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || r == '(' })
		if end < 0 {
			end = len(rest)
		}
		client := rest[:end]
		rest = rest[end:]
		var options string
		if strings.HasPrefix(rest, "(") {
			var closed bool
			options, rest, closed = strings.Cut(rest[1:], ")")
			if !closed {
				return
			}
		}
		if strings.HasPrefix(client, "-") {
			defaults = client[1:]
			continue
		}
		// An option list separated from its client by whitespace applies to all clients.
		if client == "" {
			client = "*"
		}
		unsafe := false
		for option := range strings.SplitSeq(defaults+","+options, ",") {
			if strings.TrimSpace(option) == "no_root_squash" {
				unsafe = true
				break
			}
		}
		if !unsafe && client != "*" {
			continue
		}
		key := export + " " + client
		if seen[key] {
			continue
		}
		if len(seen) == edgeproto.MaxSecurityItems {
			secSecurityProblem(out, secDetail("truncated", pathname), true)
			return
		}
		seen[key] = true
		if evidence == nil {
			evidence = []string{secSecurityEvidence(pathname, first, secRedact(statement))}
		}
		summary := secRedact(key)
		if unsafe {
			summary += " (no_root_squash)"
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{Key: key, Summary: secSecurityText(summary), Evidence: evidence})
	}
}

func secFTPAnonymous(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	paths := []string{"/etc/vsftpd.conf", "/etc/vsftpd/vsftpd.conf", "/etc/proftpd/proftpd.conf", "/etc/proftpd.conf"}
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: strings.Join(paths, ", ")}
	read := false
	for _, pathname := range paths {
		if ctx.Err() != nil {
			break
		}
		source, err := secSecurityOpenFile(ctx, env, pathname)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, pathname), false)
			continue
		}
		found := false
		size, truncated, err := secSecurityReadLines(ctx, source, 256<<10, func(lineNo int, line string, _ bool) {
			if found {
				return
			}
			end := secUnquotedIndex(line, true, func(r rune) bool { return r == '#' })
			setting := strings.TrimSpace(line[:end])
			summary := "anonymous_enable=YES"
			if path.Base(pathname) == "vsftpd.conf" {
				key, value, ok := strings.Cut(setting, "=")
				if !ok || strings.TrimSpace(key) != "anonymous_enable" || !strings.EqualFold(strings.TrimSpace(value), "YES") {
					return
				}
			} else {
				opening, _, ok := strings.Cut(setting, ">")
				field, _ := secField(opening, false)
				if !ok || !strings.EqualFold(field, "<Anonymous") {
					return
				}
				summary = "<Anonymous>"
			}
			out.Items = append(out.Items, edgeproto.SecurityItem{
				Key:      pathname,
				Summary:  pathname + ": " + summary,
				Evidence: []string{secSecurityEvidence(pathname, lineNo, secRedact(line[:end]))},
			})
			found = true
		})
		source.Close()
		read = read || err == nil || size > 0
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, pathname), false)
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", pathname), true)
		}
	}
	if !read && out.State == edgeproto.SecurityDegraded && !out.Truncated {
		out.State = edgeproto.SecurityFailed
	}
	return out
}
