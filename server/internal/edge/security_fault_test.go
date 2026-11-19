//go:build linux

package edge

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

// faReply is the canned answer of one fixed program.
type faReply struct {
	out string
	err error
}

// faRun answers programs by their joined argv; anything else behaves like a program that is not
// installed, which is what exec reports on a host without it.
func faRun(replies map[string]faReply) func(context.Context, []string) ([]byte, error) {
	return func(_ context.Context, argv []string) ([]byte, error) {
		r, ok := replies[strings.Join(argv, " ")]
		if !ok {
			return nil, exec.ErrNotFound
		}
		return []byte(r.out), r.err
	}
}

// faHost is where a host path lives inside the sample.
func faHost(env *secEnv, name string) string {
	return filepath.Join(filepath.FromSlash(env.root), filepath.FromSlash(name))
}

func faTouch(t *testing.T, env *secEnv, name string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(faHost(env, name), at, at); err != nil {
		t.Fatal(err)
	}
}

func faMkdir(t *testing.T, env *secEnv, name string) {
	t.Helper()
	if err := os.MkdirAll(faHost(env, name), 0o755); err != nil {
		t.Fatal(err)
	}
}

func faLink(t *testing.T, env *secEnv, target, name string) {
	t.Helper()
	faMkdir(t, env, filepath.ToSlash(filepath.Dir(filepath.FromSlash(name))))
	if err := os.Symlink(target, faHost(env, name)); err != nil {
		t.Fatal(err)
	}
}

