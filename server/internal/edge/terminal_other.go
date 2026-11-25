//go:build !linux

package edge

import "errors"

func resolveTerminalHost(user, shell string, allowRoot bool) (TerminalConfig, error) {
	return TerminalConfig{}, errors.New("终端只支持 Linux 上的 Edge")
}

func startShell(cfg TerminalConfig, cols, rows int) (shellProcess, error) {
	return nil, errors.New("terminals are only supported on Linux")
}

func startShellCapture(cfg TerminalConfig, cols, rows int, _ string) (shellProcess, string, error) {
	p, err := startShell(cfg, cols, rows)
	return p, "", err
}

func probePty(cfg TerminalConfig) error { return nil }

func shellLang(string) string { return "" }

func hostThreadCaps() (CapInfo, error) { return CapInfo{}, nil }

// ClearInheritableCaps has nothing to do where there are no Linux capabilities.
func ClearInheritableCaps() error { return nil }

// SetNoNewPrivs has nothing to do where there is no Linux no_new_privs flag.
func SetNoNewPrivs() error { return nil }

// RunAs is for systemd on Linux only.
func RunAs(string, bool) error { return errors.New("--run-as 只支持 Linux") }
