package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/edgeproto"
	"picus/internal/skilltool"
)

// SkillToolConfig is the owner's switches for skill tools. Enabled defaults to true unless
// --no-skill-tools is set; the zero value refuses every call.
type SkillToolConfig struct {
	Enabled bool // on unless --no-skill-tools
	Scripts bool // --allow-skill-scripts
	// ConnectionsFile is the owner's connections file; "" for none.
	ConnectionsFile string
}

// skillToolRunner answers skilltool.run.
type skillToolRunner struct {
	cfg        SkillToolConfig
	containers ContainerConfig
	stateDir   string
	log        *slog.Logger
	slots      chan struct{}
}

var skillArgName = regexp.MustCompile("^[a-z][a-z0-9_]{0,31}$")

func (r *skillToolRunner) Run(ctx context.Context, raw json.RawMessage) (any, error) {
	var p *edgeproto.SkillToolRunParams
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&p) != nil || p == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid_request")
	}
	if runtime.GOOS != "linux" {
		return nil, reasonError{edgeproto.ReasonNotApplicable, "unsupported_platform"}
	}
	if !r.cfg.Enabled {
		return nil, reasonError{edgeproto.ReasonNotGranted, "skill_tools_disabled"}
	}
	if len(skilltool.Check(skilltool.Manifest{Version: skilltool.Version, Tools: []skilltool.Tool{p.Tool}})) != 0 {
		return nil, errors.New("invalid_request")
	}
	kind := p.Tool.Kind()
	if kind != skilltool.KindScript && skilltool.CheckReadOnly(p.Tool) != nil {
		return nil, errors.New("not_readonly")
	}
	if p.Tool.Hash([]byte(p.Script)) != p.Hash {
		return nil, errors.New("hash_mismatch")
	}
	if p.Container != "" && (p.Connection != "" || kind == skilltool.KindBuiltin) {
		return nil, errors.New("invalid_request")
	}
	if kind == skilltool.KindScript {
		if len(p.Script) == 0 || len(p.Script) > skilltool.MaxScriptBytes || strings.ContainsRune(p.Script, 0) {
			return nil, errors.New("invalid_request")
		}
		if p.Container != "" {
			return nil, reasonError{edgeproto.ReasonNotApplicable, "scripts_run_on_host_only"}
		}
		if !r.cfg.Scripts {
			return nil, reasonError{edgeproto.ReasonNotGranted, "skill_scripts_disabled"}
		}
	} else if p.Script != "" {
		return nil, errors.New("invalid_request")
	}
	if p.Container == "" && kind != skilltool.KindBuiltin && !skillCanIsolateTool() {
		return nil, reasonError{edgeproto.ReasonPermissionDenied, "cannot_switch_user"}
	}
	values, err := skilltool.CheckArgs(p.Tool, p.Args)
	if err != nil {
		var arg *skilltool.ArgError
		if errors.As(err, &arg) {
			if skillArgName.MatchString(arg.Param) {
				return nil, errors.New("invalid_args:" + arg.Param)
			}
			return nil, errors.New("invalid_args")
		}
		return nil, errors.New("invalid_request")
	}
	var conn *connection
	var address string
	if p.Container == "" {
		all, err := loadConnections(r.cfg.ConnectionsFile)
		if err != nil {
			return nil, skillConnectionsError(err)
		}
		conn, address, err = pickConnection(all, p.Tool.Component, p.Connection)
		if err != nil {
			return nil, err
		}
		switch p.Tool.Component {
		case skilltool.ComponentRedis, skilltool.ComponentMySQL, skilltool.ComponentPostgres, skilltool.ComponentZooKeeper:
			address, _, _ = strings.Cut(address, ",")
		}
	} else if p.Tool.Component == skilltool.ComponentKafka {
		// Kafka requires an explicit bootstrap address. Other container clients use their own defaults.
		address = defaultSkillAddresses[p.Tool.Component]
	}
	// A script runs alone: tools run as one user, and a script beside a client holding a connection's
	// credentials could read them from it.
	need := 1
	if kind == skilltool.KindScript {
		need = cap(r.slots)
	}
	for taken := 0; taken < need; taken++ {
		select {
		case r.slots <- struct{}{}:
			defer func() { <-r.slots }()
		default:
			return nil, errors.New("busy")
		}
	}

	seconds := p.Tool.TimeoutSeconds
	if seconds == 0 {
		seconds = skilltool.DefaultTimeout
	}
	timeout := time.Duration(min(seconds, skilltool.MaxTimeout)) * time.Second
	kb := p.Tool.MaxOutputKB
	if kb == 0 {
		kb = skilltool.DefaultOutputKB
	}
	out := &cappedBuffer{limit: min(kb<<10, edgeproto.SkillToolMaxOutput)}
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result := edgeproto.SkillToolResult{Address: address}
	if conn != nil {
		result.Connection = conn.Name
	}
	switch kind {
	case skilltool.KindBuiltin:
		args, renderErr := skilltool.RenderBuiltin(p.Tool.Builtin.Args, values, address)
		if renderErr != nil {
			return nil, errors.New("invalid_request")
		}
		if skilltool.CheckBuiltin(p.Tool.Component, p.Tool.Builtin.Name, args) != nil {
			return nil, errors.New("not_readonly")
		}
		if conn != nil {
			conn.password, err = skillPassword(conn)
			if err != nil {
				return nil, skillConnectionsError(err)
			}
		}
		result.ExitCode, result.TimedOut = runFourLetter(ctx, address, args["word"], out)
	default:
		result.Program, result.ExitCode, result.TimedOut, err = r.runProgram(ctx, p, values, conn, address, timeout, out)
		if err != nil {
			return nil, err
		}
	}
	if conn != nil && len(conn.password) >= 6 {
		redactSkillOutput(out, conn.password)
	}
	output, truncated := out.result()
	result.Output = strings.Map(func(ch rune) rune {
		if ch != '\n' && ch != '\t' && unicode.IsControl(ch) {
			return ' '
		}
		return ch
	}, output)
	result.Truncated = truncated
	result.DurationMS = time.Since(started).Milliseconds()
	const maxResultBytes = 512 << 10
	if data, _ := json.Marshal(result); len(data) > maxResultBytes {
		result.Truncated = true
		output = result.Output
		// Search for the longest prefix that fits after JSON escaping.
		low, high := 0, len(output)-1
		for low < high {
			mid := low + (high-low+1)/2
			end := mid
			for end > 0 && !utf8.RuneStart(output[end]) {
				end--
			}
			result.Output = output[:end]
			if data, _ := json.Marshal(result); len(data) <= maxResultBytes {
				low = mid
			} else {
				high = mid - 1
			}
		}
		for low > 0 && !utf8.RuneStart(output[low]) {
			low--
		}
		result.Output = output[:low]
	}
	log := r.log
	if log == nil {
		log = slog.Default()
	}
	log.Info("skill tool run", "skill", p.Skill, "tool", p.Tool.Name, "connection", result.Connection,
		"container", p.Container, "exit_code", result.ExitCode, "timed_out", result.TimedOut,
		"duration_ms", result.DurationMS)
	return result, nil
}