// faSparse makes a file of size bytes without writing them, so "large" costs no disk.
func faSparse(t *testing.T, env *secEnv, name string, size int64, at time.Time) {
	t.Helper()
	faMkdir(t, env, filepath.ToSlash(filepath.Dir(filepath.FromSlash(name))))
	f, err := os.Create(faHost(env, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	f.Close()
	faTouch(t, env, name, at)
}

// faExpect checks a check's state, detail and keys (in any order).
func faExpect(t *testing.T, c edgeproto.SecurityCheck, state, detail string, keys ...string) {
	t.Helper()
	want := slices.Clone(keys)
	if want == nil {
		want = []string{}
	}
	slices.Sort(want)
	if c.State != state || c.Detail != detail || !slices.Equal(secKeys(c), want) {
		t.Fatalf("state %q detail %q keys %q, want %q %q %q (items %+v)", c.State, c.Detail, secKeys(c), state, detail, want, c.Items)
	}
}

// faOtherNetNS puts pid 1 in a network namespace other than the Edge's, as for an Edge in its own
// container network.
func faOtherNetNS(t *testing.T, env *secEnv) {
	t.Helper()
	link := faHost(env, "/proc/1/ns/net")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("net:[4026532999]", link); err != nil {
		t.Fatal(err)
	}
}

func faItem(t *testing.T, c edgeproto.SecurityCheck, key string) edgeproto.SecurityItem {
	t.Helper()
	for _, item := range c.Items {
		if item.Key == key {
			return item
		}
	}
	t.Fatalf("no item %q in %q", key, secKeys(c))
	return edgeproto.SecurityItem{}
}

// faStat is a /proc/<pid>/stat line; the fields the scan reads are state, ppid, utime, stime and
// starttime (fields 3, 4, 14, 15 and 22).
func faStat(pid int, comm string, state byte, ppid int, utime, stime, start uint64) string {
	return fmt.Sprintf("%d (%s) %c %d %d %d 0 -1 4194304 0 0 0 0 %d %d 0 0 20 0 1 0 %d 0 0 0\n",
		pid, comm, state, ppid, pid, pid, utime, stime, start)
}

// The journal command the kernel log rules run: the window starts 24 hours before the scan.
const faJournalArgv = "journalctl --no-pager -o short-iso _TRANSPORT=kernel --since 2026-11-18 10:30:00"

// One kernel log feeding the three log rules, in journalctl's short-iso form.
const faKernelJournal = `2026-11-17T09:00:00+0000 web kernel: Out of memory: Killed process 100 (stale) total-vm:1kB
2026-11-19T08:00:00+0000 web kernel: oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=/,mems_allowed=0,task_memcg=/system.slice/java.service,task=java,pid=4321,uid=1000
2026-11-19T08:00:01+0000 web kernel: Memory cgroup out of memory: Killed process 4321 (java) total-vm:9000000kB, anon-rss:4000000kB
2026-11-19T09:15:00+0000 web kernel: Out of memory: Killed process 5555 (java) total-vm:9000000kB
2026-11-19T09:20:00+0000 web kernel: Out of memory: Killed process 777 (python3) total-vm:1kB
2026-11-19T09:30:00+0000 web kernel: blk_update_request: I/O error, dev sda, sector 2048 op 0x0:(READ) flags 0x0 phys_seg 1 prio class 0
2026-11-19T09:30:01+0000 web kernel: Buffer I/O error on dev sda1, logical block 0, async page read
2026-11-19T09:31:00+0000 web kernel: EXT4-fs error (device sdb1): ext4_find_entry:1455: inode #2: comm ls: reading directory lblock 0
2026-11-19T09:32:00+0000 web kernel: XFS (dm-0): metadata I/O error in "xfs_imap_to_bp+0x5c/0x1f0 [xfs]" at daddr 0x1d4f4e0 len 32 error 5
2026-11-19T09:33:00+0000 web kernel: sd 2:0:0:0: [sdc] tag#0 Sense Key : Medium Error [current]
2026-11-19T09:34:00+0000 web kernel: critical medium error, dev nvme0n1, sector 100 op 0x0:(READ) flags 0x0
2026-11-19T09:35:00+0000 web kernel: blk_update_request: I/O error, dev sda, sector 4096 op 0x0:(READ)
2026-11-19T09:40:00+0000 web kernel: INFO: task jbd2/sda1-8:312 blocked for more than 120 seconds.
2026-11-19T09:42:00+0000 web kernel: INFO: task mysqld:4567 blocked for more than 120 seconds.
2026-11-19T09:44:00+0000 web kernel: INFO: task mysqld:4568 blocked for more than 241 seconds.
2026-11-19T09:50:00+0000 web app[9]: Out of memory: Killed process 9 (forged) total-vm:1kB
2026-11-19T09:51:00+0000 web app[9]: INFO: task forged:1 blocked for more than 1 seconds. I/O error, dev forged
`

func TestFaultRulesKernelLog(t *testing.T) {
	journal := func(out string, err error) *secEnv {
		env := secSample(t, map[string]string{"/etc/hostname": "web\n"})
		env.run = faRun(map[string]faReply{faJournalArgv: {out, err}})
		return env
	}

	t.Run("oom kill", func(t *testing.T) {
		got := secRun(t, journal(faKernelJournal, nil), hostrules.OOMKill)
		// Keyed by victim name (never its pid); a user-space line and a line older than 24h do not count.
		faExpect(t, got, edgeproto.SecurityOK, "", "java", "python3")
		if got.Source != "journalctl" {
			t.Fatalf("source %q", got.Source)
		}
		java := faItem(t, got, "java")
		// The selection and kill lines of pid 4321 are one kill.
		if java.Attrs["count"] != "2" || java.Attrs["latest"] != "2026-11-19T09:15:00Z" || len(java.Evidence) != 3 {
			t.Fatalf("java: %+v", java)
		}
		if !strings.Contains(java.Evidence[2], "Killed process 5555 (java)") {
			t.Fatalf("evidence is not the latest lines: %v", java.Evidence)
		}
	})
	t.Run("disk io errors", func(t *testing.T) {
		got := secRun(t, journal(faKernelJournal, nil), hostrules.DiskIOErrors)
		faExpect(t, got, edgeproto.SecurityOK, "", "dm-0", "nvme0n1", "sda", "sda1", "sdb1", "sdc")
		if sda := faItem(t, got, "sda"); sda.Attrs["count"] != "2" || len(sda.Evidence) != 2 {
			t.Fatalf("sda: %+v", sda)
		}
	})
	t.Run("hung tasks", func(t *testing.T) {
		got := secRun(t, journal(faKernelJournal, nil), hostrules.HungTasks)
		// The task's pid suffix is not part of the key, so one process name aggregates.
		faExpect(t, got, edgeproto.SecurityOK, "", "jbd2/sda1-8", "mysqld")
		if m := faItem(t, got, "mysqld"); m.Attrs["count"] != "2" {
			t.Fatalf("mysqld: %+v", m)
		}
	})
	t.Run("quiet journal", func(t *testing.T) {
		for _, id := range []string{hostrules.OOMKill, hostrules.DiskIOErrors, hostrules.HungTasks} {
			faExpect(t, secRun(t, journal("-- No entries --\n", nil), id), edgeproto.SecurityOK, "")
		}
	})
	t.Run("text logs without journal", func(t *testing.T) {
		line := "Nov 19 09:20:00 web kernel: [12345.678901] Out of memory: Killed process 777 (python3) total-vm:1kB\n"
		env := secSample(t, map[string]string{
			"/var/log/kern.log": "Nov 17 09:20:00 web kernel: Out of memory: Killed process 1 (old) total-vm:1kB\n" + line,
			"/var/log/messages": line,
		})
		env.run = faRun(nil) // journalctl is not installed
		got := secRun(t, env, hostrules.OOMKill)
		faExpect(t, got, edgeproto.SecurityOK, "", "python3")
		// The same line in both files is one kill.
		if got.Source != "/var/log/kern.log, /var/log/messages" || got.Items[0].Attrs["count"] != "1" {
			t.Fatalf("source %q items %+v", got.Source, got.Items)
		}
	})
	t.Run("no kernel log", func(t *testing.T) {
		for name, env := range map[string]*secEnv{
			"no programs":     secSample(t, map[string]string{"/etc/hostname": "web\n"}),
			"no journal":      journal("", exec.ErrNotFound),
			"empty journal":   journal("No journal files were found.\n-- No entries --\n", nil),
			"journal missing": journal("", fs.ErrNotExist),
		} {
			for _, id := range []string{hostrules.OOMKill, hostrules.DiskIOErrors, hostrules.HungTasks} {
				got := secRun(t, env, id)
				if got.State != edgeproto.SecurityNotApplicable || got.Detail != "no_kernel_log" || len(got.Items) != 0 {
					t.Fatalf("%s %s: %+v", name, id, got)
				}
			}
		}
	})
	t.Run("journal denied", func(t *testing.T) {
		got := secRun(t, journal("Hint: You are currently not seeing messages from other users and the system.\nPermission denied\n", errors.New("exit status 1")), hostrules.OOMKill)
		faExpect(t, got, edgeproto.SecurityFailed, "permission_denied: journal")
	})
	// Kernel 3.10 logs a candidate line ("Kill process") before the kill: only "Killed process" counts.
	t.Run("oom candidate lines", func(t *testing.T) {
		const log = "2026-11-19T09:00:00+0000 web kernel: Out of memory: Kill process 4321 (java) score 900 or sacrifice child\n" +
			"2026-11-19T09:00:00+0000 web kernel: Killed process 4321 (java) total-vm:9000000kB, anon-rss:4000000kB\n" +
			"2026-11-19T09:30:00+0000 web kernel: Out of memory: Kill process 600 (redis) score 800 or sacrifice child\n"
		got := secRun(t, journal(log, nil), hostrules.OOMKill)
		faExpect(t, got, edgeproto.SecurityOK, "", "java")
		if java := got.Items[0]; java.Attrs["count"] != "1" || len(java.Evidence) != 2 {
			t.Fatalf("java: %+v", java)
		}
	})
}

func TestFaultRulesMounts(t *testing.T) {
	const mounts = "/dev/sda1 / ext4 rw,relatime 0 0\n" +
		"/dev/sdb1 /data xfs ro,relatime 0 0\n" +
		"/dev/sdc1 /archive ext4 ro,relatime 0 0\n" +
		"tmpfs /run tmpfs ro,nosuid,nodev 0 0\n" +
		"/dev/sde1 /srv/my\\040disk ext4 rw 0 0\n" +
		"proc /proc proc rw 0 0\n"
	const fstab = "# /etc/fstab\n" +
		"/dev/sda1 / ext4 defaults 0 1\n" +
		"UUID=1111 /data xfs defaults 0 2\n" +
		"/dev/sdc1 /archive ext4 ro,noatime 0 2\n" +
		"tmpfs /run tmpfs defaults 0 0\n" +
		"/dev/sde1 /srv/my\\040disk ext4 defaults 0 2\n" +
		"/dev/sdz1 /backup ext4 noauto,nofail 0 0\n" +
		"/swapfile none swap sw 0 0\n" +
		"nas:/export /mnt/nas nfs defaults,_netdev password=hunter2 0 0\n"

	t.Run("read only", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/1/mounts": mounts, "/etc/fstab": fstab})
		got := secRun(t, env, hostrules.FilesystemReadOnly)
		// /archive is read-only by configuration and tmpfs is not a disk filesystem.
		faExpect(t, got, edgeproto.SecurityOK, "", "/data")
		item := got.Items[0]
		if got.Source != "/proc/1/mounts" || len(item.Evidence) != 2 ||
			item.Evidence[0] != "/proc/1/mounts:2: /data xfs ro" ||
			item.Evidence[1] != "/etc/fstab:3: /data xfs" {
			t.Fatalf("source %q evidence %q", got.Source, item.Evidence)
		}
	})
	// The Edge's own mount table is not the host's (a sandbox remounts much of it read-only): without
	// pid 1's table the rule fails rather than judge the host by the Edge.
	t.Run("no fallback to self mounts", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/self/mounts": mounts, "/etc/fstab": fstab})
		got := secRun(t, env, hostrules.FilesystemReadOnly)
		faExpect(t, got, edgeproto.SecurityFailed, "permission_denied: /proc/1/mounts")
	})
	t.Run("all writable", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/1/mounts": strings.ReplaceAll(mounts, "/data xfs ro", "/data xfs rw"), "/etc/fstab": fstab})
		faExpect(t, secRun(t, env, hostrules.FilesystemReadOnly), edgeproto.SecurityOK, "")
	})
	t.Run("read only without mounts", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/fstab": fstab}), hostrules.FilesystemReadOnly)
		faExpect(t, got, edgeproto.SecurityFailed, "permission_denied: /proc/1/mounts")
	})
	t.Run("read only without fstab", func(t *testing.T) {
		// Without fstab the Edge cannot tell an intended ro mount from a fault: degraded, nothing reported.
		got := secRun(t, secSample(t, map[string]string{"/proc/1/mounts": mounts}), hostrules.FilesystemReadOnly)
		faExpect(t, got, edgeproto.SecurityDegraded, "not_found: /etc/fstab")
	})

	t.Run("fstab not mounted", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/1/mounts": mounts, "/etc/fstab": fstab})
		got := secRun(t, env, hostrules.FstabNotMounted)
		// noauto and swap entries are not expected to be mounted; an escaped space still matches.
		faExpect(t, got, edgeproto.SecurityOK, "", "/mnt/nas")
		if ev := got.Items[0].Evidence; len(ev) != 1 || ev[0] != "/etc/fstab:9: /mnt/nas nfs" || strings.Contains(ev[0], "hunter2") {
			t.Fatalf("evidence %q", ev)
		}
	})
	t.Run("fstab all mounted", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/1/mounts": mounts + "nas:/export /mnt/nas nfs4 rw 0 0\n", "/etc/fstab": fstab})
		faExpect(t, secRun(t, env, hostrules.FstabNotMounted), edgeproto.SecurityOK, "")
	})
	t.Run("no fstab", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/proc/1/mounts": mounts}), hostrules.FstabNotMounted)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "not_found")
	})
	t.Run("fstab without mounts", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/fstab": fstab}), hostrules.FstabNotMounted)
		if got.State != edgeproto.SecurityFailed || len(got.Items) != 0 {
			t.Fatalf("%+v", got)
		}
	})
}

