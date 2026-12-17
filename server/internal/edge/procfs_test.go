package edge

import (
	"context"
	"errors"
	"io/fs"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// hostNS is the network namespace of the fake hosts' Edge.
const hostNS = "net:[4026531992]"

// fakeProc is a /proc tree in memory. A path in deny fails with a permission error, as another
// user's process does for an Edge without CAP_SYS_PTRACE; reads counts the file reads per path.
type fakeProc struct {
	files map[string]string
	links map[string]string
	deny  map[string]bool
	reads map[string]int
}

func newFakeProc(selfNS string) *fakeProc {
	p := &fakeProc{files: map[string]string{}, links: map[string]string{}, deny: map[string]bool{}, reads: map[string]int{}}
	p.links["self/ns/net"] = selfNS
	return p
}

// fakeProcess is one process of a fakeProc: its network namespace link, cgroup file, sockets by
// fd number and environ.
type fakeProcess struct {
	pid     int32
	ns      string
	cgroup  string
	sockets map[int]string // fd -> socket inode
	environ string
}

func (p *fakeProc) add(pr fakeProcess) {
	dir := strconv.Itoa(int(pr.pid)) + "/"
	p.links[dir+"ns/net"] = pr.ns
	p.files[dir+"cgroup"] = pr.cgroup
	p.files[dir+"environ"] = pr.environ
	p.links[dir+"fd/0"] = "/dev/null"
	for fd, inode := range pr.sockets {
		p.links[dir+"fd/"+strconv.Itoa(fd)] = "socket:[" + inode + "]"
	}
}

func deniedErr(op, name string) error {
	return &fs.PathError{Op: op, Path: name, Err: fs.ErrPermission}
}

func missingErr(op, name string) error { return &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist} }

func (p *fakeProc) blocked(name string) bool {
	for d := range p.deny {
		if name == d || strings.HasPrefix(name, d+"/") {
			return true
		}
	}
	return false
}

