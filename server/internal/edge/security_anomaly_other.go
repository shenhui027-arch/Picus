//go:build !linux

package edge

import "io/fs"

func secAnomalyDeletedStat(_ string) (fs.FileInfo, uint64, error) {
	return nil, 0, nil
}