func TestFaultRulesClock(t *testing.T) {
	const (
		timedatectl = "timedatectl show -p NTPSynchronized --value"
		chronyc     = "chronyc tracking"
		ntpq        = "ntpq -pn"
	)
	const ntpqHeader = "     remote           refid      st t when poll reach   delay   offset  jitter\n" +
		"==============================================================================\n"
	noSystemd := faReply{"System has not been booted with systemd as init system (PID 1). Can't operate.\nFailed to connect to bus: Host is down\n", errors.New("exit status 1")}
	cases := []struct {
		name    string
		replies map[string]faReply
		state   string
		detail  string
		source  string // the tool that judged, when a finding is expected
	}{
		{name: "timedatectl unsynchronized", replies: map[string]faReply{timedatectl: {"no\n", nil}}, state: edgeproto.SecurityOK, source: "timedatectl"},
		{name: "timedatectl synchronized", replies: map[string]faReply{timedatectl: {"yes\n", nil}, chronyc: {"Leap status     : Not synchronised\n", nil}}, state: edgeproto.SecurityOK},
		{name: "chronyc unsynchronized", replies: map[string]faReply{chronyc: {"Reference ID    : 00000000 ()\nLeap status     : Not synchronised\n", nil}}, state: edgeproto.SecurityOK, source: "chronyc"},
		{name: "chronyc normal", replies: map[string]faReply{chronyc: {"Reference ID    : C0000201 (192.0.2.1)\nLeap status     : Normal\n", nil}}, state: edgeproto.SecurityOK},
		// A container without systemd falls through to the next tool.
		{name: "no systemd then chronyc", replies: map[string]faReply{timedatectl: noSystemd, chronyc: {"Leap status     : Not synchronised\n", nil}}, state: edgeproto.SecurityOK, source: "chronyc"},
		{name: "ntpq no selected peer", replies: map[string]faReply{ntpq: {ntpqHeader + " 192.0.2.1       .INIT.          16 u    -   64    0    0.000    0.000   0.000\n", nil}}, state: edgeproto.SecurityOK, source: "ntpq"},
		{name: "ntpq selected peer", replies: map[string]faReply{ntpq: {ntpqHeader + "*192.0.2.1       .GPS.            1 u   33   64  377    0.512    0.031   0.010\n", nil}}, state: edgeproto.SecurityOK},
		{name: "no time sync tools", replies: nil, state: edgeproto.SecurityNotApplicable, detail: "no_time_sync"},
		{name: "daemons not running", replies: map[string]faReply{timedatectl: noSystemd, chronyc: {"506 Cannot talk to daemon\n", errors.New("exit status 1")}, ntpq: {"ntpq: read: Connection refused\n", errors.New("exit status 1")}},
			state: edgeproto.SecurityNotApplicable, detail: "no_time_sync"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := secSample(t, map[string]string{"/etc/hostname": "web\n"})
			env.run = faRun(tc.replies)
			got := secRun(t, env, hostrules.ClockUnsynchronized)
			if tc.source == "" {
				faExpect(t, got, tc.state, tc.detail)
				return
			}
			faExpect(t, got, tc.state, tc.detail, "clock")
			if got.Items[0].Attrs["source"] != tc.source {
				t.Fatalf("attrs %v", got.Items[0].Attrs)
			}
		})
	}
	t.Run("no runner", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.ClockUnsynchronized)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "no_time_sync")
	})
	// The host runs chronyd but the Edge's image has no client: not the same as "no time sync".
	t.Run("tool only on the host", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/usr/sbin/chronyd": "x"}), hostrules.ClockUnsynchronized)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "edge_tool_unavailable")
	})
}

