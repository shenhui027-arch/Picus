//go:build linux

package edge

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// secTCPSockets reads tcp and tcp6 of the host's network namespace (pid 1's, else /proc/net),
// once per scan. err is set when neither table can be read.
func secTCPSockets(e *secEnv) ([]secSocket, error) {
	root := cmp.Or(e.proc, "/proc")
	snapshot := secReadTCPTables(e, filepath.Join(root, "1", "net"))
	if snapshot.err != nil {
		snapshot = secReadTCPTables(e, filepath.Join(root, "net"))
		snapshot.detail = "other_netns"
	}
	if snapshot.detail != "" {
		e.cache.Store("tcp-coverage", snapshot.detail)
	}
	return snapshot.sockets, snapshot.err
}

// secProcTCPSockets reads the tables of one process's network namespace (/proc/<pid>/net/tcp{,6}).
func secProcTCPSockets(e *secEnv, pid int) ([]secSocket, error) {
	dir := filepath.Join(cmp.Or(e.proc, "/proc"), strconv.Itoa(pid), "net")
	snapshot := secReadTCPTables(e, dir)
	return snapshot.sockets, snapshot.err
}

type secTCPSnapshot struct {
	sockets []secSocket
	err     error
	detail  string
}

func secReadTCPTables(e *secEnv, dir string) secTCPSnapshot {
	return secCached(e, "tcp:"+dir, func() secTCPSnapshot {
		var snapshot secTCPSnapshot
		read := false
		for _, name := range []string{"tcp", "tcp6"} {
			var err error
			snapshot.sockets, err = secReadTCPTable(snapshot.sockets, filepath.Join(dir, name))
			switch {
			case err == nil:
				read = true
			case name == "tcp6" && errors.Is(err, os.ErrNotExist):
				// IPv6 can be disabled in the kernel.
				continue
			default:
				snapshot.detail = secDetail("partial", name)
				snapshot.err = errors.Join(snapshot.err, err)
			}
		}
		if read {
			snapshot.err = nil
		}
		return snapshot
	})
}

func secReadTCPTable(sockets []secSocket, filename string) ([]secSocket, error) {
	f, err := os.Open(filename)
	if err != nil {
		return sockets, err
	}
	defer f.Close()

	rows := bufio.NewScanner(f)
	rows.Scan() // header
	for rows.Scan() {
		fields := bytes.Fields(rows.Bytes())
		if len(fields) < 10 {
			continue
		}
		local, lport, localOK := procAddr(string(fields[1]))
		remote, rport, remoteOK := procAddr(string(fields[2]))
		if !localOK || !remoteOK {
			continue
		}
		state := string(fields[3])
		sockets = append(sockets, secSocket{
			Local:       netip.AddrPortFrom(local, lport),
			Remote:      netip.AddrPortFrom(remote, rport),
			Listen:      state == "0A",
			Established: state == "01",
			Inode:       string(fields[9]),
		})
	}
	return sockets, rows.Err()
}

// secTCPCoverage reports what completed socket and fd reads could not see.
func secTCPCoverage(e *secEnv) string {
	for _, key := range []string{"tcp-coverage", "socket-owner-coverage"} {
		if detail, ok := e.cache.Load(key); ok {
			return detail.(string)
		}
	}
	return ""
}

// secSameNetNS says whether the Edge and pid 1 share a network namespace.
func secSameNetNS(e *secEnv) bool {
	root := cmp.Or(e.proc, "/proc")
	self, err := os.Readlink(filepath.Join(root, "self", "ns", "net"))
	if err != nil {
		return false
	}
	host, err := os.Readlink(filepath.Join(root, "1", "ns", "net"))
	return err == nil && self == host
}

// secSocketOwners maps socket inodes to the pid holding them, from every process's fd directory
// (at most 200000 fds in all), once per scan.
func secSocketOwners(e *secEnv) map[string]int {
	return secCached(e, "socket-owners", func() map[string]int {
		owners := make(map[string]int)
		root := cmp.Or(e.proc, "/proc")
		procs, err := os.Open(root)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				e.cache.Store("socket-owner-coverage", "permission_denied: fd")
			}
			return owners
		}
		defer procs.Close()

		remaining := 200000
		denied := false
		for {
			entries, err := procs.ReadDir(128)
			denied = denied || errors.Is(err, os.ErrPermission)
			for _, entry := range entries {
				pid, err := strconv.Atoi(entry.Name())
				if !entry.IsDir() || err != nil || pid <= 0 {
					continue
				}
				dir := filepath.Join(root, entry.Name(), "fd")
				count, fdDenied := secReadSocketOwners(owners, dir, pid, remaining)
				denied = denied || fdDenied
				remaining -= count
				if remaining == 0 {
					e.cache.Store("socket-owner-coverage", "truncated: fd")
					return owners
				}
			}
			if err != nil {
				break
			}
		}
		if denied {
			e.cache.Store("socket-owner-coverage", "permission_denied: fd")
		}
		return owners
	})
}

func secReadSocketOwners(owners map[string]int, dir string, pid, limit int) (count int, denied bool) {
	f, err := os.Open(dir)
	if err != nil {
		return 0, errors.Is(err, os.ErrPermission)
	}
	defer f.Close()

	for count < limit {
		fds, err := f.ReadDir(min(256, limit-count))
		count += len(fds)
		denied = denied || errors.Is(err, os.ErrPermission)
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(dir, fd.Name()))
			if err != nil {
				denied = denied || errors.Is(err, os.ErrPermission)
				continue
			}
			inode, prefix := strings.CutPrefix(target, "socket:[")
			inode, suffix := strings.CutSuffix(inode, "]")
			if !prefix || !suffix {
				continue
			}
			if owner, exists := owners[inode]; !exists || pid < owner {
				owners[inode] = pid
			}
		}
		if err != nil {
			break
		}
	}
	return count, denied
}
