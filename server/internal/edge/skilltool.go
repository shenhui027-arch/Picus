package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

	"golang.org/x/sync/semaphore"

	"picus/internal/edgeproto"
	"picus/internal/skillclient"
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
	slots      *semaphore.Weighted
	versions   skillVersionCache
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
	if len(skilltool.Check(skilltool.Manifest{Version: skilltool.ManifestVersion, Tools: []skilltool.Tool{p.Tool}})) != 0 {
		return nil, errors.New("invalid_request")
	}
	kind := p.Tool.Kind()
	if kind == skilltool.KindCommand || kind == skilltool.KindBuiltin {
		if refusal := skilltool.CheckReadOnly(p.Tool); refusal != nil {
			return nil, skillRequestRefusal(refusal)
		}
	}
	if p.Tool.Hash([]byte(p.Script)) != p.Hash {
		return nil, errors.New("hash_mismatch")
	}
	if p.Container != "" && (p.Connection != "" || kind != skilltool.KindCommand && kind != skilltool.KindScript) {
		return nil, errors.New("invalid_request")
	}
	if kind == skilltool.KindScript {
		if len(p.Script) == 0 || len(p.Script) > skilltool.MaxScriptBytes || strings.ContainsRune(p.Script, 0) {
			return nil, errors.New("invalid_request")
		}
		if p.Container != "" {
			return nil, reasonError{edgeproto.ReasonNotApplicable, "scripts_run_on_host_only"}
		}
		if !r.cfg.Scripts && !isBuiltinSkillScript(p) {
			return nil, reasonError{edgeproto.ReasonNotGranted, "skill_scripts_disabled"}
		}
	} else if p.Script != "" {
		return nil, errors.New("invalid_request")
	}
	if kind == skilltool.KindScript && !skillCanIsolateTool() {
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
	native := p.Container == "" && kind != skilltool.KindScript
	info, registered := skilltool.LookupComponent(p.Tool.Component)
	var conn *connection
	var all []connection
	var address string
	if native && info.Local {
		conn, address, err = pickConnection(nil, p.Tool.Component, p.Connection)
		if err != nil {
			return nil, err
		}
	} else if p.Container == "" {
		all, err = loadConnections(r.cfg.ConnectionsFile)
		if err != nil {
			return nil, skillConnectionsError(err)
		}
		conn, address, err = pickConnection(all, p.Tool.Component, p.Connection)
		if err != nil {
			return nil, err
		}
		if native && registered && info.Protocol != skilltool.ProtocolKafka {
			address, _, _ = strings.Cut(address, ",")
		} else if !native {
			switch p.Tool.Component {
			case skilltool.ComponentRedis, skilltool.ComponentMySQL, skilltool.ComponentPostgres, skilltool.ComponentZooKeeper:
				address, _, _ = strings.Cut(address, ",")
			}
		}
	} else if p.Tool.Component == skilltool.ComponentKafka {
		// Kafka requires an explicit bootstrap address. Other container clients use their own defaults.
		address = info.DefaultAddress
	}
	// The two Edge-wide slots also bound every individual connection to two calls.
	// A script takes all slots so it never shares an execution window with another skill tool.
	need := int64(1)
	if kind == skilltool.KindScript {
		need = edgeproto.SkillToolMaxConcurrent
	}
	waitCtx, stopWaiting := context.WithTimeout(ctx, 5*time.Second)
	err = r.slots.Acquire(waitCtx, need)
	stopWaiting()
	if err != nil {
		return nil, errors.New("queue_timeout")
	}
	defer r.slots.Release(need)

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
	if native {
		if err := r.runNative(ctx, p.Tool, values, conn, all, timeout, out, &result); err != nil {
			return nil, err
		}
	} else {
		result.Program, result.ExitCode, result.TimedOut, err = r.runProgram(ctx, p, values, conn, address, timeout, out)
		if err != nil {
			return nil, err
		}
		if conn != nil && len(conn.password) >= 6 {
			redactSkillOutput(out, conn.password)
		}
	}
	output, _ := out.result()
	masked := skillclient.MaskConnectionStrings(output)
	if masked != output {
		out.buf = out.buf[:0]
		_, _ = io.WriteString(out, masked)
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
		"duration_ms", result.DurationMS, "native", native)
	return result, nil
}

