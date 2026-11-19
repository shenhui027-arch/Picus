package edge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

type secSecurityLoginAccount struct {
	name, home, shell string
	uid, gid          uint32
	line              int
}

func (a secSecurityLoginAccount) canLogIn() bool {
	// An empty shell selects the system's default shell.
	switch path.Base(a.shell) {
	case "nologin", "false", "sync", "shutdown", "halt":
		return false
	default:
		return true
	}
}

func secSecurityAccountLines(data []byte, truncated bool) string {
	lines := string(data)
	if truncated {
		return lines[:strings.LastIndexByte(lines, '\n')+1]
	}
	return lines
}

func secSecurityReadPasswd(ctx context.Context, env *secEnv) ([]secSecurityLoginAccount, edgeproto.SecurityCheck) {
	type result struct {
		accounts []secSecurityLoginAccount
		check    edgeproto.SecurityCheck
	}
	snapshot := secCached(env, "security:passwd", func() result {
		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: secPasswdPath}
		data, truncated, err := secSecurityReadFile(ctx, env, secPasswdPath, 4<<20)
		if err != nil {
			out.State, out.Detail = edgeproto.SecurityFailed, secSecurityError(err, secPasswdPath)
			if errors.Is(err, fs.ErrNotExist) {
				out.Detail = secDetail("not_found", secPasswdPath)
			}
			return result{check: out}
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", secPasswdPath), true)
		}
		var accounts []secSecurityLoginAccount
		lineNumber := 0
		for line := range strings.SplitSeq(secSecurityAccountLines(data, truncated), "\n") {
			if ctx.Err() != nil {
				secSecurityProblem(&out, "timeout", false)
				break
			}
			lineNumber++
			fields := strings.SplitN(strings.TrimSuffix(line, "\r"), ":", 8)
			if len(fields) != 7 || fields[0] == "" || strings.ContainsAny(fields[0][:1], "+-") {
				continue
			}
			uid, uidErr := strconv.ParseUint(fields[2], 10, 32)
			gid, gidErr := strconv.ParseUint(fields[3], 10, 32)
			if uidErr != nil || gidErr != nil {
				continue
			}
			if len(accounts) == 2000 {
				secSecurityProblem(&out, secDetail("truncated", secPasswdPath), true)
				break
			}
			accounts = append(accounts, secSecurityLoginAccount{
				name: strings.Clone(fields[0]), uid: uint32(uid), gid: uint32(gid),
				home: strings.Clone(fields[5]), shell: strings.Clone(fields[6]), line: lineNumber,
			})
		}
		return result{accounts: accounts, check: out}
	})
	return snapshot.accounts, snapshot.check
}

func secAccountUID0(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	accounts, out := secSecurityReadPasswd(ctx, env)
	for _, account := range accounts {
		if account.uid == 0 && account.name != "root" {
			out.Items = append(out.Items, edgeproto.SecurityItem{
				Key:      account.name,
				Summary:  account.name + " uid=0",
				Evidence: []string{fmt.Sprintf("%s:%d: %s:***:0:%d", secPasswdPath, account.line, account.name, account.gid)},
			})
		}
	}
	return out
}

func secAccountLoginNew(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	accounts, out := secSecurityReadPasswd(ctx, env)
	for _, account := range accounts {
		if account.canLogIn() {
			out.Items = append(out.Items, edgeproto.SecurityItem{
				Key:         account.name,
				Fingerprint: fmt.Sprintf("%d:%d:%s:%s", account.uid, account.gid, account.home, account.shell),
				Summary:     fmt.Sprintf("%s uid=%d gid=%d", account.name, account.uid, account.gid),
			})
		}
	}
	return out
}

const secSecurityShadowPath = "/etc/shadow"

type secSecurityShadowAccount struct {
	name                string
	line                int
	empty, neverExpires bool
}

func secSecurityReadShadow(ctx context.Context, env *secEnv) ([]secSecurityShadowAccount, edgeproto.SecurityCheck) {
	type result struct {
		accounts []secSecurityShadowAccount
		check    edgeproto.SecurityCheck
	}
	snapshot := secCached(env, "security:shadow", func() result {
		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: secSecurityShadowPath}
		data, truncated, err := secSecurityReadFile(ctx, env, secSecurityShadowPath, 4<<20)
		if errors.Is(err, fs.ErrNotExist) {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "not_found"
			return result{check: out}
		}
		if err != nil {
			out.State, out.Detail = edgeproto.SecurityFailed, secSecurityError(err, secSecurityShadowPath)
			return result{check: out}
		}
		accounts, passwd := secSecurityReadPasswd(ctx, env)
		if passwd.State == edgeproto.SecurityFailed {
			out.State, out.Detail = passwd.State, passwd.Detail
			return result{check: out}
		}
		if passwd.State == edgeproto.SecurityDegraded {
			secSecurityProblem(&out, passwd.Detail, passwd.Truncated)
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", secSecurityShadowPath), true)
		}

		loginAccounts := make(map[string]bool, len(accounts))
		for _, account := range accounts {
			loginAccounts[account.name] = account.canLogIn()
		}
		var shadow []secSecurityShadowAccount
		lineNumber := 0
		for line := range strings.SplitSeq(secSecurityAccountLines(data, truncated), "\n") {
			if ctx.Err() != nil {
				secSecurityProblem(&out, "timeout", false)
				break
			}
			lineNumber++
			fields := strings.SplitN(line, ":", 6)
			if len(fields) < 2 || !loginAccounts[fields[0]] {
				continue
			}
			delete(loginAccounts, fields[0])
			account := secSecurityShadowAccount{name: strings.Clone(fields[0]), line: lineNumber, empty: fields[1] == ""}
			if len(fields) >= 5 && !strings.HasPrefix(fields[1], "!") && !strings.HasPrefix(fields[1], "*") {
				days, err := strconv.ParseUint(fields[4], 10, 64)
				account.neverExpires = fields[4] == "" || (err == nil && days >= 99999)
			}
			// Retain only the classification, never the password field.
			shadow = append(shadow, account)
		}
		return result{accounts: shadow, check: out}
	})
	return snapshot.accounts, snapshot.check
}

func secAccountEmptyPassword(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	accounts, out := secSecurityReadShadow(ctx, env)
	for _, account := range accounts {
		if account.empty {
			out.Items = append(out.Items, edgeproto.SecurityItem{
				Key:      account.name,
				Summary:  account.name + " password=empty",
				Evidence: []string{fmt.Sprintf("%s:%d: %s::", secSecurityShadowPath, account.line, account.name)},
			})
		}
	}
	return out
}

func secAccountPasswordNeverExpires(ctx context.Context, env *secEnv, _ edgeproto.SecurityScanParams) edgeproto.SecurityCheck {
	accounts, out := secSecurityReadShadow(ctx, env)
	var evidence []string
	count := 0
	for _, account := range accounts {
		if account.neverExpires {
			count++
			if len(evidence) < edgeproto.MaxSecurityEvidenceLines {
				evidence = append(evidence, account.name)
			}
		}
	}
	if count > 0 {
		text := strconv.Itoa(count)
		out.Items = []edgeproto.SecurityItem{{
			Key:      "accounts",
			Summary:  "count=" + text,
			Evidence: evidence,
			Attrs:    map[string]string{"count": text},
		}}
	}
	return out
}
