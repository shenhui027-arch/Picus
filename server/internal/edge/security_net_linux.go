//go:build linux

package edge

import (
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
	if sockets, err := secProcTCPSockets(e, 1); err == nil {
		return sockets, nil
	}
	return secReadTCPTables(e, filepath.Join(cmp.Or(e.proc, "/proc"), "net"))
}

// secProcTCPSockets reads the tables of one process's network namespace (/proc/<pid>/net/tcp{,6}).
func secProcTCPSockets(e *secEnv, pid int) ([]secSocket, error) {
	dir := filepath.Join(cmp.Or(e.proc, "/proc"), strconv.Itoa(pid), "net")
	return secReadTCPTables(e, dir)
}

func secReadTCPTables(e *secEnv, dir string) ([]secSocket, error) {
	type result struct {
		sockets []secSocket
		err     error
	}
	snapshot := secCached(e, "tcp:"+dir, func() result {
		var snapshot result
		read := false
		for _, name := range []string{"tcp", "tcp6"} {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				snapshot.err = errors.Join(snapshot.err, err)
				continue
			}
			read = true
			snapshot.sockets = append(snapshot.sockets, secParseTCPTable(data)...)
		}
		if read {
			snapshot.err = nil
		}
		return snapshot
	})
	return snapshot.sockets, snapshot.err
}

func secParseTCPTable(data []byte) []secSocket {
	_, rows, _ := bytes.Cut(data, []byte("\n"))
	var sockets []secSocket
	// Keep the raw state tied to its row, including rows that share inode 0.
	row := []byte{'\n'} // parseSocketTable skips the first line.
	for line := range bytes.SplitSeq(rows, []byte("\n")) {
		row = append(row[:1], line...)
		for _, s := range parseSocketTable(row, "tcp") {
			fields := bytes.Fields(line)
			sockets = append(sockets, secSocket{
				Local:       netip.AddrPortFrom(s.local, s.lport),
				Remote:      netip.AddrPortFrom(s.remote, s.rport),
				Listen:      s.status == "LISTEN",
				Established: string(fields[3]) == "01",
				Inode:       s.inode,
			})
		}
	}
	return sockets
}

// secSocketOwners maps socket inodes to the pid holding them, from every process's fd directory
// (at most 200000 fds in all), once per scan.
func secSocketOwners(e *secEnv) map[string]int {
	return secCached(e, "socket-owners", func() map[string]int {
		owners := make(map[string]int)
		root := cmp.Or(e.proc, "/proc")
		entries, err := os.ReadDir(root)
		if err != nil {
			return owners
		}
		remaining := 200000
		for _, entry := range entries {
			if remaining == 0 {
				break
			}
			pid, err := strconv.Atoi(entry.Name())
			if !entry.IsDir() || err != nil || pid <= 0 {
				continue
			}
			dir := filepath.Join(root, entry.Name(), "fd")
			f, err := os.Open(dir)
			if err != nil {
				continue
			}
			fds, _ := f.ReadDir(remaining)
			f.Close()
			remaining -= len(fds)
			for _, fd := range fds {
				target, err := os.Readlink(filepath.Join(dir, fd.Name()))
				if err != nil {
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
		}
		return owners
	})
}