func TestFaultRulesSystemdUnits(t *testing.T) {
	const list = "systemctl list-units --state=failed --no-legend --plain --no-pager"
	show := func(unit string) string { return "systemctl show -p Result,ExecMainStatus -- " + unit }
	t.Run("failed units", func(t *testing.T) {
		env := secSample(t, map[string]string{"/etc/hostname": "web\n"})
		env.run = faRun(map[string]faReply{
			list: {"nginx.service loaded failed failed A high performance web server\n" +
				"● backup@daily.service loaded failed failed Nightly backup\n" +
				"-.mount loaded failed failed Root Mount\n", nil},
			show("nginx.service"):        {"Result=exit-code\nExecMainStatus=1\n", nil},
			show("backup@daily.service"): {"Result=timeout\nExecMainStatus=0\n", nil},
			show("-.mount"):              {"Result=exit-code\nExecMainStatus=32\n", nil},
		})
		got := secRun(t, env, hostrules.SystemdUnitsFailed)
		faExpect(t, got, edgeproto.SecurityOK, "", "-.mount", "backup@daily.service", "nginx.service")
		if ev := faItem(t, got, "nginx.service").Evidence; !slices.Equal(ev, []string{"Result=exit-code", "ExecMainStatus=1"}) {
			t.Fatalf("evidence %q", ev)
		}
	})
	t.Run("unit name outside the allowed set", func(t *testing.T) {
		// A name that could smuggle arguments is never passed to systemctl show.
		var shown []string
		env := secSample(t, map[string]string{"/etc/hostname": "web\n"})
		env.run = func(_ context.Context, argv []string) ([]byte, error) {
			if strings.Join(argv, " ") == list {
				return []byte("bad;name.service loaded failed failed x\nok.service loaded failed failed y\n"), nil
			}
			shown = append(shown, argv[len(argv)-1])
			return []byte("Result=exit-code\n"), nil
		}
		got := secRun(t, env, hostrules.SystemdUnitsFailed)
		faExpect(t, got, edgeproto.SecurityDegraded, "systemctl", "ok.service")
		if !slices.Equal(shown, []string{"ok.service"}) {
			t.Fatalf("show ran for %q", shown)
		}
	})
	t.Run("nothing failed", func(t *testing.T) {
		env := secSample(t, map[string]string{"/etc/hostname": "web\n"})
		env.run = faRun(map[string]faReply{list: {"", nil}})
		faExpect(t, secRun(t, env, hostrules.SystemdUnitsFailed), edgeproto.SecurityOK, "")
	})
	t.Run("no systemd", func(t *testing.T) {
		for name, replies := range map[string]map[string]faReply{
			"no systemctl": nil,
			"not booted":   {list: {"System has not been booted with systemd as init system (PID 1). Can't operate.\nFailed to connect to bus: Host is down\n", errors.New("exit status 1")}},
		} {
			env := secSample(t, map[string]string{"/etc/hostname": "web\n"})
			env.run = faRun(replies)
			got := secRun(t, env, hostrules.SystemdUnitsFailed)
			if got.State != edgeproto.SecurityNotApplicable || got.Detail != "no_systemd" {
				t.Fatalf("%s: %+v", name, got)
			}
		}
	})
	// The host booted with systemd (its runtime directory exists) but the Edge cannot run systemctl.
	t.Run("tool only on the host", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/run/systemd/system/.keep": ""}), hostrules.SystemdUnitsFailed)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "edge_tool_unavailable")
	})
}

