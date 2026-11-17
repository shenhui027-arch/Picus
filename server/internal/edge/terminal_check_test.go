package edge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A machine whose sandbox cannot open a pty reports the terminal as unavailable, with why, on every
// report and in the state file the installer reads; once it can, both say so again.
func TestTerminalUnavailableWhenNoPty(t *testing.T) {
	old := probeTerminal
	defer func() { probeTerminal = old }()
	probeTerminal = func(TerminalConfig) error { return errors.New("open /dev/ptmx: permission denied") }
	cfg := TerminalConfig{Enabled: true, User: "ops", Shell: "/bin/sh"}
	if s := cfg.scope(); !s.Enabled || s.Unavailable != "打不开伪终端：open /dev/ptmx: permission denied" {
		t.Fatalf("scope %+v", s)
	}
	dir := t.TempDir()
	why, err := RecordTerminalCheck(dir, cfg)
	if err != nil || why == "" {
		t.Fatalf("check: %q %v", why, err)
	}
	read := func() map[string]string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, terminalCheckFile))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(); got["unavailable"] != why || got["checked_at"] == "" {
		t.Fatalf("file %v", got)
	}
	if st, err := os.Stat(filepath.Join(dir, terminalCheckFile)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", st, err)
	}
	probeTerminal = func(TerminalConfig) error { return nil }
	if s := cfg.scope(); s.Unavailable != "" {
		t.Fatalf("repaired: %+v", s)
	}
	if why, err := RecordTerminalCheck(dir, cfg); err != nil || why != "" || read()["unavailable"] != "" {
		t.Fatalf("repaired check: %q %v", why, err)
	}
	if _, err := RecordTerminalCheck(dir, TerminalConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, terminalCheckFile)); !os.IsNotExist(err) {
		t.Fatalf("terminal off leaves no check behind: %v", err)
	}
}
