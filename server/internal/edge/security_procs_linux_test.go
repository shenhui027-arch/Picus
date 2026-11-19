//go:build linux

package edge

import (
	"os"
	"path/filepath"
	"testing"
)

// A sample /proc: one process whose name has a space and parentheses, its fds, and the host's TCP
// table with a listener it holds and an established connection.
func TestSecuritySharedReaders(t *testing.T) {
	env := secSample(t, map[string]string{
		"/proc/uptime":     "5000.00 100.00\n",
		"/proc/42/stat":    "42 (my (odd) prog) S 1 42 42 0 -1 4194304 0 0 0 0 1200 300 0 0 20 0 1 0 2000 0 0 0\n",
		"/proc/42/status":  "Name:\tmy (odd) prog\nUid:\t1000\t1000\t1000\t1000\nVmRSS:\t  2048 kB\nThreads:\t3\n",
		"/proc/42/comm":    "my (odd) prog\n",
		"/proc/42/cmdline": "/opt/app/bin/prog\x00--port\x008080\x00",
		"/proc/1/net/tcp":  "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 31337 1\n   1: 0100007F:1F90 0200A8C0:D431 01 00000000:00000000 00:00000000 00000000  1000        0 31338 1\n",
		"/proc/1/stat":     "1 (systemd) S 0 1 1 0 -1 4194560 0 0 0 0 10 10 0 0 20 0 1 0 1 0 0 0\n",
	})
	root := filepath.FromSlash(env.root)
	mustLink := func(target, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	mustLink("/opt/app/bin/prog (deleted)", filepath.Join(root, "proc", "42", "exe"))
	mustLink("socket:[31337]", filepath.Join(root, "proc", "42", "fd", "0"))
	mustLink("/dev/null", filepath.Join(root, "proc", "42", "fd", "1"))

	procs, err := secProcesses(env)
	if err != nil {
		t.Fatal(err)
	}
	var p *secProc
	for i := range procs {
		if procs[i].PID == 42 {
			p = &procs[i]
		}
	}
	if p == nil {
		t.Fatalf("process 42 missing: %+v", procs)
	}
	if p.Comm != "my (odd) prog" || p.PPID != 1 || p.UID != 1000 || p.Exe != "/opt/app/bin/prog (deleted)" ||
		p.Cmdline != "/opt/app/bin/prog --port 8080" || p.FD0 != "socket:[31337]" || p.CPUTicks != 1500 || p.StartTick != 2000 || p.RSSKiB != 2048 {
		t.Fatalf("process = %+v", *p)
	}
	if up := secUptime(env); up != 5000 {
		t.Fatalf("uptime %v", up)
	}

	socks, err := secTCPSockets(env)
	if err != nil || len(socks) != 2 {
		t.Fatalf("sockets %+v %v", socks, err)
	}
	if !socks[0].Listen || socks[0].Local.Port() != 8080 || socks[1].Listen || !socks[1].Established || socks[1].Remote.Addr().String() != "192.168.0.2" {
		t.Fatalf("sockets %+v", socks)
	}
	if owners := secSocketOwners(env); owners["31337"] != 42 {
		t.Fatalf("owners %v", owners)
	}
}
