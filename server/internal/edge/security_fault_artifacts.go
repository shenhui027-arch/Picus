package edge

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

var secFaultABRTSuffix = regexp.MustCompile("-[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{2}:[0-9]{2}:[0-9]{2}(\\.[0-9]+)?-[0-9]+$")

func secFaultCoreName(source, name string) string {
	switch source {
	case "/var/lib/systemd/coredump":
		name, ok := strings.CutPrefix(name, "core.")
		if !ok {
			return ""
		}
		switch path.Ext(name) {
		case ".zst", ".lz4", ".xz", ".gz":
			name = strings.TrimSuffix(name, path.Ext(name))
		}
		fields := strings.Split(name, ".")
		if len(fields) < 5 {
			return ""
		}
		// Only the four trailing fields have fixed positions; comm can contain dots.
		return strings.Join(fields[:len(fields)-4], ".")
	case "/var/spool/abrt":
		return secFaultABRTSuffix.ReplaceAllString(name, "")
	default:
		base, ok := strings.CutSuffix(name, ".crash")
		if !ok {
			return ""
		}
		if ext := path.Ext(base); len(ext) > 1 {
			if _, err := strconv.ParseUint(ext[1:], 10, 64); err == nil {
				base = strings.TrimSuffix(base, ext)
			}
		}
		return base
	}
}

func secFaultABRTProgram(env *secEnv, dir string) string {
	for _, file := range []string{"executable", "cmdline"} {
		data, truncated, err := secFaultRead(env, dir+"/"+file, 4<<10)
		if err != nil {
			continue
		}
		program := strings.TrimSpace(string(data))
		if file == "cmdline" {
			if first, _, found := strings.Cut(program, "\x00"); found {
				program, truncated = first, false
			} else if end := strings.IndexAny(program, " \t\r\n"); end >= 0 {
				program, truncated = program[:end], false
			}
		}
		if !truncated && path.IsAbs(program) {
			if name := path.Base(program); name != "/" {
				return name
			}
		}
	}
	return ""
}

func secRecentCoreDumps(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const systemd, crash, abrt = "/var/lib/systemd/coredump", "/var/crash", "/var/spool/abrt"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: systemd + ", " + crash + ", " + abrt}
	type coreGroup struct {
		count  int
		latest time.Time
		path   string
	}
	groups := make(map[string]*coreGroup)
	now := secFaultNow(env)
	start := now.Add(-24 * time.Hour)
	remaining, readRoots := 10000, 0
	var scan func(source, dir string, root bool)
	scan = func(source, dir string, root bool) {
		truncated, err := secFaultReadDir(ctx, env, dir, &remaining, func(entry fs.DirEntry) {
			filename := dir + "/" + entry.Name()
			if entry.IsDir() && source == crash {
				if root {
					scan(source, filename, false)
				} else {
					secFaultIssue(&out, secDetail("truncated", filename), true)
				}
				return
			}
			switch path.Ext(entry.Name()) {
			case ".upload", ".uploaded", ".lock", ".tmp", ".partial":
				return
			}
			name := secFaultCoreName(source, entry.Name())
			if name == "" && source != abrt {
				return
			}
			info, err := entry.Info()
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					secFaultIssue(&out, secFaultError(err, filename), false)
				}
				return
			}
			at := info.ModTime()
			if (!info.Mode().IsRegular() && !(source == abrt && entry.IsDir())) || at.Before(start) || at.After(now) {
				return
			}
			if source == abrt && entry.IsDir() {
				if program := secFaultABRTProgram(env, filename); program != "" {
					name = program
				}
			}
			if name == "" {
				return
			}
			group := groups[name]
			if group == nil {
				if len(groups) == edgeproto.MaxSecurityItems {
					secFaultIssue(&out, secDetail("truncated", dir), true)
					return
				}
				group = &coreGroup{}
				groups[name] = group
			}
			group.count++
			if at.After(group.latest) {
				group.latest, group.path = at, filename
			}
		})
		switch {
		case truncated:
			readRoots++
			secFaultIssue(&out, secDetail("truncated", dir), true)
		case err == nil:
			readRoots++
		case !errors.Is(err, fs.ErrNotExist):
			secFaultIssue(&out, secFaultError(err, dir), false)
		}
	}
	for _, dir := range []string{systemd, crash, abrt} {
		if ctx.Err() != nil {
			break
		}
		scan(dir, dir, true)
	}
	if readRoots == 0 {
		if out.State == edgeproto.SecurityOK {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "not_found"
		} else {
			out.State = edgeproto.SecurityFailed
		}
	}
	for name, group := range groups {
		count, latest := strconv.Itoa(group.count), group.latest.UTC().Format(time.RFC3339)
		out.Items = append(out.Items, edgeproto.SecurityItem{
			Key: name, Summary: secText(secRedact(name)+": "+count, edgeproto.MaxSecurityText),
			Evidence: []string{secText(group.path+" "+latest, edgeproto.MaxSecurityText)},
			Attrs:    map[string]string{"count": count, "latest": latest},
		})
	}
	return out
}

