package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

// A well-formed ed25519 public key blob (not a real key); the fingerprint is checked for shape
// and stability.
const secTestKey = "AAAAC3NzaC1lZDI1NTE5AAAAIHBpY3VzLWVkZ2UtdGVzdC1rZXktMDEyMzQ1Njc4OWFi"

var secTestNow = time.Date(2026, 11, 19, 10, 30, 0, 0, time.UTC)

// secSample writes files (host path -> content) under a fresh directory and returns an env on it.
func secSample(t *testing.T, files map[string]string) *secEnv {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// In a sample with a /proc, the Edge shares pid 1's network namespace, as a host Edge does, and
	// pid 1 sees the sample's /proc/net tables unless a test gives it tables of its own.
	proc := filepath.Join(root, "proc")
	if _, err := os.Stat(proc); err == nil {
		for _, pid := range []string{"self", "1"} {
			dir := filepath.Join(proc, pid, "ns")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("net:[4026531840]", filepath.Join(dir, "net")); err != nil && !os.IsExist(err) {
				t.Fatal(err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(proc, "net")); err == nil {
		if _, err := os.Lstat(filepath.Join(proc, "1", "net")); os.IsNotExist(err) {
			if err := os.Symlink("../net", filepath.Join(proc, "1", "net")); err != nil {
				t.Fatal(err)
			}
		}
	}
	return &secEnv{root: filepath.ToSlash(root), proc: filepath.ToSlash(proc), now: func() time.Time { return secTestNow }}
}

func secRun(t *testing.T, env *secEnv, id string) edgeproto.SecurityCheck {
	t.Helper()
	return secRunWithParams(t, env, id, nil)
}

func secRunWithParams(t *testing.T, env *secEnv, id string, params edgeproto.CheckParams) edgeproto.SecurityCheck {
	t.Helper()
	res := runSecurityScan(context.Background(), env, edgeproto.SecurityScanParams{
		Checks: []string{id}, AuthWindowSeconds: 1800, CheckParams: params,
	})
	if len(res.Checks) != 1 || res.Checks[0].ID != id {
		t.Fatalf("checks = %+v", res.Checks)
	}
	return res.Checks[0]
}

// faStat is a /proc/<pid>/stat line; the fields the scan reads are state, ppid, utime, stime and
// starttime (fields 3, 4, 14, 15 and 22).
func faStat(pid int, comm string, state byte, ppid int, utime, stime, start uint64) string {
	return fmt.Sprintf("%d (%s) %c %d %d %d 0 -1 4194304 0 0 0 0 %d %d 0 0 20 0 1 0 %d 0 0 0\n",
		pid, comm, state, ppid, pid, pid, utime, stime, start)
}

func secKeys(c edgeproto.SecurityCheck) []string {
	keys := make([]string, len(c.Items))
	for i, item := range c.Items {
		keys[i] = item.Key
	}
	return keys
}

func sshVersion(v string) func(context.Context, []string) ([]byte, error) {
	return func(_ context.Context, argv []string) ([]byte, error) {
		if len(argv) == 2 && argv[0] == "ssh" && argv[1] == "-V" {
			return []byte(v + ", OpenSSL 1.0.2k-fips\n"), nil
		}
		return nil, errors.New("not found")
	}
}

// sshdFindings runs the three sshd rules and names what they report as "<rule>/<key>", with the
// state they share.
func sshdFindings(t *testing.T, env *secEnv) (state, detail string, got []string) {
	t.Helper()
	ids := []string{hostrules.SSHEmptyPasswords, hostrules.SSHRootLogin, hostrules.SSHPasswordAuth}
	res := runSecurityScan(context.Background(), env, edgeproto.SecurityScanParams{Checks: ids})
	got = []string{}
	for i, c := range res.Checks {
		if i == 0 {
			state, detail = c.State, c.Detail
		} else if c.State != state || c.Detail != detail {
			t.Fatalf("sshd rules disagree: %+v", res.Checks)
		}
		for _, item := range c.Items {
			if len(item.Evidence) == 0 {
				t.Fatalf("%s/%s has no evidence", c.ID, item.Key)
			}
			got = append(got, c.ID+"/"+item.Key)
		}
	}
	return state, detail, got
}

func TestSecuritySSHDConfig(t *testing.T) {
	const (
		empty    = hostrules.SSHEmptyPasswords + "/permit_empty_passwords"
		root     = hostrules.SSHRootLogin + "/permit_root_login"
		password = hostrules.SSHPasswordAuth + "/password_authentication"
	)
	cases := []struct {
		name   string
		files  map[string]string
		run    func(context.Context, []string) ([]byte, error)
		state  string
		detail string
		want   []string
		value  string // the root login value reported, when root login is
	}{
		{name: "root login with the password default", files: map[string]string{"/etc/ssh/sshd_config": "Port 22\nPermitRootLogin yes\n"},
			state: edgeproto.SecurityOK, want: []string{root, password}, value: "yes"},
		{name: "keys only", files: map[string]string{"/etc/ssh/sshd_config": "PermitRootLogin yes\nPasswordAuthentication no # keys\n"},
			state: edgeproto.SecurityOK, want: []string{root}, value: "yes"},
		{name: "first value wins through include", files: map[string]string{
			"/etc/ssh/sshd_config":                "Include sshd_config.d/*.conf\nPermitEmptyPasswords no\nPermitRootLogin yes\nPasswordAuthentication no\n",
			"/etc/ssh/sshd_config.d/50-site.conf": "permitemptypasswords = \"yes\"\nPermitRootLogin without-password\n",
		}, state: edgeproto.SecurityOK, want: []string{empty, root}, value: "prohibit-password"},
		{name: "root login off", files: map[string]string{"/etc/ssh/sshd_config": "PermitRootLogin no\nPasswordAuthentication no\nMatch User backup\nPermitRootLogin yes\nPermitEmptyPasswords yes\n"},
			run: sshVersion("OpenSSH_8.9p1"), state: edgeproto.SecurityOK, want: []string{}},
		// An old release has no PermitRootLogin line and defaults to yes; a current one to keys only.
		{name: "old default", files: map[string]string{"/etc/ssh/sshd_config": "#PermitRootLogin yes\nPasswordAuthentication no\n"},
			run: sshVersion("OpenSSH_5.3p1"), state: edgeproto.SecurityOK, want: []string{root}, value: "yes"},
		{name: "current default", files: map[string]string{"/etc/ssh/sshd_config": "#PermitRootLogin yes\nPasswordAuthentication no\n"},
			run: sshVersion("OpenSSH_8.9p1"), state: edgeproto.SecurityOK, want: []string{root}, value: "prohibit-password"},
		{name: "no sshd", files: map[string]string{"/etc/hostname": "x\n"},
			state: edgeproto.SecurityNotApplicable, detail: "no_sshd", want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := secSample(t, tc.files)
			env.run = tc.run
			state, detail, got := sshdFindings(t, env)
			slices.Sort(got)
			slices.Sort(tc.want)
			if state != tc.state || detail != tc.detail || !slices.Equal(got, tc.want) {
				t.Fatalf("state %q detail %q got %v, want %q %q %v", state, detail, got, tc.state, tc.detail, tc.want)
			}
			if tc.value != "" {
				r := secRun(t, env, hostrules.SSHRootLogin)
				if r.Items[0].Attrs["value"] != tc.value || r.Items[0].Fingerprint != tc.value {
					t.Fatalf("root login value: %+v", r.Items[0])
				}
			}
		})
	}
	// Root login says whether a password would do, which decides its level.
	env := secSample(t, map[string]string{"/etc/ssh/sshd_config": "PermitRootLogin yes\nPasswordAuthentication no\n"})
	got := secRun(t, env, hostrules.SSHRootLogin)
	if len(got.Items) != 1 || got.Items[0].Attrs["password_auth"] != "no" {
		t.Fatalf("root login: %+v", got.Items)
	}
}

func TestSecurityAuthorizedKeys(t *testing.T) {
	passwd := "root:x:0:0:root:/root:/bin/bash\n" +
		"deploy:x:1000:1000::/home/deploy:/bin/bash\n" +
		"nobody:x:65534:65534::/nonexistent:/usr/sbin/nologin\n" +
		"bad line\n"
	env := secSample(t, map[string]string{
		"/etc/passwd":                       passwd,
		"/root/.ssh/authorized_keys":        "# ops\nssh-ed25519 " + secTestKey + " ops@laptop\n\nnot a key line\n",
		"/home/deploy/.ssh/authorized_keys": `from="10.0.0.0/8",command="/usr/bin/true arg" ssh-ed25519 ` + secTestKey + " ci\n",
	})
	got := secRun(t, env, hostrules.SSHAuthorizedKeys)
	if got.State != edgeproto.SecurityOK || len(got.Items) != 2 {
		t.Fatalf("state %q detail %q items %+v", got.State, got.Detail, got.Items)
	}
	byUser := map[string]edgeproto.SecurityItem{}
	for _, item := range got.Items {
		user, fp, _ := strings.Cut(item.Key, " ")
		if !strings.HasPrefix(fp, "SHA256:") || strings.Contains(fp, "=") || len(fp) != len("SHA256:")+43 {
			t.Fatalf("key %q is not <user> SHA256:<43 chars>", item.Key)
		}
		byUser[user] = item
		if raw, _ := json.Marshal(item); strings.Contains(string(raw), secTestKey) {
			t.Fatalf("item carries the key itself: %s", raw)
		}
	}
	// The same key under two accounts is two items with the same fingerprint text.
	rootFP := strings.TrimPrefix(byUser["root"].Key, "root ")
	if strings.TrimPrefix(byUser["deploy"].Key, "deploy ") != rootFP {
		t.Fatalf("fingerprints differ: %v", secKeys(got))
	}
	if byUser["root"].Fingerprint != "" || byUser["deploy"].Fingerprint == "" {
		t.Fatalf("options fingerprint: root %q deploy %q", byUser["root"].Fingerprint, byUser["deploy"].Fingerprint)
	}
	// Option values can carry secrets (a forced command's arguments): only their names are evidence.
	evidence := strings.Join(byUser["deploy"].Evidence, "\n")
	if !strings.Contains(byUser["root"].Summary, "ops@laptop") || !strings.Contains(evidence, "options: from,command") || strings.Contains(evidence, "/usr/bin/true") {
		t.Fatalf("summary %q evidence %v", byUser["root"].Summary, byUser["deploy"].Evidence)
	}

	// No keys anywhere is a clean answer; no passwd is a failure, not "no keys".
	if got := secRun(t, secSample(t, map[string]string{"/etc/passwd": passwd}), hostrules.SSHAuthorizedKeys); got.State != edgeproto.SecurityOK || len(got.Items) != 0 {
		t.Fatalf("no keys: %+v", got)
	}
	if got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "x"}), hostrules.SSHAuthorizedKeys); got.State != edgeproto.SecurityFailed {
		t.Fatalf("no passwd: %+v", got)
	}
}

