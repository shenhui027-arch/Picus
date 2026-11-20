package edge

import (
	"io/fs"
	"sort"
	"strconv"
	"strings"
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
