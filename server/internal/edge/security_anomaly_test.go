//go:build linux

package edge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/hostrules"
)

const faGiB = int64(1) << 30

func TestAnomalyRulesFileDescriptors(t *testing.T) {
	const file = "/proc/sys/fs/file-nr"
	cases := []struct {
		name, content, state, detail string
		attrs                        map[string]string
	}{
		{name: "near the limit", content: "9000\t0\t10000\n", state: edgeproto.SecurityOK, attrs: map[string]string{"used": "9000", "max": "10000", "percent": "90"}},
		{name: "at 80 percent", content: "8000\t0\t10000\n", state: edgeproto.SecurityOK, attrs: map[string]string{"percent": "80"}},
		{name: "plenty left", content: "1200\t0\t10000\n", state: edgeproto.SecurityOK},
		{name: "garbled", content: "n/a\n", state: edgeproto.SecurityFailed, detail: file},
		{name: "unreadable", state: edgeproto.SecurityFailed, detail: "not_found: " + file},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"/etc/hostname": "web\n"}
			if tc.content != "" {
				files[file] = tc.content
			}
			got := secRun(t, secSample(t, files), hostrules.FileDescriptorsHigh)
			if tc.attrs == nil {
				faExpect(t, got, tc.state, tc.detail)
				return
			}
			faExpect(t, got, tc.state, tc.detail, "file-nr")
			for k, v := range tc.attrs {
				if got.Items[0].Attrs[k] != v {
					t.Fatalf("attrs %v, want %s=%s", got.Items[0].Attrs, k, v)
				}
			}
		})
	}
}

func TestAnomalyRulesConntrack(t *testing.T) {
	const count, limit = "/proc/sys/net/netfilter/nf_conntrack_count", "/proc/sys/net/netfilter/nf_conntrack_max"
	t.Run("near the limit", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{count: "900\n", limit: "1000\n"}), hostrules.ConntrackHigh)
		faExpect(t, got, edgeproto.SecurityOK, "", "conntrack")
		if a := got.Items[0].Attrs; a["used"] != "900" || a["max"] != "1000" || a["percent"] != "90" {
			t.Fatalf("attrs %v", a)
		}
	})
	t.Run("plenty left", func(t *testing.T) {
		faExpect(t, secRun(t, secSample(t, map[string]string{count: "100\n", limit: "1000\n"}), hostrules.ConntrackHigh), edgeproto.SecurityOK, "")
	})
	t.Run("module not loaded", func(t *testing.T) {
		// A /proc makes the sample share pid 1's network namespace, so only the module is missing.
		got := secRun(t, secSample(t, map[string]string{"/proc/uptime": "100.00 50.00\n"}), hostrules.ConntrackHigh)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "not_found")
	})
	t.Run("other namespace", func(t *testing.T) {
		// The Edge's own namespace counters say nothing about the host's.
		env := secSample(t, map[string]string{count: "900\n", limit: "1000\n"})
		faOtherNetNS(t, env)
		faExpect(t, secRun(t, env, hostrules.ConntrackHigh), edgeproto.SecurityNotApplicable, "other_netns")
	})
}

func TestAnomalyRulesLoad(t *testing.T) {
	// The load and core count come from the sample's /proc.
	sample := func(t *testing.T, loadavg string) *secEnv {
		return secSample(t, map[string]string{"/proc/loadavg": loadavg, "/proc/cpuinfo": "processor\t: 0\n\nprocessor\t: 1\n"})
	}
	rule, _ := hostrules.Lookup(hostrules.LoadExceedsCores)
	cases := []struct {
		name, loadavg, ratio, level string
	}{
		{name: "four times the cores", loadavg: "9.00 5.00 3.00 2/300 1234\n", ratio: "4.5", level: hostrules.High},
		{name: "twice the cores", loadavg: "5.00 4.00 3.00 2/300 1234\n", ratio: "2.5", level: hostrules.Medium},
		{name: "below the cores", loadavg: "1.00 1.00 1.00 1/300 1234\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := secRun(t, sample(t, tc.loadavg), hostrules.LoadExceedsCores)
			if tc.ratio == "" {
				faExpect(t, got, edgeproto.SecurityOK, "")
				return
			}
			faExpect(t, got, edgeproto.SecurityOK, "", "load")
			if got.Items[0].Attrs["ratio"] != tc.ratio {
				t.Fatalf("attrs %v", got.Items[0].Attrs)
			}
			if level, ok := rule.Judged("", got.Items[0]); !ok || level != tc.level {
				t.Fatalf("level %q %v, want %q", level, ok, tc.level)
			}
		})
	}
	t.Run("unreadable", func(t *testing.T) {
		env := secSample(t, map[string]string{"/proc/cpuinfo": "processor\t: 0\n"})
		faExpect(t, secRun(t, env, hostrules.LoadExceedsCores), edgeproto.SecurityFailed, "permission_denied: /proc/loadavg")
	})
}

