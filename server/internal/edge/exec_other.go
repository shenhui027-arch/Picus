//go:build !linux

package edge

import "os/exec"

func killGroupOnCancel(cmd *exec.Cmd) {}
