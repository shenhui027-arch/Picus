package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

const (
	// actionPath is the only search path for an action's programs and the only PATH they see.
	actionPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	// maxActionOutput caps the output kept for one run.
	maxActionOutput = 64 << 10
	// actionWaitDelay is how long a killed command's pipes stay open for children that inherited them.
	actionWaitDelay = 2 * time.Second
	// exitNotFound and exitCannotRun are the codes a shell gives for these failures.
	exitNotFound  = 127
	exitCannotRun = 126
)

// RunAction answers action.run. The server is not trusted here: the action and its parameters are
// checked against this Edge's own catalog, and only the commands the catalog builds are run.
func RunAction(ctx context.Context, raw json.RawMessage) (any, error) {
	var p edgeproto.ActionRunParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	action, ok := actioncatalog.Lookup(p.Action)
	if !ok {
		return nil, errors.New("不支持的动作")
	}
	commands, err := actioncatalog.Commands(p.Action, p.Params)
	if err != nil {
		var pe *actioncatalog.ParamError
		if errors.As(err, &pe) {
			return nil, fmt.Errorf("参数 %s 不合法：%s", pe.Param, pe.Reason)
		}
		return nil, err
	}
	if !reflect.DeepEqual(commands, p.Commands) {
		// Never run something other than what was approved.
		return nil, errors.New("这台 Edge 的动作目录与平台不一致（版本不同），未执行")
	}
	return runCommands(ctx, commands, action.Timeout), nil
}

// runCommands runs the argv lists one after another, stopping at the first that fails, all within
// timeout.
func runCommands(ctx context.Context, commands [][]string, timeout time.Duration) edgeproto.ActionResult {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := &cappedBuffer{limit: maxActionOutput}
	var result edgeproto.ActionResult
	for _, argv := range commands {
		fmt.Fprintf(out, "$ %s\n", strings.Join(argv, " "))
		code, timedOut := runOne(ctx, argv, out)
		result.ExitCode, result.TimedOut = code, timedOut
		if code != 0 || timedOut {
			break
		}
	}
	result.Output, result.Truncated = out.result()
	result.DurationMS = time.Since(started).Milliseconds()
	return result
}

// runOne runs one argv without a shell and returns its exit code, or -1 when it was killed.
func runOne(ctx context.Context, argv []string, out *cappedBuffer) (int, bool) {
	program, err := lookProgram(argv[0])
	if err != nil {
		fmt.Fprintf(out, "找不到可执行文件 %s\n", argv[0])
		return exitNotFound, false
	}
	cmd := exec.CommandContext(ctx, program, argv[1:]...)
	cmd.Args[0] = argv[0]
	cmd.Env = []string{"PATH=" + actionPath, "LANG=C"}
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = actionWaitDelay
	err = cmd.Run()
	if ctx.Err() != nil {
		timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
		if timedOut {
			fmt.Fprintf(out, "超时，已终止\n")
		}
		return -1, timedOut
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, false
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), false
	default:
		fmt.Fprintf(out, "无法运行 %s：%v\n", argv[0], err)
		return exitCannotRun, false
	}
}

// lookProgram finds name in actionPath only, whatever the Edge's own PATH is.
func lookProgram(name string) (string, error) {
	if strings.ContainsRune(name, '/') {
		return "", exec.ErrNotFound
	}
	for _, dir := range filepath.SplitList(actionPath) {
		if found, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return found, nil
		}
	}
	return "", exec.ErrNotFound
}

// cappedBuffer keeps the first limit bytes written and drops the rest. Writes always succeed, so a
// command producing more output is not killed by a broken pipe.
type cappedBuffer struct {
	mu        sync.Mutex
	limit     int
	buf       []byte
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.limit - len(b.buf)
	if len(p) > room {
		b.buf = append(b.buf, p[:max(room, 0)]...)
		b.truncated = true
	} else {
		b.buf = append(b.buf, p...)
	}
	return len(p), nil
}

// result is the kept output as valid UTF-8; a character cut at the cap is dropped.
func (b *cappedBuffer) result() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.buf
	for i := 0; b.truncated && i < utf8.UTFMax-1 && len(kept) > 0; i++ {
		if r, size := utf8.DecodeLastRune(kept); r != utf8.RuneError || size != 1 {
			break
		}
		kept = kept[:len(kept)-1]
	}
	return strings.ToValidUTF8(string(kept), "�"), b.truncated
}
