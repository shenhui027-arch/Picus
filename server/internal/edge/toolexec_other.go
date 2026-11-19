//go:build !linux

package edge

import (
	"errors"
	"os"
	"os/exec"
)

// ToolExecCommand is the hidden "picus-edge tool-exec" command.
const ToolExecCommand = "tool-exec"

const (
	toolCPUEnv   = "PICUS_TOOL_CPU_SECONDS"
	toolNProcEnv = "PICUS_TOOL_NPROC"
)

// RunToolExec is unsupported outside Linux.
func RunToolExec([]string) int { return exitCannotRun }

func skillChildIDs() (int, int) { return -1, -1 }

func skillCanIsolateTool() bool { return false }

func skillOwnContainer(string) bool { return false }

func setSkillHostUser(*exec.Cmd, int, int) {}

func skillFileUID(os.FileInfo) int { return -1 }

func openSkillFile(string) (*os.File, error) { return nil, errors.New("unsupported_platform") }
