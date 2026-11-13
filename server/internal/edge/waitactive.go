package edge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func (e *Executor) waitActive(ctx context.Context, args map[string]string, out io.Writer) int {
	unit := args["unit"]
	seconds, err := strconv.Atoi(args["timeout_seconds"])
	if err != nil || seconds <= 0 {
		seconds = 30
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	readState := e.unitState
	if readState == nil {
		readState = readUnitState
	}
	interval := e.pollEvery
	if interval <= 0 {
		interval = time.Second
	}
	state := ""
	for {
		if ctx.Err() != nil {
			return -1
		}
		if waitCtx.Err() != nil && state != "" {
			fmt.Fprintf(out, "%s is still %s after %ds\n", unit, state, seconds)
			return 1
		}
		next, err := readState(waitCtx, unit)
		if ctx.Err() != nil {
			return -1
		}
		if waitCtx.Err() != nil && state != "" {
			fmt.Fprintf(out, "%s is still %s after %ds\n", unit, state, seconds)
			return 1
		}
		if err != nil {
			fmt.Fprintf(out, "cannot read the state of %s: %v\n", unit, err)
			return 1
		}
		state = next
		switch state {
		case "active":
			fmt.Fprintf(out, "%s is active\n", unit)
			return 0
		case "activating", "deactivating", "reloading":
			// These states can settle without another restart.
		default:
			fmt.Fprintf(out, "%s is %s\n", unit, state)
			return 1
		}
		timer := time.NewTimer(interval)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return -1
			}
			fmt.Fprintf(out, "%s is still %s after %ds\n", unit, state, seconds)
			return 1
		case <-timer.C:
		}
	}
}

// readUnitState accepts a nonzero is-active exit status when stdout still supplies a state.
func readUnitState(ctx context.Context, unit string) (string, error) {
	program, err := lookProgram("systemctl")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "is-active", "--", unit)
	cmd.Env = []string{"PATH=" + actionPath, "LANG=C"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	killGroupOnCancel(cmd)
	stdout, err := cmd.Output()
	state := strings.TrimSpace(string(stdout))
	if state != "" {
		return state, nil
	}
	if err == nil {
		err = errors.New("no output")
	}
	return "", err
}