// An account controls its own .ssh: a symbolic link there must not make the Edge read another file.
func TestSecurityAuthorizedKeysRefusesLinks(t *testing.T) {
	env := secSample(t, map[string]string{
		"/etc/passwd":          "root:x:0:0:root:/root:/bin/bash\nmallory:x:0:0::/home/mallory:/bin/bash\n",
		"/secret/root_only":    "ssh-ed25519 " + secTestKey + " stolen\n",
		"/home/mallory/.keep":  "",
		"/root/.ssh/.keep":     "",
		"/home/eve/.ssh/.keep": "",
	})
	root := filepath.FromSlash(env.root)
	if err := os.MkdirAll(filepath.Join(root, "home", "mallory", ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "secret", "root_only"), filepath.Join(root, "home", "mallory", ".ssh", "authorized_keys")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "secret"), filepath.Join(root, "root", ".ssh", "authorized_keys2")); err != nil {
		t.Fatal(err)
	}
	got := secRun(t, env, hostrules.SSHAuthorizedKeys)
	for _, item := range got.Items {
		if strings.Contains(item.Summary, "stolen") {
			t.Fatalf("followed a link: %+v", item)
		}
	}
}

// A login that worked after a run of failures stays reported when the address keeps failing afterwards.
func TestSecurityLoginThenMoreFailures(t *testing.T) {
	log := strings.ReplaceAll(secSyslogAuth, "Nov 19 10:12:00 web sshd[12]: Accepted publickey", "Nov 19 10:11:30 web sshd[12]: Failed password for root from 203.0.113.7 port 40006 ssh2\nNov 19 10:12:00 web sshd[12]: Accepted publickey")
	params := edgeproto.CheckParams{hostrules.SSHLoginAfterFailures: {"failed_min": 5}}
	got := secRunWithParams(t, secSample(t, map[string]string{"/var/log/auth.log": log}), hostrules.SSHLoginAfterFailures, params)
	if len(got.Items) != 1 {
		t.Fatalf("items %+v", got.Items)
	}
	if a := got.Items[0].Attrs; a["failed"] != "7" || a["failed_before"] != "6" || a["accepted"] != "1" {
		t.Fatalf("attrs %v", a)
	}
}

