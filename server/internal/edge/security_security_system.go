package edge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"unicode"

	"picus/internal/edgeproto"
)

func secSELinuxDisabled(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const configPath = "/etc/selinux/config"
	const runtimePath = "/sys/fs/selinux/enforce"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: configPath}
	data, truncated, err := secSecurityReadFile(ctx, env, configPath, 64<<10)
	configReadable := err == nil
	switch {
	case errors.Is(err, fs.ErrNotExist):
		out.State, out.Detail = edgeproto.SecurityNotApplicable, "no_selinux"
		return out
	case err != nil:
		secSecurityProblem(&out, secSecurityError(err, configPath), false)
		data = nil
	case truncated:
		secSecurityProblem(&out, secDetail("truncated", configPath), true)
	}

	var config, configLine string
	lineNo := 0
	for line := range strings.SplitSeq(secSystemConfigText(data, truncated), "\n") {
		if ctx.Err() != nil {
			return out
		}
		lineNo++
		setting, _, _ := strings.Cut(line, "#")
		key, value, ok := strings.Cut(setting, "=")
		if !ok || strings.TrimSpace(key) != "SELINUX" {
			continue
		}
		switch mode := strings.ToLower(strings.TrimSpace(value)); mode {
		case "disabled", "enforcing", "permissive":
			config = mode
			configLine = fmt.Sprintf("%s:%d: %s", configPath, lineNo, secSecurityRedact(setting))
		}
	}

	var runtime string
	data, truncated, err = secSecurityReadFile(ctx, env, runtimePath, 64)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// A disabled kernel does not have a mounted selinuxfs.
	case err != nil:
		secSecurityProblem(&out, secSecurityError(err, runtimePath), false)
	case truncated:
		secSecurityProblem(&out, secDetail("truncated", runtimePath), true)
	default:
		out.Source += ", " + runtimePath
		if value := strings.TrimSpace(string(data)); value == "0" || value == "1" {
			runtime = value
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
			item.Evidence = append(item.Evidence, runtimePath+":1: "+runtime)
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
		out.Items = []edgeproto.SecurityItem{{
			Key:      "randomize_va_space",
			Summary:  "randomize_va_space=" + value,
			Evidence: []string{pathname + ":1: " + value},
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
		data, truncated, err := secSecurityReadFile(ctx, env, pathname, 256<<10)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, pathname), false)
			continue
		}
		read = true
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", pathname), true)
		}
		secNFSExportFile(ctx, &out, seen, pathname, secSystemConfigText(data, truncated))
	}
	if !read && out.State == edgeproto.SecurityDegraded && !out.Truncated {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

func secNFSExportFile(ctx context.Context, out *edgeproto.SecurityCheck, seen map[string]bool, pathname, text string) {
	var logical strings.Builder
	var first, lineNo int
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if ctx.Err() != nil {
			return
		}
		lineNo++
		if first == 0 {
			first = lineNo
		}
		end := secUnquotedIndex(line, false, func(r rune) bool { return r == '#' })
		physical := strings.TrimRightFunc(line[:end], unicode.IsSpace)
		part, continued := strings.CutSuffix(physical, "\\")
		logical.WriteString(part)
		if continued {
			continue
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
	}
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
			evidence = []string{fmt.Sprintf("%s:%d: %s", pathname, first, secSecurityRedact(statement))}
		}
		summary := key
		if unsafe {
			summary += " (no_root_squash)"
		}
		out.Items = append(out.Items, edgeproto.SecurityItem{Key: key, Summary: summary, Evidence: evidence})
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
		data, truncated, err := secSecurityReadFile(ctx, env, pathname, 256<<10)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, pathname), false)
			continue
		}
		read = true
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", pathname), true)
		}
		lineNo := 0
		for line := range strings.SplitSeq(secSystemConfigText(data, truncated), "\n") {
			if ctx.Err() != nil {
				break
			}
			lineNo++
			end := secUnquotedIndex(line, true, func(r rune) bool { return r == '#' })
			setting := strings.TrimSpace(line[:end])
			summary := "anonymous_enable=YES"
			if path.Base(pathname) == "vsftpd.conf" {
				key, value, ok := strings.Cut(setting, "=")
				if !ok || strings.TrimSpace(key) != "anonymous_enable" || !strings.EqualFold(strings.TrimSpace(value), "YES") {
					continue
				}
			} else {
				opening, _, ok := strings.Cut(setting, ">")
				field, _ := secField(opening, false)
				if !ok || !strings.EqualFold(field, "<Anonymous") {
					continue
				}
				summary = "<Anonymous>"
			}
			out.Items = append(out.Items, edgeproto.SecurityItem{
				Key:      pathname,
				Summary:  pathname + ": " + summary,
				Evidence: []string{fmt.Sprintf("%s:%d: %s", pathname, lineNo, secSecurityRedact(line[:end]))},
			})
			break
		}
	}
	if !read && out.State == edgeproto.SecurityDegraded && !out.Truncated {
		out.State = edgeproto.SecurityFailed
	}
	return out
}

func secSystemConfigText(data []byte, truncated bool) string {
	text := string(data)
	if truncated {
		// The last physical line may be missing its decisive setting or option.
		if last := strings.LastIndexByte(text, '\n'); last >= 0 {
			return text[:last]
		}
		return ""
	}
	return text
}
