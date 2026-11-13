//go:build !linux

package edge

import (
	"errors"
	"io"
)

const filesSupported = false

func startFileHelper(cfg TerminalConfig) (*helperProcess, error) {
	return nil, errors.New("file transfer is only supported on Linux")
}

// RunFileHelper is the hidden "picus-edge file-helper" command; it only exists on Linux.
func RunFileHelper(in io.Reader, out io.Writer) int { return 2 }