func TestFaultRulesZombies(t *testing.T) {
	sample := func(t *testing.T, parents map[int]string, zombies map[int]int) *secEnv {
		files := map[string]string{}
		for pid, comm := range parents {
			files[fmt.Sprintf("/proc/%d/stat", pid)] = faStat(pid, comm, 'S', 1, 10, 10, 100)
			files[fmt.Sprintf("/proc/%d/comm", pid)] = comm + "\n"
		}
		next := 20000
		for ppid, n := range zombies {
			for range n {
				files[fmt.Sprintf("/proc/%d/stat", next)] = faStat(next, "defunct", 'Z', ppid, 0, 0, 200)
				files[fmt.Sprintf("/proc/%d/comm", next)] = "defunct\n"
				next++
			}
		}
		return secSample(t, files)
	}
	t.Run("one parent with ten", func(t *testing.T) {
		env := sample(t, map[int]string{2000: "httpd", 3000: "cron"}, map[int]int{2000: 10, 3000: 3})
		faLink(t, env, "/usr/sbin/httpd", "/proc/2000/exe")
		got := secRun(t, env, hostrules.ZombieProcesses)
		// Keyed by the parent's name and executable, never its pid; cron's three stay below the bar.
		faExpect(t, got, edgeproto.SecurityOK, "", "httpd /usr/sbin/httpd")
		if a := got.Items[0].Attrs; a["count"] != "10" || a["parent"] != "httpd" {
			t.Fatalf("attrs %v", a)
		}
	})
	t.Run("fifty across the host", func(t *testing.T) {
		parents, zombies := map[int]string{}, map[int]int{}
		for i := range 10 {
			parents[4000+i] = "job"
			zombies[4000+i] = 5
		}
		got := secRun(t, sample(t, parents, zombies), hostrules.ZombieProcesses)
		// Ten parents of the same program merge into one key.
		faExpect(t, got, edgeproto.SecurityOK, "", "job job")
		if got.Items[0].Attrs["count"] != "50" {
			t.Fatalf("attrs %v", got.Items[0].Attrs)
		}
	})
	t.Run("below thresholds", func(t *testing.T) {
		got := secRun(t, sample(t, map[int]string{2000: "httpd"}, map[int]int{2000: 9}), hostrules.ZombieProcesses)
		faExpect(t, got, edgeproto.SecurityOK, "")
	})
	t.Run("no proc", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.ZombieProcesses)
		faExpect(t, got, edgeproto.SecurityFailed, "not_found: /proc")
	})
}

func TestFaultRulesSMART(t *testing.T) {
	const scan = "smartctl --scan"
	const scanOut = "/dev/sda -d scsi # /dev/sda, SCSI device\n" +
		"/dev/nvme0 -d nvme # /dev/nvme0, NVMe device\n" +
		"/dev/sdb -d sat # /dev/sdb [SAT], ATA device\n" +
		"/dev/sd$(reboot) -d sat # not a device name\n"
	passed := faReply{"=== START OF READ SMART DATA SECTION ===\nSMART overall-health self-assessment test result: PASSED\n", nil}
	denied := faReply{"Smartctl open device: /dev/sda failed: Permission denied\n", errors.New("exit status 2")}
	cases := []struct {
		name    string
		files   map[string]string
		replies map[string]faReply
		state   string
		detail  string
		keys    []string
	}{
		{name: "failing disks", replies: map[string]faReply{
			scan:                     {scanOut, nil},
			"smartctl -H /dev/sda":   {"SMART overall-health self-assessment test result: FAILED!\nDrive failure expected in less than 24 hours. SAVE ALL DATA.\n", errors.New("exit status 8")},
			"smartctl -H /dev/nvme0": {"SMART overall-health self-assessment test result: PASSED\nCritical Warning:                   0x04\n", nil},
			"smartctl -H /dev/sdb":   passed,
		}, state: edgeproto.SecurityOK, keys: []string{"/dev/nvme0", "/dev/sda"}},
		{name: "healthy", replies: map[string]faReply{
			scan: {scanOut, nil}, "smartctl -H /dev/sda": passed, "smartctl -H /dev/nvme0": passed, "smartctl -H /dev/sdb": passed,
		}, state: edgeproto.SecurityOK},
		{name: "no smartctl", replies: nil, state: edgeproto.SecurityNotApplicable, detail: "no_smartctl"},
		// The Edge lacks CAP_SYS_RAWIO by default: every device refuses to open.
		{name: "no raw io", replies: map[string]faReply{
			scan: {scanOut, nil}, "smartctl -H /dev/sda": denied, "smartctl -H /dev/nvme0": denied, "smartctl -H /dev/sdb": denied,
		}, state: edgeproto.SecurityNotApplicable, detail: "no_raw_io"},
		{name: "scan denied", replies: map[string]faReply{scan: {"Permission denied\n", errors.New("exit status 2")}},
			state: edgeproto.SecurityNotApplicable, detail: "no_raw_io"},
		// Without raw I/O the scan lists nothing although the host has a real disk.
		{name: "empty scan with a disk", files: map[string]string{"/sys/block/sda/device/vendor": "ATA\n", "/sys/block/loop0/size": "0\n"},
			replies: map[string]faReply{scan: {"", nil}}, state: edgeproto.SecurityNotApplicable, detail: "no_raw_io"},
		// Only virtual block devices: nothing to check.
		{name: "empty scan without disks", files: map[string]string{"/sys/block/loop0/size": "0\n"},
			replies: map[string]faReply{scan: {"", nil}}, state: edgeproto.SecurityOK},
		{name: "tool only on the host", files: map[string]string{"/usr/sbin/smartctl": "x"}, replies: nil,
			state: edgeproto.SecurityNotApplicable, detail: "edge_tool_unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := tc.files
			if files == nil {
				files = map[string]string{"/etc/hostname": "web\n"}
			}
			env := secSample(t, files)
			env.run = faRun(tc.replies)
			got := secRun(t, env, hostrules.DiskSMARTFailing)
			faExpect(t, got, tc.state, tc.detail, tc.keys...)
			for _, item := range got.Items {
				if len(item.Evidence) != 1 {
					t.Fatalf("evidence %+v", item)
				}
			}
		})
	}
}