func TestAnomalyRulesLogDir(t *testing.T) {
	old := secTestNow.Add(-48 * time.Hour)
	t.Run("large directory and files", func(t *testing.T) {
		env := secSample(t, map[string]string{"/var/log/syslog": "x\n"})
		faSparse(t, env, "/var/log/journal/abc/system.journal", 3*faGiB, old)
		faSparse(t, env, "/var/log/a.log", 3*faGiB, old)
		faSparse(t, env, "/var/log/b.log", 3*faGiB, old)
		faSparse(t, env, "/var/log/app/c.log", faGiB+faGiB/2, old)
		// A link out of /var/log is not followed, so it adds nothing.
		faSparse(t, env, "/srv/huge.img", 20*faGiB, old)
		faLink(t, env, "/srv/huge.img", "/var/log/huge.img")
		faLink(t, env, filepath.Join(filepath.FromSlash(env.root), "srv"), "/var/log/srv")
		got := secRun(t, env, hostrules.LogDirLarge)
		faExpect(t, got, edgeproto.SecurityOK, "", "/var/log", "/var/log/a.log", "/var/log/b.log", "/var/log/journal/abc/system.journal")
		if a := faItem(t, got, "/var/log/a.log").Attrs; a["size"] != fmt.Sprint(3*faGiB) {
			t.Fatalf("file attrs %v", a)
		}
		if a := faItem(t, got, "/var/log").Attrs; a["size"] != fmt.Sprint(10*faGiB+faGiB/2+2) {
			t.Fatalf("total attrs %v", a)
		}
	})
	t.Run("small", func(t *testing.T) {
		env := secSample(t, map[string]string{"/var/log/syslog": "x\n"})
		faSparse(t, env, "/var/log/big-but-ok.log", faGiB, old)
		faExpect(t, secRun(t, env, hostrules.LogDirLarge), edgeproto.SecurityOK, "")
	})
	t.Run("depth limit", func(t *testing.T) {
		env := secSample(t, map[string]string{"/var/log/a/b/c/d/x.log": "x\n"})
		got := secRun(t, env, hostrules.LogDirLarge)
		if got.State != edgeproto.SecurityDegraded || got.Detail != "truncated: /var/log/a/b/c/d" || !got.Truncated {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("no log directory", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.LogDirLarge)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "not_found")
	})
}

