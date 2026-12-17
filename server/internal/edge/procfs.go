package edge

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// procReader reads a /proc tree. Names are relative to its root ("1234/ns/net"); the Edge reads
// the machine's /proc, tests a fake tree that can also refuse a read.
type procReader interface {
	ReadDir(name string) ([]string, error)
	Readlink(name string) (string, error)
	// ReadFile reads at most limit bytes of the file; a longer file is cut, not an error.
	ReadFile(name string, limit int64) ([]byte, error)
}

// osProc is the machine's /proc under root.
type osProc struct{ root string }

var hostProc procReader = osProc{root: "/proc"}

func (p osProc) ReadDir(name string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(p.root, name))
	if err != nil {
		return nil, err
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out, nil
}

func (p osProc) Readlink(name string) (string, error) {
	return os.Readlink(filepath.Join(p.root, name))
}

func (p osProc) ReadFile(name string, limit int64) ([]byte, error) {
	f, err := os.Open(filepath.Join(p.root, name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func pidPath(pid int32, rel string) string { return strconv.Itoa(int(pid)) + "/" + rel }

// procScan is one pass over /proc: which network namespace and which container each process is
// in. It is read once per topology.observe and shared by the socket tables, the identities and
// the containers section.
type procScan struct {
	hostNamespace string
	hostMembers   []nsMember
	// namespaces groups, by the target of their ns/net link, the processes of containers whose
	// network namespace is not the Edge's own; each list is ordered by pid.
	namespaces map[string][]nsMember
	// hostContainerOf indexes hostMembers by PID for the host socket tables.
	hostContainerOf map[int32]string
	// members are each container's processes, lowest pid first.
	members map[string][]int32
	// scopes are the NetScope of the containers with a network namespace of their own.
	scopes map[string]string
	// denied is the first permission error met while reading processes or their sockets.
	denied error
	// cut is set when the deadline stopped the scan or the namespace reads before the end.
	cut           bool
	socketLimited bool // a namespace TCP table exceeded the byte budget
	udpLimited    bool // only listeners depend on UDP tables
}

type nsMember struct {
	pid       int32
	container string
}

// netScopeOf turns a namespace link ("net:[4026532547]") into a NetScope ("netns:4026532547").
func netScopeOf(link string) string {
	inode := strings.TrimSuffix(strings.TrimPrefix(link, "net:["), "]")
	return "netns:" + inode
}
