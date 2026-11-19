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

func secSecurityReadPasswd(ctx context.Context, env *secEnv) ([]secSecurityLoginAccount, edgeproto.SecurityCheck) {
	type result struct {
		accounts []secSecurityLoginAccount
		check    edgeproto.SecurityCheck
	}
	snapshot := secCached(env, "security:passwd", func() result {
		out := edgeproto.SecurityCheck{State: edgeproto.SecurityOK, Source: secPasswdPath}
		source, err := secSecurityOpenFile(ctx, env, secPasswdPath)
		if err != nil {
			out.State, out.Detail = edgeproto.SecurityFailed, secSecurityError(err, secPasswdPath)
			if errors.Is(err, fs.ErrNotExist) {
				out.Detail = secDetail("not_found", secPasswdPath)
			}
			return result{check: out}
		}
		defer source.Close()
		var accounts []secSecurityLoginAccount
		full := false
		size, truncated, err := secSecurityReadLines(ctx, source, 4<<20, func(lineNumber int, line string, _ bool) {
			if full {
				return
			}
			fields := strings.SplitN(strings.TrimSuffix(line, "\r"), ":", 8)
			if len(fields) != 7 || fields[0] == "" || strings.ContainsAny(fields[0][:1], "+-") {
				return
			}
			uid, uidErr := strconv.ParseUint(fields[2], 10, 32)
			gid, gidErr := strconv.ParseUint(fields[3], 10, 32)
			if uidErr != nil || gidErr != nil {
				return
			}
			if len(accounts) == 2000 {
				full = true
				return
			}
			accounts = append(accounts, secSecurityLoginAccount{
				name: strings.Clone(fields[0]), uid: uint32(uid), gid: uint32(gid),
				home: strings.Clone(fields[5]), shell: strings.Clone(fields[6]), line: lineNumber,
			})
		})
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, secPasswdPath), false)
			if size == 0 {
				out.State = edgeproto.SecurityFailed
			}
		}
		if truncated || full {
			secSecurityProblem(&out, secDetail("truncated", secPasswdPath), true)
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
				Summary:  secSecurityText(account.name + " uid=0"),
				Evidence: []string{secSecurityEvidence(secPasswdPath, account.line, secRedact(fmt.Sprintf("%s:***:0:%d", account.name, account.gid)))},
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
				Summary:     secSecurityText(fmt.Sprintf("%s uid=%d gid=%d", account.name, account.uid, account.gid)),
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
		source, err := secSecurityOpenFile(ctx, env, secSecurityShadowPath)
		if errors.Is(err, fs.ErrNotExist) {
			out.State, out.Detail = edgeproto.SecurityNotApplicable, "not_found"
			return result{check: out}
		}
		defer source.Close()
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
		loginAccounts := make(map[string]bool, len(accounts))
		for _, account := range accounts {
			loginAccounts[account.name] = account.canLogIn()
		}
		var shadow []secSecurityShadowAccount
		size, truncated, err := secSecurityReadLines(ctx, source, 4<<20, func(lineNumber int, line string, _ bool) {
			fields := strings.SplitN(line, ":", 6)
			if len(fields) < 2 || !loginAccounts[fields[0]] {
				return
			}
			delete(loginAccounts, fields[0])
			account := secSecurityShadowAccount{name: strings.Clone(fields[0]), line: lineNumber, empty: fields[1] == ""}
			if len(fields) >= 5 && !strings.HasPrefix(fields[1], "!") && !strings.HasPrefix(fields[1], "*") {
				days, err := strconv.ParseUint(fields[4], 10, 64)
				account.neverExpires = fields[4] == "" || (err == nil && days >= 99999)
			}
			// Retain only the classification, never the password field.
			shadow = append(shadow, account)
		})
		if err != nil {
			secSecurityProblem(&out, secSecurityError(err, secSecurityShadowPath), false)
			if size == 0 {
				out.State = edgeproto.SecurityFailed
			}
		}
		if truncated {
			secSecurityProblem(&out, secDetail("truncated", secSecurityShadowPath), true)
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
				Summary:  secSecurityText(account.name + " password=empty"),
				Evidence: []string{secSecurityEvidence(secSecurityShadowPath, account.line, secRedact(account.name+"::"))},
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
				evidence = append(evidence, secSecurityText(account.name))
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