func TestAnomalyRulesLargeFileGrowing(t *testing.T) {
	t.Run("recently written large files", func(t *testing.T) {
		env := secSample(t, map[string]string{"/var/tmp/small": "x\n"})
		faTouch(t, env, "/var/tmp/small", secTestNow.Add(-time.Minute))
		faSparse(t, env, "/tmp/dump.bin", 2*faGiB, secTestNow.Add(-10*time.Minute))
		faSparse(t, env, "/var/log/app/app.log", faGiB, secTestNow.Add(-59*time.Minute))
		faSparse(t, env, "/home/u/old.iso", 2*faGiB, secTestNow.Add(-2*time.Hour))
		// A clock-skewed future mtime is not "recent".
		faSparse(t, env, "/home/u/future.bin", 2*faGiB, secTestNow.Add(time.Hour))
		got := secRun(t, env, hostrules.LargeFileGrowing)
		faExpect(t, got, edgeproto.SecurityOK, "", "/tmp/dump.bin", "/var/log/app/app.log")
		if a := faItem(t, got, "/tmp/dump.bin").Attrs; a["size"] != fmt.Sprint(2*faGiB) || a["mtime"] != "2026-11-19T10:20:00Z" {
			t.Fatalf("attrs %v", a)
		}
	})
	t.Run("nothing growing", func(t *testing.T) {
		env := secSample(t, map[string]string{"/tmp/x": "x\n"})
		faSparse(t, env, "/home/u/old.iso", 2*faGiB, secTestNow.Add(-2*time.Hour))
		faExpect(t, secRun(t, env, hostrules.LargeFileGrowing), edgeproto.SecurityOK, "")
	})
	t.Run("depth limit", func(t *testing.T) {
		env := secSample(t, map[string]string{"/home/a/b/c/x": "x\n"})
		got := secRun(t, env, hostrules.LargeFileGrowing)
		if got.State != edgeproto.SecurityDegraded || got.Detail != "truncated: /home/a/b/c" || !got.Truncated {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("no directories", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.LargeFileGrowing)
		faExpect(t, got, edgeproto.SecurityNotApplicable, "not_found")
	})
}

func TestAnomalyRulesDeletedFiles(t *testing.T) {
	procFiles := func(pids map[int]string) map[string]string {
		files := map[string]string{}
		for pid, comm := range pids {
			files[fmt.Sprintf("/proc/%d/stat", pid)] = faStat(pid, comm, 'S', 1, 10, 10, 100)
			files[fmt.Sprintf("/proc/%d/comm", pid)] = comm + "\n"
		}
		return files
	}
	// held makes a really unlinked inode of size bytes on disk (written, not sparse), kept open by
	// this test: the fd link names it with " (deleted)", as the kernel does, and following the link
	// (through /proc/self/fd) reaches the open file, whose link count is 0. The threshold is lowered
	// to 1 MiB so the files stay small.
	old := secDeletedHoldingMin
	secDeletedHoldingMin = 1 << 20
	t.Cleanup(func() { secDeletedHoldingMin = old })
	held := func(t *testing.T, env *secEnv, name string, size int64) string {
		f, err := os.CreateTemp(t.TempDir(), "held")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		if _, err := f.Write(make([]byte, size)); err != nil {
			t.Fatal(err)
		}
		if err := f.Sync(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(f.Name()); err != nil {
			t.Fatal(err)
		}
		link := faHost(env, "/held/"+name+" (deleted)")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()), link); err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(link)
	}
	t.Run("deleted file still open", func(t *testing.T) {
		env := secSample(t, procFiles(map[int]string{2001: "java", 2002: "logrotate"}))
		big, small := held(t, env, "app.log", 2<<20), held(t, env, "small.log", 10<<10)
		faLink(t, env, big, "/proc/2001/fd/3")
		faLink(t, env, big, "/proc/2001/fd/4") // the same inode twice counts once
		faLink(t, env, small, "/proc/2001/fd/5")
		faLink(t, env, "socket:[123]", "/proc/2001/fd/6")
		faLink(t, env, "/dev/null", "/proc/2001/fd/7")
		faLink(t, env, big, "/proc/2002/fd/3")
		got := secRun(t, env, hostrules.DeletedFilesHoldingSpace)
		key := strings.TrimSuffix(big, " (deleted)")
		faExpect(t, got, edgeproto.SecurityOK, "", key)
		if a := got.Items[0].Attrs; a["size"] != fmt.Sprint(2<<20) || a["process"] != "java" || a["count"] != "2" {
			t.Fatalf("attrs %v", a)
		}
		if ev := got.Items[0].Evidence; len(ev) != 2 || !strings.HasPrefix(ev[0], "pid=2001 ") {
			t.Fatalf("evidence %q", ev)
		}
	})
	t.Run("only small deleted files", func(t *testing.T) {
		env := secSample(t, procFiles(map[int]string{2001: "java"}))
		faLink(t, env, held(t, env, "small.log", 10<<10), "/proc/2001/fd/3")
		faExpect(t, secRun(t, env, hostrules.DeletedFilesHoldingSpace), edgeproto.SecurityOK, "")
	})
	t.Run("unreadable fd directory", func(t *testing.T) {
		files := procFiles(map[int]string{2001: "java"})
		files["/proc/2003/stat"] = faStat(2003, "odd", 'S', 1, 0, 0, 0)
		files["/proc/2003/fd"] = "not a directory\n"
		env := secSample(t, files)
		faLink(t, env, held(t, env, "app.log", 2<<20), "/proc/2001/fd/3")
		got := secRun(t, env, hostrules.DeletedFilesHoldingSpace)
		// The readable processes still count; the scan says it is partial.
		if got.State != edgeproto.SecurityDegraded || got.Detail != "/proc/2003/fd" || len(got.Items) != 1 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("another user's fds", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads any directory; needs an unprivileged user")
		}
		env := secSample(t, procFiles(map[int]string{2001: "java"}))
		faMkdir(t, env, "/proc/2001/fd")
		if err := os.Chmod(faHost(env, "/proc/2001/fd"), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(faHost(env, "/proc/2001/fd"), 0o755) })
		got := secRun(t, env, hostrules.DeletedFilesHoldingSpace)
		faExpect(t, got, edgeproto.SecurityDegraded, "permission_denied: /proc/2001/fd")
	})
	t.Run("no proc", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/etc/hostname": "web\n"}), hostrules.DeletedFilesHoldingSpace)
		faExpect(t, got, edgeproto.SecurityFailed, "not_found: /proc")
	})
}

