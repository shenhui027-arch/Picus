package skillclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"picus/internal/skilltool"
)

const (
	keepalivedMaxBytes   = 256 << 10
	keepalivedMaxFiles   = 20
	keepalivedConfig     = "/etc/keepalived/keepalived.conf"
	keepalivedClockTicks = 100 // USER_HZ on supported Linux architectures.
)

type keepalivedProcess struct {
	PID       int        `json:"pid"`
	PPID      int        `json:"ppid"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	Args      []string   `json:"cmdline"`
	cmdline   []string
	proc      string
	trusted   bool
}

func readKeepalived(ctx context.Context, request *skilltool.KeepalivedRequest, limit int, out io.Writer) error {
	processes, err := keepalivedProcesses(ctx)
	if err != nil {
		return err
	}
	switch request.Type {
	case "process":
		pids := keepalivedPIDFiles(processes)
		if len(processes) > limit {
			markTruncated(out)
			processes = processes[:limit]
		}
		return writeHTTPBodyValue(out, map[string]any{"processes": processes, "pid_files": pids})
	case "log":
		lines, _ := strconv.Atoi(request.Lines)
		rows, cut, err := keepalivedLogs(ctx, processes, min(lines, limit), request.Filter)
		if err != nil {
			return err
		}
		return writeHTTPTextRows(out, rows, limit, cut)
	case "config", "vip":
		config, err := readKeepalivedConfig(ctx, processes)
		if err != nil {
			return err
		}
		if request.Type == "vip" {
			return writeKeepalivedVIPs(out, config, limit)
		}
		return writeHTTPTextRows(out, maskKeepalivedConfig(config), limit, false)
	}
	return Errorf(KindConfig, "invalid Keepalived operation")
}

func probeKeepalived(ctx context.Context, t *Target, driver keepalivedDriver) (string, error) {
	processes, err := keepalivedProcesses(ctx)
	if err != nil {
		return "", err
	}
	if len(processes) == 0 {
		return "", Errorf(KindServer, "no Keepalived process found")
	}
	version, _ := driver.Version(ctx, t)
	return probeSummary(t, fmt.Sprintf("找到 %d 个 Keepalived 进程", len(processes)), "版本", version), nil
}

func keepalivedProcesses(ctx context.Context) ([]keepalivedProcess, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, Errorf(KindProtocol, "cannot list processes")
	}
	boot := keepalivedBootTime()
	processes := make([]keepalivedProcess, 0)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || !entry.IsDir() {
			continue
		}
		proc := filepath.Join("/proc", entry.Name())
		comm, err := os.ReadFile(filepath.Join(proc, "comm"))
		if err != nil || strings.TrimSpace(string(comm)) != "keepalived" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(proc, "stat"))
		if err != nil {
			continue
		}
		i := strings.LastIndex(string(data), ") ")
		if i < 0 {
			continue
		}
		fields := strings.Fields(string(data[i+2:]))
		if len(fields) < 20 {
			continue
		}
		ppid, _ := strconv.Atoi(fields[1])
		p := keepalivedProcess{PID: pid, PPID: ppid, proc: proc}
		if ticks, err := strconv.ParseInt(fields[19], 10, 64); err == nil && !boot.IsZero() {
			start := boot.Add(time.Duration(ticks/keepalivedClockTicks)*time.Second +
				time.Duration(ticks%keepalivedClockTicks)*(time.Second/keepalivedClockTicks))
			p.StartedAt = &start
		}
		if exe, err := trustedKeepalivedExecutable(proc); err == nil {
			exe.Close()
			p.trusted = true
		}
		if f, err := os.Open(filepath.Join(proc, "cmdline")); err == nil {
			args, err := io.ReadAll(io.LimitReader(f, (16<<10)+1))
			f.Close()
			if err == nil && len(args) <= 16<<10 && len(args) != 0 {
				cmdline := strings.Split(strings.TrimRight(string(args), "\x00"), "\x00")
				p.Args = maskKeepalivedArgs(cmdline)
				if p.trusted {
					p.cmdline = cmdline
				}
			}
		}
		processes = append(processes, p)
	}
	slices.SortFunc(processes, func(a, b keepalivedProcess) int { return a.PID - b.PID })
	return processes, nil
}

func keepalivedBootTime() time.Time {
	data, _ := os.ReadFile("/proc/stat")
	for line := range strings.SplitSeq(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			if seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
				return time.Unix(seconds, 0).UTC()
			}
		}
	}
	return time.Time{}
}

func maskKeepalivedArgs(args []string) []string {
	result := slices.Clone(args)
	hideNext := false
	for i, arg := range result {
		if hideNext {
			result[i] = "***"
			hideNext = false
			continue
		}
		flag, _, assigned := strings.Cut(arg, "=")
		if strings.HasPrefix(flag, "-") && sensitiveObservabilityKey(strings.TrimLeft(flag, "-")) {
			if assigned {
				result[i] = flag + "=***"
			} else {
				hideNext = true
			}
		} else {
			result[i] = maskDiagnosticText(arg)
		}
	}
	return result
}

func keepalivedArg(args []string, short, long string) string {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if arg == short || arg == long {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if value, ok := strings.CutPrefix(arg, long+"="); ok {
			return value
		}
		if value, ok := strings.CutPrefix(arg, short); ok && !strings.HasPrefix(value, "-") {
			return value
		}
	}
	return ""
}

func keepalivedProcessPath(p keepalivedProcess, path string) string {
	if filepath.IsAbs(path) {
		return p.proc + "/root" + path
	}
	return p.proc + "/cwd/" + path
}

func keepalivedPIDFiles(processes []keepalivedProcess) []map[string]any {
	candidates := []string{"/run/keepalived.pid", "/var/run/keepalived.pid", "/run/keepalived_vrrp.pid", "/run/keepalived_checkers.pid"}
	for _, p := range processes {
		if path := keepalivedArg(p.cmdline, "-p", "--pid"); path != "" {
			candidates = append(candidates, keepalivedProcessPath(p, path))
		}
	}
	files := make([]map[string]any, 0)
	for _, path := range candidates {
		f, err := openKeepalivedRegular(path)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, 65))
		f.Close()
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			continue
		}
		if len(data) > 64 || parseErr != nil || pid <= 0 {
			files = append(files, map[string]any{"path": maskDiagnosticText(path), "valid": false, "matches": false})
			continue
		}
		matches := slices.ContainsFunc(processes, func(process keepalivedProcess) bool { return process.PID == pid })
		files = append(files, map[string]any{"path": maskDiagnosticText(path), "pid": pid, "matches": matches})
	}
	return files
}

// Pin the inode without opening a pipe or device. The subsequent read reopens only a regular file.
func openKeepalivedPath(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openKeepalivedRegular(path string) (*os.File, error) {
	pinned, err := openKeepalivedPath(path)
	if err != nil {
		return nil, err
	}
	defer pinned.Close()
	info, err := pinned.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return os.Open("/proc/self/fd/" + strconv.FormatUint(uint64(pinned.Fd()), 10))
}

func trustedKeepalivedExecutable(proc string) (*os.File, error) {
	var process unix.Stat_t
	if err := unix.Stat(proc, &process); err != nil || process.Uid != 0 {
		return nil, errors.New("Keepalived process must be root-owned")
	}
	path := filepath.Join(proc, "exe")
	resolved, err := os.Readlink(path)
	if err != nil || !filepath.IsAbs(resolved) || filepath.Base(resolved) != "keepalived" {
		return nil, errors.New("unrecognized Keepalived executable")
	}
	file, err := openKeepalivedRegular(path)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil || stat.Uid != 0 || stat.Mode&0o022 != 0 {
		file.Close()
		return nil, errors.New("Keepalived executable must be root-owned and protected")
	}
	return file, nil
}

var keepalivedBanner = regexp.MustCompile("(?i)\\bkeepalived[ \\t]+v([0-9]+(?:\\.[0-9]+){1,2})(?:\\b|[-+])")
var keepalivedStartBanner = regexp.MustCompile("(?i)\\bstarting keepalived[ \\t]+v([0-9]+(?:\\.[0-9]+){1,2})(?:\\b|[-+])")

type keepalivedVersionOutput struct {
	data []byte
}

func (o *keepalivedVersionOutput) Write(p []byte) (int, error) {
	o.data = append(o.data, p[:min(len(p), (16<<10)-len(o.data))]...)
	return len(p), nil
}

func keepalivedVersion(ctx context.Context) (Detected, error) {
	processes, err := keepalivedProcesses(ctx)
	if err != nil {
		return Detected{}, nil
	}
	rows, _, _ := keepalivedLogs(ctx, processes, 200, "all")
	for i := len(rows) - 1; i >= 0; i-- {
		if match := keepalivedStartBanner.FindStringSubmatch(rows[i]); match != nil {
			return Detected{Raw: match[1]}, nil
		}
	}
	if ctx.Err() != nil {
		return Detected{}, nil
	}
	for _, p := range processes {
		file, err := trustedKeepalivedExecutable(p.proc)
		if err != nil {
			continue
		}
		versionCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		cmd := exec.CommandContext(versionCtx, "/proc/self/fd/3", "--version")
		cmd.Args[0] = "keepalived"
		cmd.Env = []string{}
		cmd.Dir = "/"
		cmd.ExtraFiles = []*os.File{file}
		cmd.WaitDelay = 100 * time.Millisecond
		var output keepalivedVersionOutput
		cmd.Stdout, cmd.Stderr = &output, &output
		_ = cmd.Run()
		timedOut := versionCtx.Err() != nil
		cancel()
		file.Close()
		if !timedOut {
			if match := keepalivedBanner.FindSubmatch(output.data); match != nil {
				return Detected{Raw: string(match[1])}, nil
			}
		}
		break
	}
	return Detected{}, nil
}