func TestFaultRulesCoreDumps(t *testing.T) {
	recent := secTestNow.Add(-time.Hour)
	t.Run("recent dumps", func(t *testing.T) {
		const (
			nginx1 = "/var/lib/systemd/coredump/core.nginx.0.8e4ec1f2.4321.1795600000000000.zst"
			nginx2 = "/var/lib/systemd/coredump/core.nginx.0.8e4ec1f2.4400.1795590000000000.zst"
			dotted = "/var/lib/systemd/coredump/core.my.app.1000.8e4ec1f2.55.1795600000000000.lz4"
			stale  = "/var/lib/systemd/coredump/core.old.0.8e4ec1f2.9.1795400000000000.zst"
			crash  = "/var/crash/_usr_bin_python3.10.1000.crash"
			abrt   = "/var/spool/abrt/ccpp-2026-11-19-09:12:33-1234"
		)
		env := secSample(t, map[string]string{nginx1: "x", nginx2: "x", dotted: "x", stale: "x", crash: "x", abrt + "/executable": "/usr/bin/foo"})
		faTouch(t, env, nginx1, recent)
		faTouch(t, env, nginx2, secTestNow.Add(-2*time.Hour))
		faTouch(t, env, dotted, recent)
		faTouch(t, env, stale, secTestNow.Add(-48*time.Hour))
		faTouch(t, env, crash, secTestNow.Add(-3*time.Hour))
		faTouch(t, env, abrt, recent)
		got := secRun(t, env, hostrules.RecentCoreDumps)
		// Keyed by program name (ABRT: from the executable it recorded); the pid and timestamp in the name are not part of it.
		faExpect(t, got, edgeproto.SecurityOK, "", "_usr_bin_python3.10", "foo", "my.app", "nginx")
		if a := faItem(t, got, "nginx").Attrs; a["count"] != "2" || a["latest"] != recent.Format(time.RFC3339) {
			t.Fatalf("nginx attrs %v", a)
		}
	})
	t.Run("abrt directory with microseconds", func(t *testing.T) {
		// Current ABRT names problem directories ccpp-<date>-<time>.<usec>-<pid>.
		const abrt = "/var/spool/abrt/ccpp-2026-11-19-09:12:33.620883-1234"
		env := secSample(t, map[string]string{abrt + "/executable": "/usr/bin/foo"})
		faTouch(t, env, abrt, recent)
		got := secRun(t, env, hostrules.RecentCoreDumps)
		faExpect(t, got, edgeproto.SecurityOK, "", "foo")
	})
	// Ubuntu's whoopsie leaves .upload and .uploaded markers beside each .crash: one crash, not three.
	t.Run("crash upload markers", func(t *testing.T) {
		const crash = "/var/crash/_usr_sbin_nginx.0.crash"
		env := secSample(t, map[string]string{crash: "x", "/var/crash/_usr_sbin_nginx.0.upload": "", "/var/crash/_usr_sbin_nginx.0.uploaded": ""})
		for _, name := range []string{crash, "/var/crash/_usr_sbin_nginx.0.upload", "/var/crash/_usr_sbin_nginx.0.uploaded"} {
			faTouch(t, env, name, recent)
		}
		got := secRun(t, env, hostrules.RecentCoreDumps)
		faExpect(t, got, edgeproto.SecurityOK, "", "_usr_sbin_nginx")
		if got.Items[0].Attrs["count"] != "1" {
			t.Fatalf("attrs %v", got.Items[0].Attrs)
		}
	})
	t.Run("only old dumps", func(t *testing.T) {
		const old = "/var/crash/_usr_sbin_nginx.0.crash"
		env := secSample(t, map[string]string{old: "x"})
		faTouch(t, env, old, secTestNow.Add(-25*time.Hour))
		faMkdir(t, env, "/var/lib/systemd/coredump")
		faExpect(t, secRun(t, env, hostrules.RecentCoreDumps), edgeproto.SecurityOK, "")
	})
	t.Run("no dump directories", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.RecentCoreDumps)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "not_found")
	})
}

