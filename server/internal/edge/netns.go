package edge

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"iter"
	"net/netip"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"picus/internal/edgeproto"
)

// What the processes inside this machine's containers hold. A container on a bridge or pod
// network has a network namespace of its own, so its sockets are not in the host's socket tables;
// the processes are on the host all the same. Every process whose network namespace is not the
// Edge's own and whose cgroup names a container is grouped by namespace; each namespace's socket
// tables are read once, through one of its processes, and each socket is given to the process
// that holds it. Telling the namespaces apart and seeing other users' sockets takes
// CAP_SYS_PTRACE (and CAP_DAC_READ_SEARCH for their fd directories); without them the lists are
// shorter and say so in HostObservation.Incomplete.
//
// Where ns/net cannot be read (kernels before 3.8), no namespace but the Edge's own shows: the
// Edge then reports only the host's sockets.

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

// scanProcesses walks proc once. For every numeric entry it reads ns/net and cgroup (at most 64
// KiB); a process that is in a container is recorded in members whatever its
// namespace, and also in namespaces and scopes (netScopeOf) when its namespace is not the one of
// "self/ns/net". A process that has exited is skipped; the first os.ErrPermission is kept in
// denied. When the Edge's own namespace cannot be read, namespaces stays empty and members
// is still filled. ctx running out sets cut and returns what was read. The maps are never nil.
func scanProcesses(ctx context.Context, proc procReader) *procScan {
	scan := &procScan{
		namespaces:      map[string][]nsMember{},
		hostContainerOf: map[int32]string{},
		members:         map[string][]int32{},
		scopes:          map[string]string{},
	}
	if ctx.Err() != nil {
		scan.cut = true
		return scan
	}
	noteDenied := func(err error) {
		if scan.denied == nil && errors.Is(err, os.ErrPermission) {
			scan.denied = err
		}
	}
	self, selfErr := proc.Readlink("self/ns/net")
	scan.hostNamespace = self
	noteDenied(selfErr)
	entries, err := proc.ReadDir("")
	noteDenied(err)
	for _, name := range entries {
		if ctx.Err() != nil {
			scan.cut = true
			break
		}
		number, err := strconv.ParseUint(name, 10, 31)
		if err != nil || number == 0 {
			continue
		}
		pid := int32(number)
		link, linkErr := proc.Readlink(pidPath(pid, "ns/net"))
		noteDenied(linkErr)
		cgroup, err := proc.ReadFile(pidPath(pid, "cgroup"), 64<<10)
		if err != nil {
			noteDenied(err)
			continue
		}
		container := containerOfCgroup(cgroup)
		if container == "" {
			continue
		}
		scan.members[container] = append(scan.members[container], pid)
		if selfErr == nil && linkErr == nil {
			member := nsMember{pid: pid, container: container}
			if link == self {
				scan.hostContainerOf[pid] = container
				scan.hostMembers = append(scan.hostMembers, member)
			} else {
				scan.namespaces[link] = append(scan.namespaces[link], member)
				scan.scopes[container] = netScopeOf(link)
			}
		}
	}
	for _, members := range scan.members {
		sort.Slice(members, func(i, j int) bool { return members[i] < members[j] })
	}
	for _, members := range scan.namespaces {
		sort.Slice(members, func(i, j int) bool { return members[i].pid < members[j].pid })
	}
	return scan
}

