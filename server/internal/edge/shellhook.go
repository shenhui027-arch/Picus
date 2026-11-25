package edge

import (
	_ "embed"
	"os"
	"os/exec"
)

//go:embed shellhook.bash
var shellHook string

// useShellHook passes an unlinked file containing only the static rcfile. It must be readable
// by the approved login UID after the credential switch, including on older Linux kernels.
func useShellHook(cmd *exec.Cmd, nonce string) *os.File {
	hook, err := os.CreateTemp("", "picus-bashrc-")
	if err != nil {
		return nil
	}
	if err := os.Remove(hook.Name()); err != nil {
		hook.Close()
		return nil
	}
	if _, err := hook.WriteString(shellHook); err != nil {
		hook.Close()
		return nil
	}
	if err := hook.Chmod(0o444); err != nil {
		hook.Close()
		return nil
	}
	cmd.ExtraFiles = []*os.File{hook}
	cmd.Args = []string{cmd.Path, "--rcfile", "/proc/self/fd/3", "-i"}
	cmd.Env = append(cmd.Env, "PICUS_CAPTURE_NONCE="+nonce)
	return hook
}