// faCert is a PEM certificate for cn that expires at notAfter.
func faCert(t *testing.T, cn string, notAfter time.Time, ca bool) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
		NotBefore: notAfter.Add(-365 * 24 * time.Hour), NotAfter: notAfter,
		BasicConstraintsValid: true, IsCA: ca,
	}
	if ca {
		tmpl.KeyUsage = x509.KeyUsageCertSign
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestFaultRulesLocalCerts(t *testing.T) {
	day := 24 * time.Hour
	in3, in20, in200 := faCert(t, "le.example.org", secTestNow.Add(3*day), false), faCert(t, "site.example.org", secTestNow.Add(20*day), false), faCert(t, "long.example.org", secTestNow.Add(200*day), false)
	expired := faCert(t, "old.example.org", secTestNow.Add(-2*day), false)
	ca := faCert(t, "Example Root CA", secTestNow.Add(3*day), true)
	// A key block before the certificate is skipped, not mistaken for it.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))

	t.Run("expiring certificates", func(t *testing.T) {
		env := secSample(t, map[string]string{
			"/etc/letsencrypt/archive/example.org/cert1.pem": in3,
			"/etc/nginx/conf.d/ssl/site.pem":                 keyPEM + in20,
			"/etc/pki/tls/certs/long.crt":                    in200,
			"/etc/pki/tls/certs/ca-bundle.crt":               in3,
			"/etc/pki/tls/certs/ca-bundle.trust.crt":         in3,
			"/etc/ssl/certs/ca-certificates.crt":             in3,
			"/etc/ssl/certs/root-ca.crt":                     ca,
			"/etc/ssl/certs/old.crt":                         expired,
			"/etc/apache2/ssl/server.key":                    in3,
			"/srv/elsewhere/leaf.crt":                        in3,
		})
		// Let's Encrypt's live files are relative links into archive.
		faLink(t, env, "../../archive/example.org/cert1.pem", "/etc/letsencrypt/live/example.org/cert.pem")
		// Links in /etc/ssl/certs are the distribution's CA hash links.
		faLink(t, env, "/srv/elsewhere/leaf.crt", "/etc/ssl/certs/linked.crt")
		got := secRun(t, env, hostrules.LocalCertExpiring)
		faExpect(t, got, edgeproto.SecurityOK, "", "/etc/letsencrypt/live/example.org/cert.pem", "/etc/nginx/conf.d/ssl/site.pem", "/etc/ssl/certs/old.crt")
		le := faItem(t, got, "/etc/letsencrypt/live/example.org/cert.pem")
		if le.Attrs["days"] != "3" || le.Attrs["subject"] != "CN=le.example.org" || le.Attrs["not_after"] != secTestNow.Add(3*day).Format(time.RFC3339) {
			t.Fatalf("letsencrypt attrs %v", le.Attrs)
		}
		if a := faItem(t, got, "/etc/nginx/conf.d/ssl/site.pem").Attrs; a["days"] != "20" {
			t.Fatalf("nginx attrs %v", a)
		}
		if a := faItem(t, got, "/etc/ssl/certs/old.crt").Attrs; a["days"] != "-2" {
			t.Fatalf("expired attrs %v", a)
		}
		// The platform's level follows the days left.
		rule, _ := hostrules.Lookup(hostrules.LocalCertExpiring)
		for key, want := range map[string]string{"/etc/letsencrypt/live/example.org/cert.pem": hostrules.High, "/etc/nginx/conf.d/ssl/site.pem": hostrules.Medium, "/etc/ssl/certs/old.crt": hostrules.High} {
			if level, ok := rule.Judged("", faItem(t, got, key)); !ok || level != want {
				t.Fatalf("%s: level %q %v, want %q", key, level, ok, want)
			}
		}
	})
	t.Run("no certificates", func(t *testing.T) {
		faExpect(t, secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.LocalCertExpiring), edgeproto.SecurityOK, "")
	})
	t.Run("only long lived", func(t *testing.T) {
		env := secSample(t, map[string]string{"/etc/pki/tls/certs/long.crt": in200, "/etc/httpd/conf/ssl/site.crt": in200})
		faExpect(t, secRun(t, env, hostrules.LocalCertExpiring), edgeproto.SecurityOK, "")
	})
	t.Run("limits", func(t *testing.T) {
		env := secSample(t, map[string]string{
			"/etc/nginx/huge.pem":          strings.Repeat("x", 1<<20+1),
			"/etc/nginx/a/b/c/d/deep.crt":  in3,
			"/etc/nginx/a/b/c/shallow.crt": in3,
		})
		got := secRun(t, env, hostrules.LocalCertExpiring)
		// A file over 1 MiB and a directory past depth 3 are reported as truncated, not skipped silently.
		if got.State != edgeproto.SecurityDegraded || !got.Truncated || !strings.HasPrefix(got.Detail, "truncated: /etc/nginx/") ||
			!slices.Equal(secKeys(got), []string{"/etc/nginx/a/b/c/shallow.crt"}) {
			t.Fatalf("%+v", got)
		}
	})
}

func TestFaultRulesRebootRequired(t *testing.T) {
	t.Run("debian marker", func(t *testing.T) {
		env := secSample(t, map[string]string{
			"/run/reboot-required":      "*** System restart required ***\n",
			"/run/reboot-required.pkgs": "linux-image-6.8.0-49-generic\nlibc6\n",
		})
		got := secRun(t, env, hostrules.RebootRequired)
		faExpect(t, got, edgeproto.SecurityOK, "", "reboot")
		if ev := got.Items[0].Evidence; !slices.Contains(ev, "/run/reboot-required.pkgs:1: linux-image-6.8.0-49-generic") || !slices.Contains(ev, "/run/reboot-required.pkgs:2: libc6") {
			t.Fatalf("evidence %q", ev)
		}
	})
	rpm := func(t *testing.T, running string, kernels ...string) *secEnv {
		files := map[string]string{"/var/lib/rpm/rpmdb.sqlite": "x", "/boot/vmlinuz-0-rescue-0123456789abcdef": "x"}
		if running != "" {
			files["/proc/sys/kernel/osrelease"] = running + "\n"
		}
		for _, k := range kernels {
			files["/boot/vmlinuz-"+k] = "x"
		}
		return secSample(t, files)
	}
	t.Run("rpm newer kernel installed", func(t *testing.T) {
		// Numeric parts compare as numbers: 1000 is newer than 999.
		got := secRun(t, rpm(t, "5.14.0-999.el9.x86_64", "5.14.0-999.el9.x86_64", "5.14.0-1000.el9.x86_64"), hostrules.RebootRequired)
		faExpect(t, got, edgeproto.SecurityOK, "", "reboot")
		if got.Items[0].Summary != "5.14.0-999.el9.x86_64 -> 5.14.0-1000.el9.x86_64" {
			t.Fatalf("summary %q", got.Items[0].Summary)
		}
	})
	t.Run("rpm running latest", func(t *testing.T) {
		got := secRun(t, rpm(t, "5.14.0-1000.el9.x86_64", "5.14.0-999.el9.x86_64", "5.14.0-1000.el9.x86_64"), hostrules.RebootRequired)
		faExpect(t, got, edgeproto.SecurityOK, "")
	})
	// On a dpkg host the marker is the whole answer: no marker means no reboot is pending.
	t.Run("debian without marker", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/var/lib/dpkg/status": "Package: libc6\n"}), hostrules.RebootRequired)
		faExpect(t, got, edgeproto.SecurityOK, "")
	})
	t.Run("no hint", func(t *testing.T) {
		for name, env := range map[string]*secEnv{
			"no marker no rpm":   secSample(t, map[string]string{"/etc/hostname": "web\n"}),
			"rpm without boot":   secSample(t, map[string]string{"/var/lib/rpm/rpmdb.sqlite": "x", "/proc/sys/kernel/osrelease": "5.14.0\n"}),
			"rpm without kernel": rpm(t, "", "5.14.0-1000.el9.x86_64"),
		} {
			got := secRun(t, env, hostrules.RebootRequired)
			if got.State != edgeproto.SecurityNotApplicable || got.Detail != "no_reboot_hint" || len(got.Items) != 0 {
				t.Fatalf("%s: %+v", name, got)
			}
		}
	})
}