// Six failures from one address followed by a login, in the classic syslog form.
const secSyslogAuth = `Nov 19 09:00:00 web sshd[1]: Failed password for root from 198.51.100.9 port 4000 ssh2
Nov 19 10:10:01 web sshd[10]: Failed password for root from 203.0.113.7 port 40001 ssh2
Nov 19 10:10:02 web sshd[10]: Failed password for invalid user admin from 203.0.113.7 port 40002 ssh2
Nov 19 10:10:03 web sshd[10]: message repeated 3 times: [ Failed password for root from 203.0.113.7 port 40003 ssh2]
Nov 19 10:10:05 web sshd[10]: Failed password for invalid user oracle from 203.0.113.7 port 40004 ssh2
Nov 19 10:11:00 web sshd[11]: Accepted password for root from 203.0.113.7 port 40005 ssh2
Nov 19 10:12:00 web sshd[12]: Accepted publickey for deploy from 192.0.2.10 port 50000 ssh2: ED25519 SHA256:abc
Nov 19 10:12:30 web sshd[13]: Failed password for deploy from 192.0.2.10 port 50001 ssh2
Nov 19 10:13:00 web cron[14]: Failed password for root from 192.0.2.99 port 1 ssh2
`

func TestSecurityAuthLog(t *testing.T) {
	params := edgeproto.CheckParams{
		hostrules.SSHBruteForce:         {"failed_min": 5},
		hostrules.SSHLoginAfterFailures: {"failed_min": 5},
	}
	check := func(t *testing.T, env *secEnv, source string) {
		t.Helper()
		brute := secRunWithParams(t, env, hostrules.SSHBruteForce, params)
		if brute.State != edgeproto.SecurityOK || brute.Source != source || !slices.Equal(secKeys(brute), []string{"203.0.113.7"}) {
			t.Fatalf("bruteforce: %+v", brute)
		}
		if a := brute.Items[0].Attrs; a["failed"] != "6" || a["users"] == "" || a["window_seconds"] != "1800" {
			t.Fatalf("bruteforce attrs: %v", a)
		}
		after := secRunWithParams(t, env, hostrules.SSHLoginAfterFailures, params)
		if after.State != edgeproto.SecurityOK || !slices.Equal(secKeys(after), []string{"203.0.113.7"}) {
			t.Fatalf("login after failures: %+v", after)
		}
		if a := after.Items[0].Attrs; a["failed"] != "6" || a["accepted"] != "1" || a["accepted_users"] != "root" {
			t.Fatalf("login after failures attrs: %v", a)
		}
	}
	t.Run("auth.log", func(t *testing.T) {
		check(t, secSample(t, map[string]string{"/var/log/auth.log": secSyslogAuth}), "/var/log/auth.log")
	})
	t.Run("secure in iso form", func(t *testing.T) {
		iso := strings.NewReplacer("Nov 19 09:", "2026-11-19T09:", "Nov 19 10:", "2026-11-19T10:").Replace(secSyslogAuth)
		iso = strings.ReplaceAll(iso, " web sshd", "+00:00 web sshd")
		iso = strings.ReplaceAll(iso, " web cron", "+00:00 web cron")
		check(t, secSample(t, map[string]string{"/var/log/secure": iso}), "/var/log/secure")
	})
	t.Run("journal when no log file", func(t *testing.T) {
		env := secSample(t, map[string]string{"/etc/hostname": "x"})
		env.run = func(_ context.Context, argv []string) ([]byte, error) {
			if argv[0] != "journalctl" || !slices.Contains(argv, "_COMM=sshd") {
				return nil, errors.New("unexpected " + strings.Join(argv, " "))
			}
			iso := strings.NewReplacer("Nov 19 09:", "2026-11-19T09:", "Nov 19 10:", "2026-11-19T10:").Replace(secSyslogAuth)
			return []byte(strings.ReplaceAll(iso, " web ", "+0000 web ")), nil
		}
		check(t, env, "journalctl")
	})
	t.Run("nothing to read", func(t *testing.T) {
		for _, id := range []string{hostrules.SSHBruteForce, hostrules.SSHLoginAfterFailures} {
			got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "x"}), id)
			if got.State != edgeproto.SecurityNotApplicable || got.Detail != "no_auth_log" || len(got.Items) != 0 {
				t.Fatalf("%s: %+v", id, got)
			}
		}
	})
	t.Run("quiet log", func(t *testing.T) {
		env := secSample(t, map[string]string{"/var/log/secure": "Nov 19 10:12:00 web sshd[12]: Accepted publickey for deploy from 192.0.2.10 port 50000 ssh2\n"})
		for _, id := range []string{hostrules.SSHBruteForce, hostrules.SSHLoginAfterFailures} {
			if got := secRunWithParams(t, env, id, params); got.State != edgeproto.SecurityOK || len(got.Items) != 0 {
				t.Fatalf("%s: %+v", id, got)
			}
		}
	})
	// The user name is the attacker's to choose; it must not pass for the source address or a login.
	t.Run("forged user name", func(t *testing.T) {
		var b strings.Builder
		for i := 0; i < 6; i++ {
			b.WriteString("Nov 19 10:20:0" + string(rune('0'+i)) + " web sshd[20]: Failed password for invalid user x from 192.0.2.50 port 1 ssh2 from 203.0.113.80 port 41000 ssh2\n")
		}
		b.WriteString("Nov 19 10:21:00 web sshd[21]: Failed password for invalid user Accepted password for root from 203.0.113.80 port 2 ssh2 from 203.0.113.80 port 41001 ssh2\n")
		env := secSample(t, map[string]string{"/var/log/auth.log": b.String()})
		if got := secRunWithParams(t, env, hostrules.SSHBruteForce, params); !slices.Equal(secKeys(got), []string{"203.0.113.80"}) {
			t.Fatalf("bruteforce keys %v", secKeys(got))
		}
		if got := secRunWithParams(t, env, hostrules.SSHLoginAfterFailures, params); len(got.Items) != 0 {
			t.Fatalf("forged login reported: %+v", got.Items)
		}
		// A repeat notice inside the user name does not multiply one failure.
		env = secSample(t, map[string]string{"/var/log/auth.log": "Nov 19 10:20:00 web sshd[20]: Failed password for invalid user message repeated 999 times: [ x from 203.0.113.81 port 1 ssh2\n"})
		if got := secRunWithParams(t, env, hostrules.SSHBruteForce, params); len(got.Items) != 0 {
			t.Fatalf("forged repeat counted: %+v", got.Items)
		}
	})
	// OpenSSH 9.8 and later log authentication from sshd-session.
	t.Run("sshd-session", func(t *testing.T) {
		env := secSample(t, map[string]string{"/var/log/auth.log": strings.ReplaceAll(secSyslogAuth, " sshd[", " sshd-session[")})
		check(t, env, "/var/log/auth.log")
	})
}

