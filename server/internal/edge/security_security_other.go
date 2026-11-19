//go:build !linux

package edge

import "io/fs"

func secSecurityStat(fs.FileInfo) (uid, gid, mode uint32, dev uint64, supported bool) {
	return 0, 0, 0, 0, false
}
