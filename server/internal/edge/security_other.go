//go:build !linux

package edge

import (
	"io/fs"
	"os"
)

const secOpenFlags = 0

// Only sample scans reach this on platforms without a machine environment.
func secOpenKeyFile(root, filename string, _ uint32) (*os.File, int64, error) {
	st, err := os.Lstat(root + filename)
	if err != nil {
		return nil, 0, err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, fs.ErrPermission
	}
	return secOpenRegular(root + filename)
}

func machineSecEnv() *secEnv { return nil }