func (p *fakeProc) ReadDir(name string) ([]string, error) {
	if p.blocked(name) {
		return nil, deniedErr("open", name)
	}
	prefix := ""
	if name != "" {
		prefix = strings.TrimSuffix(name, "/") + "/"
	}
	seen := map[string]bool{}
	for _, m := range []map[string]string{p.files, p.links} {
		for path := range m {
			if rest, ok := strings.CutPrefix(path, prefix); ok && rest != "" {
				first, _, _ := strings.Cut(rest, "/")
				seen[first] = true
			}
		}
	}
	if len(seen) == 0 {
		return nil, missingErr("open", name)
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

func (p *fakeProc) Readlink(name string) (string, error) {
	if p.blocked(name) {
		return "", deniedErr("readlink", name)
	}
	if target, ok := p.links[name]; ok {
		return target, nil
	}
	return "", missingErr("readlink", name)
}

func (p *fakeProc) ReadFile(name string, limit int64) ([]byte, error) {
	if p.blocked(name) {
		return nil, deniedErr("open", name)
	}
	data, ok := p.files[name]
	if !ok {
		return nil, missingErr("open", name)
	}
	p.reads[name]++
	if int64(len(data)) > limit {
		data = data[:limit]
	}
	return []byte(data), nil
}

func TestParseSocketTable(t *testing.T) {
	tcp := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 00000000:18EB 00000000:0000 0A 00000000:00000000 00:00000000 00000000   999        0 4242 1 0 100 0 0 10 0\n" +
		"   1: 0100007F:1F90 0100007F:D431 01 00000000:00000000 00:00000000 00000000   999        0 4243 1 0 20 4 30 10 -1\n"
	got := slices.Collect(parseSocketTable(t.Context(), []byte(tcp), "tcp"))
	if len(got) != 2 || got[0].status != "LISTEN" || got[0].lport != 6379 || got[0].local != netip.IPv4Unspecified() || got[0].inode != "4242" ||
		got[1].status != "ESTABLISHED" || got[1].local.String() != "127.0.0.1" || got[1].rport != 54321 {
		t.Fatalf("tcp: %+v", got)
	}
	tcp6 := "header\n   0: 00000000000000000000000001000000:0CEA 00000000000000000000000000000000:0000 0A 0 0 0 0 0 0 0 77 1\n"
	if got := slices.Collect(parseSocketTable(t.Context(), []byte(tcp6), "tcp")); len(got) != 1 || got[0].local.String() != "::1" || got[0].lport != 3306 {
		t.Fatalf("tcp6: %+v", got)
	}
}

type cancelFDProc struct {
	*fakeProc
	cancel  context.CancelFunc
	readsFD int
}

func (p *cancelFDProc) Readlink(name string) (string, error) {
	if strings.Contains(name, "/fd/") {
		p.readsFD++
		p.cancel()
	}
	return p.fakeProc.Readlink(name)
}

func TestNamespaceCancelDuringFDScan(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &cancelFDProc{fakeProc: newFakeProc(hostNS), cancel: cancel}
	p.add(fakeProcess{pid: 1, ns: hostNS, sockets: map[int]string{1: "33", 2: "44"}})
	p.files["1/net/tcp"] = "header\n"
	_, _, err := readNamespaceSockets(ctx, p, []nsMember{{pid: 1}}, hostNS, false)
	if !errors.Is(err, context.Canceled) || p.readsFD != 1 || p.reads["1/net/tcp"] != 0 {
		t.Fatalf("FD reads=%d, table reads=%v, err=%v", p.readsFD, p.reads, err)
	}
}

func TestNamespaceSocketTableLimit(t *testing.T) {
	p := newFakeProc(hostNS)
	p.add(fakeProcess{pid: 1, ns: hostNS, sockets: map[int]string{1: "33"}})
	const row = "0: 00000000:1538 00000000:0000 0A 0 0 0 1000 0 33"
	const limit = socketTableLimit
	data := "header\n" + row + "\n"
	data += strings.Repeat(" ", limit-len(data)-len(row)) + row
	p.files["1/net/tcp"] = data + "9\n"
	got, _, err := readNamespaceSockets(t.Context(), p, []nsMember{{pid: 1}}, hostNS, false)
	if len(got) != 1 || !errors.Is(err, errSocketTableLimit) {
		t.Fatalf("incomplete inode matched or truncation hidden: sockets=%d, err=%v", len(got), err)
	}
	p.files["1/net/udp"] = p.files["1/net/tcp"]
	p.files["1/net/tcp"] = "header\n"
	scan := &procScan{namespaces: map[string][]nsMember{hostNS: {{pid: 1}}}}
	namespaceSockets(t.Context(), p, scan, func(int32) string { return "" })
	if !scan.udpLimited || scan.socketLimited {
		t.Fatalf("UDP limit should affect only listeners: %+v", scan)
	}
	p.files["1/net/tcp"] = data
	got, _, err = readNamespaceSockets(t.Context(), p, []nsMember{{pid: 1}}, hostNS, false)
	if len(got) != 2 || err != nil {
		t.Fatalf("exact limit: sockets=%d, err=%v", len(got), err)
	}
}

func BenchmarkNamespaceSocketsSparse(b *testing.B) {
	p := newFakeProc(hostNS)
	p.add(fakeProcess{pid: 1, ns: hostNS, sockets: map[int]string{1: "33"}})
	const row = "0: 00000000:1538 00000000:0000 0A 0 0 0 1000 0 "
	p.files["1/net/tcp"] = "header\n" + strings.Repeat(row+"339\n", 10000) + row + "33\n"
	b.ReportAllocs()
	for b.Loop() {
		got, _, err := readNamespaceSockets(b.Context(), p, []nsMember{{pid: 1}}, hostNS, false)
		if len(got) != 1 || err != nil {
			b.Fatalf("sockets=%d err=%v", len(got), err)
		}
	}
}