func TestAnomalyRulesCPURunaway(t *testing.T) {
	// Uptime 10000 s; starttime and cpu ticks are in USER_HZ (100).
	sample := func(t *testing.T, uptime string) *secEnv {
		files := map[string]string{
			"/proc/3001/stat": faStat(3001, "miner", 'R', 1, 900000, 49905, 100), // 95% over 9999 s
			"/proc/3002/stat": faStat(3002, "miner", 'R', 1, 900000, 19908, 100), // 92%, same program
			"/proc/3003/stat": faStat(3003, "busy", 'R', 1, 60000, 0, 940000),    // 100% but only 600 s old
			"/proc/3004/stat": faStat(3004, "idle", 'S', 1, 90000, 9990, 100),    // 10%
		}
		if uptime != "" {
			files["/proc/uptime"] = uptime
		}
		env := secSample(t, files)
		faLink(t, env, "/opt/x/miner", "/proc/3001/exe")
		faLink(t, env, "/opt/x/miner", "/proc/3002/exe")
		return env
	}
	t.Run("runaway", func(t *testing.T) {
		got := secRun(t, sample(t, "10000.00 100.00\n"), hostrules.CPURunawayProcess)
		// Keyed by executable, never pid: two processes of one program are one item.
		faExpect(t, got, edgeproto.SecurityOK, "", "/opt/x/miner")
		if a := got.Items[0].Attrs; a["cpu_percent"] != "95" || a["runtime_minutes"] != "166.65" || a["count"] != "2" {
			t.Fatalf("attrs %v", a)
		}
	})
	t.Run("just booted", func(t *testing.T) {
		got := secRun(t, sample(t, "1200.00 100.00\n"), hostrules.CPURunawayProcess)
		faExpect(t, got, edgeproto.SecurityOK, "")
	})
	t.Run("no uptime", func(t *testing.T) {
		got := secRun(t, sample(t, ""), hostrules.CPURunawayProcess)
		faExpect(t, got, edgeproto.SecurityFailed, "not_found: /proc/uptime")
	})
}

func TestAnomalyRulesMemoryHog(t *testing.T) {
	const meminfo = "MemTotal:        1000000 kB\nMemFree:          100000 kB\n"
	sample := func(t *testing.T, meminfo string, rss int) *secEnv {
		files := map[string]string{
			"/proc/3101/stat":   faStat(3101, "postgres", 'S', 1, 0, 0, 100),
			"/proc/3101/status": fmt.Sprintf("Name:\tpostgres\nUid:\t26\t26\t26\t26\nVmRSS:\t%d kB\n", rss),
			"/proc/3101/comm":   "postgres\n",
			"/proc/3102/stat":   faStat(3102, "nginx", 'S', 1, 0, 0, 100),
			"/proc/3102/status": "Name:\tnginx\nUid:\t0\t0\t0\t0\nVmRSS:\t100000 kB\n",
			"/proc/3102/comm":   "nginx\n",
		}
		if meminfo != "" {
			files["/proc/meminfo"] = meminfo
		}
		return secSample(t, files)
	}
	t.Run("hog", func(t *testing.T) {
		got := secRun(t, sample(t, meminfo, 700000), hostrules.MemoryHogProcess)
		// Without a readable exe the key falls back to the process name.
		faExpect(t, got, edgeproto.SecurityOK, "", "postgres")
		if got.Items[0].Attrs["rss_percent"] != "70" {
			t.Fatalf("attrs %v", got.Items[0].Attrs)
		}
	})
	t.Run("modest", func(t *testing.T) {
		faExpect(t, secRun(t, sample(t, meminfo, 500000), hostrules.MemoryHogProcess), edgeproto.SecurityOK, "")
	})
	t.Run("no meminfo", func(t *testing.T) {
		got := secRun(t, sample(t, "", 700000), hostrules.MemoryHogProcess)
		faExpect(t, got, edgeproto.SecurityFailed, "not_found: /proc/meminfo")
	})
}