func TestFaultRulesDNSResolver(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		link  string // resolv.conf as a link to this host path
		keys  []string
	}{
		{name: "nameserver", files: map[string]string{"/etc/resolv.conf": "search example.org\nnameserver 192.0.2.53\n"}},
		// systemd-resolved's stub listener is a configured resolver.
		{name: "resolved stub", files: map[string]string{"/run/systemd/resolve/stub-resolv.conf": "nameserver 127.0.0.53\noptions edns0 trust-ad\n"}, link: "/run/systemd/resolve/stub-resolv.conf"},
		{name: "no nameserver", files: map[string]string{"/etc/resolv.conf": "# nameserver 192.0.2.53\nsearch example.org\nnameserver\n"}, keys: []string{"resolv.conf"}},
		{name: "missing", files: map[string]string{"/etc/hostname": "web\n"}, keys: []string{"resolv.conf"}},
		{name: "dangling link", files: map[string]string{"/etc/hostname": "web\n"}, link: "/run/systemd/resolve/stub-resolv.conf", keys: []string{"resolv.conf"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := secSample(t, tc.files)
			if tc.link != "" {
				faLink(t, env, tc.link, "/etc/resolv.conf")
			}
			faExpect(t, secRun(t, env, hostrules.DNSResolverMissing), edgeproto.SecurityOK, "", tc.keys...)
		})
	}
}

func TestFaultRulesNICLinkDown(t *testing.T) {
	nic := func(files map[string]string, name, flags, operstate, carrier string, physical bool) {
		dir := "/sys/class/net/" + name
		files[dir+"/flags"] = flags + "\n"
		files[dir+"/operstate"] = operstate + "\n"
		files[dir+"/carrier"] = carrier + "\n"
		if physical {
			files[dir+"/device/vendor"] = "0x8086\n"
		}
	}
	t.Run("links down", func(t *testing.T) {
		files := map[string]string{}
		nic(files, "eth1", "0x1003", "unknown", "0", true) // carrier lost although the state is unknown
		nic(files, "eth2", "0x1002", "down", "0", true)    // administratively down: intended
		nic(files, "eth3", "0x1003", "up", "1", true)
		nic(files, "veth0", "0x1003", "down", "0", false) // virtual: no device link
		nic(files, "lo", "0x9", "unknown", "1", false)
		// Real sysfs entries are links into /sys/devices.
		files["/sys/devices/pci0000:00/0000:00:03.0/net/eth0/flags"] = "0x1003\n"
		files["/sys/devices/pci0000:00/0000:00:03.0/net/eth0/operstate"] = "down\n"
		files["/sys/devices/pci0000:00/0000:00:03.0/net/eth0/carrier"] = "0\n"
		files["/sys/devices/pci0000:00/0000:00:03.0/net/eth0/device/vendor"] = "0x8086\n"
		env := secSample(t, files)
		faLink(t, env, "../../devices/pci0000:00/0000:00:03.0/net/eth0", "/sys/class/net/eth0")
		got := secRun(t, env, hostrules.NICLinkDown)
		faExpect(t, got, edgeproto.SecurityOK, "", "eth0", "eth1")
	})
	t.Run("all up", func(t *testing.T) {
		files := map[string]string{}
		nic(files, "eth0", "0x1003", "up", "1", true)
		nic(files, "docker0", "0x1003", "down", "0", false)
		faExpect(t, secRun(t, secSample(t, files), hostrules.NICLinkDown), edgeproto.SecurityOK, "")
	})
	t.Run("no sysfs", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.NICLinkDown)
		faExpect(t, got, edgeproto.SecurityFailed, "not_found: /sys/class/net")
	})
}

func TestFaultRulesBondDegraded(t *testing.T) {
	const header = "Ethernet Channel Bonding Driver: v5.15.0\n\nBonding Mode: fault-tolerance (active-backup)\nPrimary Slave: None\nCurrently Active Slave: eth0\n"
	slaves := "\nSlave Interface: eth0\nMII Status: up\nSpeed: 1000 Mbps\nLink Failure Count: 0\n" +
		"\nSlave Interface: eth1\nMII Status: down\nSpeed: Unknown\nLink Failure Count: 3\n"
	t.Run("slave down", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/net/bonding/bond0": header + "MII Status: up\nMII Polling Interval (ms): 100\n" + slaves})
		got := secRun(t, env, hostrules.BondDegraded)
		faExpect(t, got, edgeproto.SecurityOK, "", "bond0/eth1")
		if ev := got.Items[0].Evidence; len(ev) != 1 || ev[0] != "/proc/net/bonding/bond0:15: MII Status: down" {
			t.Fatalf("evidence %q", ev)
		}
	})
	t.Run("bond itself down", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/net/bonding/bond1": "Bonding Mode: load balancing (round-robin)\nMII Status: down\n"})
		got := secRun(t, env, hostrules.BondDegraded)
		faExpect(t, got, edgeproto.SecurityOK, "", "bond1")
	})
	t.Run("healthy", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/net/bonding/bond0": header + "MII Status: up\n" + strings.ReplaceAll(slaves, "MII Status: down", "MII Status: up")})
		faExpect(t, secRun(t, env, hostrules.BondDegraded), edgeproto.SecurityOK, "")
	})
	t.Run("no bonding", func(t *testing.T) {
		// A /proc without net/bonding: the host's namespace has no bonds.
		faExpect(t, secRun(t, secSample(t, map[string]string{"/proc/uptime": "100.00 50.00\n"}), hostrules.BondDegraded), edgeproto.SecurityOK, "")
	})
	t.Run("other namespace", func(t *testing.T) {
		// The Edge's own /proc/net/bonding would describe its namespace, not the host's.
		env := secSample(t, map[string]string{"/proc/net/bonding/bond0": header + "MII Status: up\n" + slaves})
		faOtherNetNS(t, env)
		faExpect(t, secRun(t, env, hostrules.BondDegraded), edgeproto.SecurityNotApplicable, "other_netns")
	})
}
