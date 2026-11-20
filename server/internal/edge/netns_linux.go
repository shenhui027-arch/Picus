//go:build linux

package edge

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

// What listens inside this machine's containers. A container on a bridge network has a network
// namespace of its own, so its sockets are not in the host's socket tables; the processes are on
// the host all the same. Every process whose network namespace is not the Edge's own and whose
// cgroup names a container is grouped by namespace; the namespace's listening sockets are read
// through one of its processes and given to the process that holds each. Telling the namespaces
// apart and seeing other users' sockets takes CAP_SYS_PTRACE (and CAP_DAC_READ_SEARCH for their fd
// directories); without them the list is simply shorter.

// containerIDPattern is a runtime's container id as cgroup paths carry it: Docker, containerd,
// CRI-O and Podman all use 64 hex digits ("/docker/<id>", "docker-<id>.scope", "crio-<id>.scope",
// "libpod-<id>.scope", "/kubepods/.../<id>").
var containerIDPattern = regexp.MustCompile(`[0-9a-f]{64}`)

// containerOfCgroup is the container id in a /proc/<pid>/cgroup file, or "" when there is none.
func containerOfCgroup(cgroup []byte) string {
	ids := containerIDPattern.FindAll(cgroup, -1)
	if len(ids) == 0 {
		return ""
	}
	return string(ids[len(ids)-1])
}

type nsMember struct {
	pid       int32
	container string
}

func (c *collector) containerListeners(ctx context.Context, names *processNames) []edgeproto.Listener {
	self, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	namespaces := map[string][]nsMember{}
	for _, e := range entries {
		if ctx.Err() != nil {
			return nil
		}
		pid, err := strconv.ParseInt(e.Name(), 10, 32)
		if err != nil {
			continue
		}
		dir := "/proc/" + e.Name()
		ns, err := os.Readlink(dir + "/ns/net")
		if err != nil || ns == self {
			continue
		}
		cgroup, err := os.ReadFile(dir + "/cgroup")
		if err != nil {
			continue
		}
		if id := containerOfCgroup(cgroup); id != "" {
			namespaces[ns] = append(namespaces[ns], nsMember{int32(pid), id})
		}
	}
	keys := make([]string, 0, len(namespaces))
	for ns := range namespaces {
		keys = append(keys, ns)
	}
	sort.Strings(keys)
	var out []edgeproto.Listener
	for _, ns := range keys {
		if ctx.Err() != nil {
			break
		}
		members := namespaces[ns]
		owners := map[string]nsMember{} // socket inode -> the process holding it, lowest pid first
		for _, m := range members {
			inodes, err := socketInodes(m.pid)
			if c.fdDenied == nil && errors.Is(err, os.ErrPermission) {
				c.fdDenied = err
			}
			for _, inode := range inodes {
				if cur, ok := owners[inode]; !ok || m.pid < cur.pid {
					owners[inode] = m
				}
			}
		}
		if len(owners) == 0 {
			continue
		}
		byContainer := map[string][]sock{}
		for _, table := range []struct{ file, proto string }{{"tcp", "tcp"}, {"tcp6", "tcp"}, {"udp", "udp"}, {"udp6", "udp"}} {
			data, err := os.ReadFile("/proc/" + strconv.Itoa(int(members[0].pid)) + "/net/" + table.file)
			if err != nil {
				continue
			}
			for _, s := range parseSocketTable(data, table.proto) {
				if m, ok := owners[s.inode]; ok {
					s.pid = m.pid
					byContainer[m.container] = append(byContainer[m.container], s.sock)
				}
			}
		}
		ids := make([]string, 0, len(byContainer))
		for id := range byContainer {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			listeners, _ := buildListeners(byContainer[id], names.name, edgeproto.MaxListeners)
			for i := range listeners {
				listeners[i].Container = id
			}
			out = append(out, listeners...)
		}
	}
	return out
}

// socketInodes are the inodes of the sockets a process holds, from its fd directory.
func socketInodes(pid int32) ([]string, error) {
	dir := "/proc/" + strconv.Itoa(int(pid)) + "/fd/"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	var denied error
	for _, e := range entries {
		target, err := os.Readlink(dir + e.Name())
		if err != nil {
			if denied == nil && errors.Is(err, os.ErrPermission) {
				denied = err
			}
			continue
		}
		if inode, ok := strings.CutPrefix(target, "socket:["); ok {
			out = append(out, strings.TrimSuffix(inode, "]"))
		}
	}
	return out, denied
}

type tableSock struct {
	sock
	inode string
}

// parseSocketTable reads a /proc/<pid>/net/{tcp,tcp6,udp,udp6} table:
//
//	sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
//	 0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 31337 ...
//
// Addresses are hex in host byte order per 32-bit word; st 0A is LISTEN for TCP.
func parseSocketTable(data []byte, proto string) []tableSock {
	var out []tableSock
	for i, line := range bytes.Split(data, []byte("\n")) {
		f := strings.Fields(string(line))
		if i == 0 || len(f) < 10 {
			continue
		}
		local, lport, ok1 := procAddr(f[1])
		remote, rport, ok2 := procAddr(f[2])
		if !ok1 || !ok2 {
			continue
		}
		s := tableSock{sock: sock{proto: proto, local: local, lport: lport, remote: remote, rport: rport, hasRemoteEntry: true}, inode: f[9]}
		if proto == "tcp" && f[3] == "0A" {
			s.status = "LISTEN"
		}
		out = append(out, s)
	}
	return out
}

// procAddr decodes "0100007F:1F90" or a 32-digit IPv6 form with its port.
func procAddr(s string) (netip.Addr, uint16, bool) {
	host, port, ok := strings.Cut(s, ":")
	if !ok {
		return netip.Addr{}, 0, false
	}
	p, err := strconv.ParseUint(port, 16, 16)
	raw, err2 := hex.DecodeString(host)
	if err != nil || err2 != nil || (len(raw) != 4 && len(raw) != 16) {
		return netip.Addr{}, 0, false
	}
	// Each 32-bit word is in host (little-endian) order.
	for w := 0; w < len(raw); w += 4 {
		raw[w], raw[w+1], raw[w+2], raw[w+3] = raw[w+3], raw[w+2], raw[w+1], raw[w]
	}
	addr, _ := netip.AddrFromSlice(raw)
	return addr.Unmap(), uint16(p), true
}
