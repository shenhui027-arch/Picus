//go:build !linux

package edge

import "errors"

func resolveTerminalHost(user, shell string, allowRoot bool) (TerminalConfig, error) {
	return TerminalConfig{}, errors.New("终端只支持 Linux 上的 Edge")
}

func startShell(cfg TerminalConfig, cols, rows int) (shellProcess, error) {
	return nil, errors.New("terminals are only supported on Linux")
}

// ClearInheritableCaps has nothing to do where there are no Linux capabilities.
func ClearInheritableCaps() error { return nil }