// scope reports the switches and connection locations without credentials.
func (r *skillToolRunner) scope() *edgeproto.SkillToolScope {
	scope := &edgeproto.SkillToolScope{Enabled: r.cfg.Enabled, Scripts: r.cfg.Enabled && r.cfg.Scripts}
	if !scope.Enabled || runtime.GOOS != "linux" {
		return scope
	}
	all, err := loadConnections(r.cfg.ConnectionsFile)
	if err != nil {
		scope.ConnectionsError = err.Error()
		return scope
	}
	for _, conn := range all {
		scope.Connections = append(scope.Connections, edgeproto.SkillConnection{Name: conn.Name, Component: conn.Component, Address: conn.Address})
	}
	return scope
}

func skillConnectionsError(err error) error {
	return reasonError{edgeproto.ReasonPermissionDenied, "connections_unreadable: " + err.Error()}
}

func (r *skillToolRunner) runProgram(ctx context.Context, p *edgeproto.SkillToolRunParams, values map[string]string, conn *connection, address string, timeout time.Duration, out *cappedBuffer) (program string, exit int, timedOut bool, err error) {
	isScript := p.Tool.Script != nil
	var programs, template []string
	if isScript {
		programs, template = []string{"sh"}, p.Tool.Script.Args
	} else {
		programs, template = p.Tool.Command.Programs, p.Tool.Command.Args
	}
	args, err := skilltool.Render(template, values, address)
	if err != nil {
		return "", -1, false, errors.New("invalid_request")
	}
	missing := reasonError{edgeproto.ReasonMissingDependency, "program_not_found: " + strings.Join(programs, ",")}
	if isScript {
		missing.msg = "interpreter_not_found: sh"
	} else if p.Tool.Component == skilltool.ComponentKafka {
		programs = skillProgramNames(programs)
	}

	if p.Container != "" {
		for _, name := range programs {
			if skilltool.CheckArgv(p.Tool.Component, name, args) != nil {
				return "", -1, false, errors.New("not_readonly")
			}
			argv := append([]string{name}, skilltool.FixedArgs(p.Tool.Component, name, int(timeout/time.Second))...)
			if strings.TrimSuffix(name, ".sh") == "psql" {
				argv = append(argv, "-c", "SET default_transaction_read_only = on; SET search_path = pg_catalog")
			}
			argv = append(argv, args...)
			exit, timedOut, err := execInContainer(ctx, r.containers, p.Container, argv, timeout, out)
			if !errors.Is(err, errSkillProgramNotFound) {
				return name, exit, timedOut, err
			}
		}
		return "", -1, false, missing
	}

	path, program, err := lookSkillProgram(programs)
	if errors.Is(err, exec.ErrNotFound) {
		return "", -1, false, missing
	}
	if err != nil {
		return "", -1, false, err
	}
	childUID, childGID := skillChildIDs()
	if !isScript && skilltool.CheckArgv(p.Tool.Component, program, args) != nil {
		return "", -1, false, errors.New("not_readonly")
	}

	injected, env, cleanup, err := connect(conn, p.Tool.Component, program, address, r.stateDir)
	if err != nil {
		return "", -1, false, skillConnectionsError(err)
	}
	defer cleanup()
	for i, entry := range env {
		if strings.HasPrefix(entry, "PGOPTIONS=") {
			env[i] = skillPGOptions(int(timeout / time.Second))
			break
		}
	}
	var argv []string
	if isScript {
		argv = append([]string{"-s", "--"}, args...)
	} else {
		if len(injected) > 0 && strings.HasPrefix(injected[0], "--defaults-extra-file=") {
			argv = append(argv, injected[0])
			injected = injected[1:]
		}
		argv = append(argv, skilltool.FixedArgs(p.Tool.Component, program, int(timeout/time.Second))...)
		argv = append(argv, injected...)
		argv = append(argv, args...)
	}
	var files []*os.File
	if conn != nil {
		files = conn.clientFiles
	}
	exit, timedOut = runHostSkillTool(ctx, path, program, argv, env, p.Script, timeout, childUID, childGID, files, out)
	return program, exit, timedOut, nil
}