// namespaceSockets reads the socket tables of every namespace in scan, in sorted namespace order.
//
// Per namespace: the socket inodes of each member (socketInodes) map to their holder, lowest pid
// first; the four tables tcp, tcp6, udp, udp6 are read once, from the first member whose
// pidPath(pid, "net/tcp") can be read (a missing tcp6 or udp6, IPv6 being off, is no error).
// Only sockets with a holder are kept, each with pid, container and scope set from it.
//
// It returns the namespaces' listeners, built per container with buildListeners and given
// Container and NetScope as before, and their LISTEN and ESTABLISHED TCP sockets for
// foldConnections.
// Permission errors go to scan.denied; ctx running out sets scan.cut and stops between
// namespaces.
func namespaceSockets(ctx context.Context, proc procReader, scan *procScan, procName func(int32) string) ([]edgeproto.Listener, []sock) {
	var listeners []edgeproto.Listener
	var connections []sock
	namespaces := make([]string, 0, len(scan.namespaces))
	for link := range scan.namespaces {
		namespaces = append(namespaces, link)
	}
	sort.Strings(namespaces)
	noteDenied := func(err error) {
		if scan.denied == nil && errors.Is(err, os.ErrPermission) {
			scan.denied = err
		}
	}
	for _, link := range namespaces {
		if ctx.Err() != nil {
			scan.cut = true
			break
		}
		members := scan.namespaces[link]
		scope := netScopeOf(link)
		groups := map[string][]sock{}
		sockets, _, err := readNamespaceSockets(ctx, proc, members, link, true)
		noteDenied(err)
		scan.cut = scan.cut || ctx.Err() != nil
		scan.socketLimited = scan.socketLimited || errors.Is(err, errSocketTableLimit)
		scan.udpLimited = scan.udpLimited || errors.Is(err, errUDPSocketTableLimit)
		for _, s := range sockets {
			s.scope = scope
			// The listening ones tell foldConnections which connections are inbound.
			if s.proto == "tcp" && (s.status == "ESTABLISHED" || s.status == "LISTEN") {
				connections = append(connections, s)
			}
			if s.status != "ESTABLISHED" {
				groups[s.container] = append(groups[s.container], s)
			}
		}

		containers := make([]string, 0, len(groups))
		for container := range groups {
			containers = append(containers, container)
		}
		sort.Strings(containers)
		for _, container := range containers {
			sockets := groups[container]
			group, _ := buildListeners(sockets, procName, len(sockets))
			listeners = append(listeners, group...)
		}
	}
	return listeners, connections
}

const socketTableLimit = 16 << 20

var (
	errSocketTableLimit    = errors.New("TCP 套接字表超过读取上限")
	errUDPSocketTableLimit = errors.New("UDP 套接字表超过读取上限")
)

func readSocketTable(proc procReader, path string) ([]byte, error) {
	data, err := proc.ReadFile(path, socketTableLimit+1)
	if err != nil || len(data) <= socketTableLimit {
		return data, err
	}
	prefix := data[:socketTableLimit]
	// The extra byte can also tell us that the last record in the prefix is complete.
	if data[socketTableLimit] != '\n' {
		prefix = prefix[:bytes.LastIndexByte(prefix, '\n')+1]
	}
	return prefix, errSocketTableLimit
}