// scope reports the switches and connection locations without credentials.
func (r *skillToolRunner) scope() *edgeproto.SkillToolScope {
	scope := &edgeproto.SkillToolScope{Enabled: r.cfg.Enabled, Scripts: r.cfg.Enabled && r.cfg.Scripts}
	if !scope.Enabled || runtime.GOOS != "linux" {
		return scope
	}
	if len(builtinSkillScripts) != 0 && skillCanIsolateTool() {
		scope.BuiltinScriptHashes = make(map[string][]string)
		for _, script := range builtinSkillScripts {
			scope.BuiltinScriptHashes[script.skill] = append(scope.BuiltinScriptHashes[script.skill], script.toolHash)
		}
	}
	all, err := loadConnections(r.cfg.ConnectionsFile)
	if err != nil {
		scope.ConnectionsError = err.Error()
	}
	for _, conn := range all {
		key := conn.versionKey()
		cached, _ := r.versions.get(key, time.Now())
		scope.Connections = append(scope.Connections, edgeproto.SkillConnection{
			Name: conn.Name, Component: conn.Component, Address: conn.Address, Version: cached.Raw, Traits: cached.Traits,
		})
	}
	for _, component := range skilltool.Components {
		info, _ := skilltool.LookupComponent(component)
		if !info.Local {
			continue
		}
		key := newSkillVersionKey(component, "", info.DefaultAddress)
		cached, _ := r.versions.get(key, time.Now())
		scope.LocalComponents = append(scope.LocalComponents, edgeproto.SkillConnection{
			Component: component, Address: info.DefaultAddress, Version: cached.Raw, Traits: cached.Traits,
		})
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
	env, cleanup, err := connect(conn, p.Tool.Component, address, r.stateDir)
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
	argv := append([]string{"-s", "--"}, args...)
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

func skillRequestRefusal(v *skilltool.Violation) error {
	rule := v.Rule
	if rule == "" {
		rule = v.Field
	}
	return fmt.Errorf("not_readonly: %s: %s", rule, v.Reason)
}

func nativeSkillCall(tool skilltool.Tool, values map[string]string, address string) (skillclient.Call, error) {
	var call skillclient.Call
	var err error
	switch tool.Kind() {
	case skilltool.KindCommand:
		program := tool.Command.Programs[0]
		args, renderErr := skilltool.Render(tool.Command.Args, values, address)
		if renderErr != nil {
			return call, errors.New("invalid_request")
		}
		if v := skilltool.CheckArgv(tool.Component, program, args); v != nil {
			return call, skillRequestRefusal(v)
		}
		call, err = skillclient.CommandCall(tool.Component, program, args)
	case skilltool.KindBuiltin:
		name := tool.Builtin.Name
		args, renderErr := skilltool.RenderBuiltin(tool.Builtin.Args, values, address)
		if renderErr != nil {
			return call, errors.New("invalid_request")
		}
		if v := skilltool.CheckBuiltin(tool.Component, name, args); v != nil {
			return call, skillRequestRefusal(v)
		}
		call, err = skillclient.BuiltinCall(tool.Component, name, args)
	case skilltool.KindDiagnostic:
		info, _ := skilltool.LookupComponent(tool.Component)
		if tool.Diagnostic.Protocol != info.Protocol {
			return call, errors.New("not_readonly: request.protocol: 诊断工具的协议与组件不符")
		}
		call.Request, err = skilltool.DiagnosticRequest(info.Protocol, values)
	default:
		return call, errors.New("invalid_request")
	}
	if err == nil {
		if v := skilltool.CheckRequest(tool.Component, call.Request); v != nil {
			return call, skillRequestRefusal(v)
		}
	}
	var refusal *skilltool.Violation
	if errors.As(err, &refusal) {
		err = skillRequestRefusal(refusal)
	}
	return call, err
}

func (r *skillToolRunner) runNative(ctx context.Context, tool skilltool.Tool, values map[string]string, conn *connection, all []connection, timeout time.Duration, out *cappedBuffer, result *edgeproto.SkillToolResult) error {
	var call skillclient.Call
	if tool.Op == nil {
		var err error
		call, err = nativeSkillCall(tool, values, result.Address)
		if err != nil {
			return err
		}
	}
	target, err := r.nativeTarget(conn, tool.Component, result.Address, timeout)
	if err != nil {
		return err
	}
	driver, _, ok := skillclient.DriverFor(tool.Component)
	if !ok {
		return errors.New("invalid_request")
	}
	if tool.Command != nil {
		result.Program = strings.TrimSuffix(tool.Command.Programs[0], ".sh") + " (native)"
	}
	result.Component = tool.Component
	key := newSkillVersionKey(tool.Component, result.Connection, result.Address)
	if conn != nil {
		key = conn.versionKey()
	}
	detected := r.versions.version(ctx, key, func(ctx context.Context) (skillclient.Detected, error) {
		var version skillclient.Detected
		err := r.callNative(target, func() error {
			// redis-cli --tls supplies the default TLS mode even when the connection omits it.
			probeTarget := target
			if call.RedisTLS && target.TLS == "" {
				copy := *target
				copy.TLS = "verify"
				probeTarget = &copy
			}
			var err error
			version, err = driver.Version(ctx, probeTarget)
			return err
		})
		version.Raw = target.Sanitize(version.Raw)
		return version, err
	})
	result.Version, result.Traits = detected.Raw, detected.Traits

	execute := func(call skillclient.Call, output *cappedBuffer) error {
		err := r.callNative(target, func() error {
			return driver.Run(ctx, target, call, nativeSkillOutput{output})
		})
		var clientErr *skillclient.Error
		if errors.As(err, &clientErr) && clientErr.Kind == skillclient.KindWrongRole {
			role := skilltool.RocketMQRole(call.Request.RocketMQ.Code)
			var matches, unknown []string
			now := time.Now()
			for _, candidate := range all {
				if candidate.Component != tool.Component || candidate.Name == result.Connection {
					continue
				}
				cached, _ := r.versions.get(candidate.versionKey(), now)
				switch cached.Traits["role"] {
				case role:
					matches = append(matches, candidate.Name)
				case "":
					unknown = append(unknown, candidate.Name)
				}
			}
			available := strings.Join(matches, "、")
			if available == "" {
				available = "无已确认节点"
			}
			message := clientErr.Msg + "。可用 " + role + " 连接：" + available
			if len(unknown) > 0 {
				message += "。已登记、角色待确认的连接：" + strings.Join(unknown, "、")
			}
			return &skillclient.Error{Kind: clientErr.Kind, Msg: message}
		}
		return err
	}
	run := func(call skillclient.Call) error {
		attempt := &cappedBuffer{limit: out.limit}
		if tool.Diagnostic == nil {
			call.MaxRows = tool.MaxRows
		}
		err := execute(call, attempt)
		out.truncated = attempt.truncated
		if err == nil {
			out.buf = attempt.buf
		}
		return err
	}
	var runErr error
	if tool.Op != nil {
		probe := func(call skillclient.Call) (string, error) {
			check := &cappedBuffer{limit: out.limit}
			err := execute(call, check)
			if err == nil && check.truncated {
				err = skillclient.Errorf(skillclient.KindProtocol, "precheck output was truncated")
			}
			return string(check.buf), err
		}
		result.Variant, result.Attempts, result.Unavailable, runErr = skillclient.RunOperation(tool.Component, detected, tool.Op, values, run, probe)
		if result.Unavailable != "" {
			result.Unavailable = target.Sanitize(result.Unavailable)
			out.buf, out.truncated = nil, false
			_, _ = io.WriteString(out, "unavailable: "+result.Unavailable)
		}
	} else {
		call.Traits = detected.Traits
		runErr = run(call)
	}
	var refusal *skilltool.Violation
	if errors.As(runErr, &refusal) {
		return skillRequestRefusal(refusal)
	}
	if ctx.Err() != nil {
		result.ExitCode, result.TimedOut = -1, errors.Is(ctx.Err(), context.DeadlineExceeded)
		result.Unavailable = ""
		out.buf, out.truncated = nil, false
		runErr = skillclient.Errorf(skillclient.KindTimeout, "%s", ctx.Err())
	}
	if runErr != nil {
		if result.ExitCode == 0 {
			result.ExitCode = 1
		}
		var clientErr *skillclient.Error
		if !errors.As(runErr, &clientErr) {
			clientErr = skillclient.Errorf(skillclient.KindProtocol, "native client failed")
		}
		if clientErr.Kind == skillclient.KindTimeout {
			result.ExitCode, result.TimedOut = -1, true
		}
		_, _ = io.WriteString(out, string(clientErr.Kind)+": "+target.Redact(clientErr.Msg))
	}
	if result.Version == "" {
		result.Version = target.Sanitize(target.ResponseVersion())
	}
	secrets := target.Secrets()
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		redactSkillOutput(out, secret)
	}
	return nil
}

// nativeTarget takes addresses and credentials only from local connection configuration.
func (r *skillToolRunner) nativeTarget(conn *connection, component, address string, timeout time.Duration) (*skillclient.Target, error) {
	info, ok := skilltool.LookupComponent(component)
	if !ok {
		return nil, errors.New("invalid_request")
	}
	if info.Local && conn != nil {
		return nil, errors.New("invalid_request")
	}
	if conn == nil && !info.Local && info.DefaultAddress == "" {
		return nil, errors.New("connection_required")
	}
	read := func(path string) ([]byte, error) {
		f, err := protectedSkillFile(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, skillConnMaxBytes+1))
		if err != nil {
			return nil, errors.New("cannot read client file")
		}
		if len(data) > skillConnMaxBytes {
			return nil, errors.New("client file exceeds 64 KiB")
		}
		return data, nil
	}
	if conn != nil {
		address = conn.Address
	} else {
		address = info.DefaultAddress
	}
	endpoints := strings.Split(address, ",")
	if info.Protocol != skilltool.ProtocolKafka {
		endpoints = endpoints[:1]
	}
	t := &skillclient.Target{Component: component, Info: info, Endpoints: endpoints, ReadFile: read,
		Timeout: timeout, Dialer: skillclient.NewDialer(endpoints, 5*time.Second, 32<<20)}
	if conn != nil {
		t.Username, t.Database, t.TLS = conn.Username, conn.Database, conn.TLS
		t.StatusPath, t.StatsURI, t.ContextPath = conn.StatusPath, conn.StatsURI, conn.ContextPath
		password, err := skillPassword(conn)
		if err != nil {
			return nil, skillConnectionsError(err)
		}
		t.Password = password
		if conn.CAFile != "" {
			t.CA, err = read(conn.CAFile)
			if err != nil {
				return nil, skillConnectionsError(err)
			}
		}
		if conn.ClientConfig != "" {
			t.ClientConfig, err = read(conn.ClientConfig)
			if err != nil {
				return nil, skillConnectionsError(err)
			}
		}
	}
	return t, nil
}

func (r *skillToolRunner) callNative(t *skillclient.Target, call func() error) (err error) {
	defer func() {
		if value := recover(); value != nil {
			log := r.log
			if log == nil {
				log = slog.Default()
			}
			log.Error("skill tool client panic", "protocol", t.Info.Protocol, "panic", t.Sanitize(fmt.Sprint(value)))
			err = skillclient.Errorf(skillclient.KindProtocol, "internal error in the %s client", t.Info.Protocol)
		}
	}()
	return call()
}

type nativeSkillOutput struct{ out *cappedBuffer }

func (w nativeSkillOutput) MarkTruncated() { w.out.truncated = true }

func (w nativeSkillOutput) Remaining() int { return w.out.limit - len(w.out.buf) }

func (w nativeSkillOutput) Write(p []byte) (int, error) {
	room := w.Remaining()
	_, _ = w.out.Write(p)
	if len(p) > room {
		return room, skillclient.ErrOutputFull
	}
	return len(p), nil
}