func secLocalCertExpiring(ctx context.Context, env *secEnv, p edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	const let = "/etc/letsencrypt/live"
	const ssl = "/etc/ssl/certs"
	out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: "/etc"}
	now := secFaultNow(env)
	cutoff := now.Add(time.Duration(secParam(p, hostrules.LocalCertExpiring, "days_max") * float64(24*time.Hour)))
	files, entries, readRoots := 500, 10000, 0
	readCert := func(filename string) {
		if files == 0 {
			secFaultIssue(&out, secDetail("truncated", filename), true)
			return
		}
		files--
		actual, err := secFaultFollow(env, filename)
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err != nil {
			secFaultIssue(&out, secFaultError(err, filename), false)
			return
		}
		data, truncated, err := secFaultRead(env, actual, 1<<20)
		switch {
		case truncated:
			secFaultIssue(&out, secDetail("truncated", filename), true)
			return
		case errors.Is(err, fs.ErrNotExist):
			return
		case err != nil:
			secFaultIssue(&out, secFaultError(err, filename), false)
			return
		}
		for len(data) != 0 && ctx.Err() == nil {
			block, rest := pem.Decode(data)
			if block == nil {
				return
			}
			data = rest
			if block.Type != "CERTIFICATE" {
				continue
			}
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				secFaultIssue(&out, filename, false)
				return
			}
			if !cert.IsCA && !cert.NotAfter.After(cutoff) {
				days := strconv.FormatFloat(cert.NotAfter.Sub(now).Hours()/24, 'f', -1, 64)
				notAfter := cert.NotAfter.UTC().Format(time.RFC3339)
				subject := secText(secRedact(cert.Subject.String()), edgeproto.MaxSecurityText)
				out.Items = append(out.Items, edgeproto.SecurityItem{
					Key: filename, Summary: filename + ": " + notAfter,
					Attrs: map[string]string{"not_after": notAfter, "days": days, "subject": subject},
				})
			}
			return
		}
	}
	var walk func(root, dir string, depth int)
	walk = func(root, dir string, depth int) {
		truncated, err := secFaultReadDir(ctx, env, dir, &entries, func(entry fs.DirEntry) {
			filename := dir + "/" + entry.Name()
			switch {
			case root == let:
				if entry.IsDir() {
					readCert(filename + "/cert.pem")
				}
			case entry.IsDir() && depth > 0:
				walk(root, filename, depth-1)
			case entry.IsDir():
				if root == "/etc/nginx" || root == "/etc/httpd" || root == "/etc/apache2" {
					secFaultIssue(&out, secDetail("truncated", filename), true)
				}
			default:
				name := entry.Name()
				ext := path.Ext(name)
				if ext != ".crt" && !(root == "/etc/nginx" && ext == ".pem") {
					return
				}
				if strings.HasPrefix(name, "ca-bundle") || name == "ca-certificates.crt" ||
					(root == ssl && entry.Type()&fs.ModeSymlink != 0) {
					return
				}
				if entry.Type().IsRegular() || entry.Type()&fs.ModeSymlink != 0 {
					readCert(filename)
				}
			}
		})
		switch {
		case truncated:
			readRoots++
			secFaultIssue(&out, secDetail("truncated", dir), true)
		case err == nil:
			readRoots++
		case !errors.Is(err, fs.ErrNotExist):
			secFaultIssue(&out, secFaultError(err, dir), false)
		}
	}
	for _, root := range []string{let, "/etc/pki/tls/certs", ssl} {
		walk(root, root, 0)
	}
	for _, root := range []string{"/etc/nginx", "/etc/httpd", "/etc/apache2"} {
		walk(root, root, 3)
	}
	if readRoots == 0 && out.State == edgeproto.SecurityDegraded && !out.Truncated {
		out.State = edgeproto.SecurityFailed
	}
	return out
}