func TestAnomalyRulesPIDUsage(t *testing.T) {
	sample := func(t *testing.T, threads ...int) *secEnv {
		files := map[string]string{"/proc/sys/kernel/pid_max": "1000\n", "/proc/sys/kernel/threads-max": "500\n"}
		for i, n := range threads {
			files[fmt.Sprintf("/proc/%d/status", 3200+i)] = fmt.Sprintf("Name:\tp\nThreads:\t%d\n", n)
		}
		return secSample(t, files)
	}
	t.Run("near the limit", func(t *testing.T) {
		got := secRun(t, sample(t, 300, 150), hostrules.PIDUsageHigh)
		// Threads count, and the lower of the two kernel limits applies.
		faExpect(t, got, edgeproto.SecurityOK, "", "pids")
		if a := got.Items[0].Attrs; a["used"] != "450" || a["max"] != "500" {
			t.Fatalf("attrs %v", a)
		}
	})
	t.Run("plenty left", func(t *testing.T) {
		faExpect(t, secRun(t, sample(t, 60, 40), hostrules.PIDUsageHigh), edgeproto.SecurityOK, "")
	})
	t.Run("no limits", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/proc/3200/status": "Threads:\t1\n"}), hostrules.PIDUsageHigh)
		faExpect(t, got, edgeproto.SecurityFailed, "not_found: /proc/sys/kernel/pid_max")
	})
}

func TestAnomalyRulesTimeWait(t *testing.T) {
	const ports = "/proc/sys/net/ipv4/ip_local_port_range"
	const header = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	table := func(timeWait int) string {
		var b strings.Builder
		b.WriteString(header)
		b.WriteString("   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 100 1\n")
		for i := range timeWait {
			fmt.Fprintf(&b, "%4d: 0100007F:EA%02X 0200A8C0:01BB 06 00000000:00000000 03:00001000 00000000     0        0 0 3\n", i+1, i%256)
		}
		return b.String()
	}
	t.Run("exhausting the port range", func(t *testing.T) {
		// 60 of the 100 local ports are in TIME_WAIT, split across both tables.
		env := secSample(t, map[string]string{ports: "60000\t60099\n", "/proc/1/net/tcp": table(40), "/proc/1/net/tcp6": table(20)})
		got := secRun(t, env, hostrules.TimeWaitExhaustion)
		faExpect(t, got, edgeproto.SecurityOK, "", "time_wait")
		if a := got.Items[0].Attrs; a["count"] != "60" || a["range"] != "60000-60099" {
			t.Fatalf("attrs %v", a)
		}
	})
	t.Run("host table fallback", func(t *testing.T) {
		env := secSample(t, map[string]string{ports: "60000\t60099\n", "/proc/net/tcp": table(70)})
		faExpect(t, secRun(t, env, hostrules.TimeWaitExhaustion), edgeproto.SecurityOK, "", "time_wait")
	})
	t.Run("few", func(t *testing.T) {
		env := secSample(t, map[string]string{ports: "60000\t60099\n", "/proc/1/net/tcp": table(59)})
		faExpect(t, secRun(t, env, hostrules.TimeWaitExhaustion), edgeproto.SecurityOK, "")
	})
	t.Run("no port range", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{"/proc/1/net/tcp": table(70)}), hostrules.TimeWaitExhaustion)
		faExpect(t, got, edgeproto.SecurityFailed, "not_found: "+ports)
	})
	t.Run("no tables", func(t *testing.T) {
		got := secRun(t, secSample(t, map[string]string{ports: "60000\t60099\n"}), hostrules.TimeWaitExhaustion)
		if got.State != edgeproto.SecurityFailed || len(got.Items) != 0 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("other namespace", func(t *testing.T) {
		// The port range is per namespace: an Edge outside the host's cannot judge it.
		env := secSample(t, map[string]string{ports: "60000\t60099\n", "/proc/1/net/tcp": table(70)})
		faOtherNetNS(t, env)
		faExpect(t, secRun(t, env, hostrules.TimeWaitExhaustion), edgeproto.SecurityNotApplicable, "other_netns")
	})
}