func skillProgramNames(programs []string) []string {
	names := make([]string, 0, len(programs)*2)
	seen := make(map[string]bool, len(programs)*2)
	for _, program := range programs {
		base := strings.TrimSuffix(program, ".sh")
		other := base
		if base == program {
			other += ".sh"
		}
		for _, name := range []string{program, other} {
			if !seen[name] {
				names = append(names, name)
				seen[name] = true
			}
		}
	}
	return names
}

func lookSkillProgram(names []string) (path, program string, err error) {
	dirs := filepath.SplitList(actionPath)
	var extra []string
	for _, pattern := range []string{"/opt/*/bin", "/usr/local/*/bin", "/opt/bitnami/*/bin"} {
		found, _ := filepath.Glob(pattern)
		extra = append(extra, found...)
	}
	sort.Strings(extra)
	dirs = append(dirs, extra...)
	var untrusted string
	for _, name := range names {
		for _, dir := range dirs {
			found, err := exec.LookPath(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			target, err := filepath.EvalSymlinks(found)
			if err == nil {
				info, err := os.Lstat(target)
				parent, parentErr := os.Stat(dir)
				if err == nil && info.Mode().IsRegular() && skillFileUID(info) == 0 &&
					info.Mode().Perm()&0o022 == 0 && parentErr == nil && skillFileUID(parent) == 0 &&
					parent.Mode().Perm()&0o022 == 0 && protectedSkillDirs(target, 0) == nil && protectedSkillDirs(found, 0) == nil {
					// The entry, not its target: a wrapper such as Debian's pg_wrapper picks the program by the
					// name it was started as. Both were checked just now.
					return found, name, nil
				}
			}
			if untrusted == "" {
				untrusted = name
			}
		}
	}
	if untrusted != "" {
		return "", "", reasonError{edgeproto.ReasonMissingDependency, "program_not_trusted: " + untrusted}
	}
	return "", "", exec.ErrNotFound
}

func runHostSkillTool(ctx context.Context, program, name string, args, env []string, script string, timeout time.Duration, uid, gid int, files []*os.File, out *cappedBuffer) (int, bool) {
	self, err := os.Executable()
	if err != nil {
		io.WriteString(out, "cannot locate the skill tool helper")
		return exitCannotRun, false
	}
	argv := append([]string{ToolExecCommand, "--", program, name}, args...)
	cmd := exec.CommandContext(ctx, self, argv...)
	cmd.Env = append([]string{"PATH=" + actionPath, "LANG=C", "HOME=/nonexistent",
		toolCPUEnv + "=" + strconv.Itoa(int(timeout/time.Second)+5), toolNProcEnv + "=64"}, env...)
	cmd.Dir = "/"
	cmd.ExtraFiles = files
	if script != "" {
		cmd.Stdin = strings.NewReader(script)
	}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = actionWaitDelay
	killGroupOnCancel(cmd)
	setSkillHostUser(cmd, uid, gid)
	err = cmd.Run()
	if ctx.Err() != nil {
		return -1, errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, false
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), false
	default:
		io.WriteString(out, "cannot run the skill tool helper")
		return exitCannotRun, false
	}
}

func runFourLetter(ctx context.Context, address, word string, out *cappedBuffer) (int, bool) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) {
			err = op.Err
		}
		var dns *net.DNSError
		if errors.As(err, &dns) {
			io.WriteString(out, "dial failed: "+dns.Err)
		} else {
			io.WriteString(out, "dial failed: "+err.Error())
		}
		return 1, errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	if _, err = io.WriteString(conn, word); err == nil {
		var n int64
		n, err = io.Copy(out, io.LimitReader(conn, int64(out.limit)))
		if n == int64(out.limit) {
			out.truncated = true
		}
	}
	if ctx.Err() != nil {
		return -1, errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	if err != nil {
		return 1, false
	}
	return 0, false
}

func redactSkillOutput(out *cappedBuffer, password string) {
	kept := bytes.ReplaceAll(out.buf, []byte(password), []byte("***"))
	if out.truncated {
		// A credential split by the byte cap must not leave its prefix in the result.
		for n := min(len(password)-1, len(kept)); n > 0; n-- {
			if bytes.HasSuffix(kept, []byte(password[:n])) {
				kept = append(kept[:len(kept)-n], "***"...)
				break
			}
		}
	}
	out.buf = out.buf[:0]
	out.Write(kept)
}
