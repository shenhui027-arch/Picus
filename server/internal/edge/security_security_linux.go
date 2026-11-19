//go:build linux

package edge

import (
	"io/fs"
	"syscall"
)

func secSecurityStat(info fs.FileInfo) (uid, gid, mode uint32, dev uint64, supported bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, 0, 0, false
	}
	return st.Uid, st.Gid, uint32(st.Mode) & 07777, uint64(st.Dev), true
}