// readNamespaceSockets joins each table to the file descriptors of the specified members.
// Recheck cached members, since a PID may have been recycled.
func readNamespaceSockets(ctx context.Context, proc procReader, members []nsMember, link string, udp bool) ([]sock, int32, error) {
	holders := map[string]nsMember{}
	var denied error
	noteDenied := func(err error) {
		if denied == nil && errors.Is(err, os.ErrPermission) {
			denied = err
		}
	}
	for _, member := range members {
		if err := ctx.Err(); err != nil {
			return nil, 0, errors.Join(denied, err)
		}
		current, err := proc.Readlink(pidPath(member.pid, "ns/net"))
		noteDenied(err)
		if err != nil || current != link {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, errors.Join(denied, err)
		}
		cgroup, err := proc.ReadFile(pidPath(member.pid, "cgroup"), 64<<10)
		noteDenied(err)
		if err != nil || containerOfCgroup(cgroup) != member.container {
			continue
		}
		inodes, err := socketInodes(ctx, proc, member.pid)
		noteDenied(err)
		if err := ctx.Err(); err != nil {
			return nil, 0, errors.Join(denied, err)
		}
		for _, inode := range inodes {
			if _, exists := holders[inode]; !exists {
				holders[inode] = member
			}
		}
	}
	if len(holders) == 0 {
		return nil, 0, errors.Join(denied, ctx.Err())
	}
	var pid int32
	var tcp []byte
	var tableErr error
	for _, member := range members {
		if err := ctx.Err(); err != nil {
			return nil, 0, errors.Join(denied, err)
		}
		current, err := proc.Readlink(pidPath(member.pid, "ns/net"))
		noteDenied(err)
		if err != nil || current != link {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, 0, errors.Join(denied, err)
		}
		data, err := readSocketTable(proc, pidPath(member.pid, "net/tcp"))
		if errors.Is(err, errSocketTableLimit) {
			tableErr = errSocketTableLimit
		} else if err != nil {
			noteDenied(err)
			continue
		}
		pid, tcp = member.pid, data
		break
	}
	if pid == 0 {
		if err := ctx.Err(); err != nil {
			return nil, 0, errors.Join(denied, err)
		}
		return nil, 0, errors.Join(denied, errors.New("无法读取容器 TCP 表"))
	}
	var sockets []sock
	collect := func(data []byte, proto string) {
		for row := range parseSocketTable(ctx, data, proto) {
			if holder, ok := holders[row.inode]; ok {
				s := row.sock
				s.pid, s.container = holder.pid, holder.container
				sockets = append(sockets, s)
			}
		}
	}
	collect(tcp, "tcp")
	for _, table := range []struct{ name, proto string }{
		{"tcp6", "tcp"}, {"udp", "udp"}, {"udp6", "udp"},
	} {
		if table.proto == "udp" && !udp {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		data, err := readSocketTable(proc, pidPath(pid, "net/"+table.name))
		switch {
		case errors.Is(err, errSocketTableLimit):
			limitErr := errSocketTableLimit
			if table.proto == "udp" {
				limitErr = errUDPSocketTableLimit
			}
			if !errors.Is(tableErr, limitErr) {
				tableErr = errors.Join(tableErr, limitErr)
			}
		case err != nil:
			noteDenied(err)
			if table.name == "tcp6" && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
				tableErr = errors.Join(tableErr, err)
			}
			continue
		}
		collect(data, table.proto)
	}
	return sockets, pid, errors.Join(denied, tableErr, ctx.Err())
}

// socketInodes are the inodes of the sockets a process holds, from its fd directory. The first
// permission error and any cancellation are returned along with what was read.
func socketInodes(ctx context.Context, proc procReader, pid int32) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := proc.ReadDir(pidPath(pid, "fd"))
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, errors.Join(err, ctx.Err())
		}
		return nil, ctx.Err()
	}
	var inodes []string
	var denied error
	for _, name := range entries {
		if ctx.Err() != nil {
			break
		}
		link, err := proc.Readlink(pidPath(pid, "fd/"+name))
		if err != nil {
			if denied == nil && errors.Is(err, os.ErrPermission) {
				denied = err
			}
			continue
		}
		if inode, ok := strings.CutPrefix(link, "socket:["); ok {
			if inode, ok := strings.CutSuffix(inode, "]"); ok && inode != "" {
				inodes = append(inodes, inode)
			}
		}
	}
	return inodes, errors.Join(denied, ctx.Err())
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
// Addresses are hex in host byte order per 32-bit word; for TCP, st 0A is LISTEN and 01 is
// ESTABLISHED.
func parseSocketTable(ctx context.Context, data []byte, proto string) iter.Seq[tableSock] {
	return func(yield func(tableSock) bool) {
		_, rows, _ := bytes.Cut(data, []byte("\n")) // skip the header
		for line := range bytes.Lines(rows) {
			if ctx.Err() != nil {
				return
			}
			var fields [10][]byte
			n := 0
			for field := range bytes.FieldsSeq(line) {
				fields[n] = field
				n++
				if n == len(fields) {
					break
				}
			}
			if n < len(fields) {
				continue
			}
			local, lport, ok1 := procAddr(string(fields[1]))
			remote, rport, ok2 := procAddr(string(fields[2]))
			if !ok1 || !ok2 {
				continue
			}
			s := tableSock{sock: sock{proto: proto, local: local, lport: lport, remote: remote, rport: rport, hasRemoteEntry: true}, inode: string(fields[9])}
			if proto == "tcp" {
				switch string(fields[3]) {
				case "0A":
					s.status = "LISTEN"
				case "01":
					s.status = "ESTABLISHED"
				}
			}
			if !yield(s) {
				return
			}
		}
	}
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