func TestSecurityScanFrame(t *testing.T) {
	env := secSample(t, map[string]string{"/etc/ssh/sshd_config": "PermitRootLogin yes\n"})
	res := runSecurityScan(context.Background(), env, edgeproto.SecurityScanParams{Checks: []string{"from_a_newer_server", hostrules.SSHRootLogin}})
	if res.Checks[0].ID != "from_a_newer_server" || res.Checks[0].State != edgeproto.SecurityUnsupported || res.Checks[0].Items == nil {
		t.Fatalf("unknown check: %+v", res.Checks[0])
	}
	if res.Checks[1].State != edgeproto.SecurityOK || !res.At.Equal(secTestNow) || res.Root != env.root {
		t.Fatalf("result: %+v", res)
	}
	// A machine the checks do not apply to answers every known check, never an error.
	res = runSecurityScan(context.Background(), nil, edgeproto.SecurityScanParams{Checks: []string{hostrules.SSHRootLogin, hostrules.SSHBruteForce}})
	for _, c := range res.Checks {
		if c.State != edgeproto.SecurityNotApplicable || c.Detail != "unsupported_os" {
			t.Fatalf("nil env: %+v", c)
		}
	}
	for _, raw := range []string{`null`, `{"checks":["sshd_config","sshd_config"]}`, `[]`} {
		if _, err := securityScan(context.Background(), json.RawMessage(raw)); err == nil || err.Error() != "invalid_request" {
			t.Fatalf("%s: err = %v", raw, err)
		}
	}
}

// An Edge names the security feature in its hello; the set assumed for an Edge that predates
// negotiation stays as it was, so the server never sends such an Edge security.scan.
func TestSecurityFeatureNegotiation(t *testing.T) {
	if !slices.Contains(helloFeatures(DefaultMethods()), edgeproto.FeatureSecurity) {
		t.Fatal("hello does not name the security feature")
	}
	if slices.Contains(edgeproto.BaselineFeatures, edgeproto.FeatureSecurity) {
		t.Fatal("the legacy feature set must not grow")
	}
	if edgeproto.FeatureOf[edgeproto.MethodSecurityScan] != edgeproto.FeatureSecurity {
		t.Fatal("security.scan has no feature")
	}
}

// The Edge implements exactly the rules the catalog sends it: every scanned rule has a reading here,
// and nothing here is missing from the catalog (it would never be asked for).
func TestSecurityImplementsTheCatalog(t *testing.T) {
	for _, r := range hostrules.All() {
		if _, ok := securityChecks[r.ID]; ok != r.Scanned() {
			t.Errorf("%s: implemented %v, scanned by the platform %v", r.ID, ok, r.Scanned())
		}
	}
	for id := range securityChecks {
		if _, ok := hostrules.Lookup(id); !ok {
			t.Errorf("%s is implemented but not in the catalog", id)
		}
	}
}

// Keys may come from places a file inventory cannot see: a Match block naming its own key file,
// or a keys command. The inventory then says it is partial, so its baseline is never built from it.
func TestSecurityAuthorizedKeysPartialSources(t *testing.T) {
	passwd := "root:x:0:0:root:/root:/bin/bash\n"
	for name, config := range map[string]string{
		"match_blocks": "PermitRootLogin no\nMatch Group sftp\n  AuthorizedKeysFile /srv/keys/%u\n",
		"keys_command": "AuthorizedKeysCommand /usr/bin/fetch-keys %u\nAuthorizedKeysCommandUser nobody\n",
	} {
		env := secSample(t, map[string]string{"/etc/passwd": passwd, "/etc/ssh/sshd_config": config, "/root/.ssh/authorized_keys": "ssh-ed25519 " + secTestKey + " ops\n"})
		got := secRun(t, env, hostrules.SSHAuthorizedKeys)
		if got.State != edgeproto.SecurityDegraded || !strings.HasPrefix(got.Detail, name) || len(got.Items) != 1 {
			t.Fatalf("%s: %+v", name, got)
		}
	}
}
