package skills

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/semaphore"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/redact"
	"picus/internal/skilltool"
)

// Hosts is the part of package devices that running a tool needs.
type Hosts interface {
	FindToolHost(ctx context.Context, name string, target devices.ToolHostTarget) (devices.ToolHost, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

type toolHostQueue struct {
	slot *semaphore.Weighted
	refs int
}

// waitToolHost queues by device ID so aliases and different investigations share a slot.
func (m *Module) waitToolHost(ctx context.Context, id int64) (func(), error) {
	m.hostMu.Lock()
	if m.hostQueues == nil {
		m.hostQueues = make(map[int64]*toolHostQueue)
	}
	q := m.hostQueues[id]
	if q == nil {
		q = &toolHostQueue{slot: semaphore.NewWeighted(1)}
		m.hostQueues[id] = q
	}
	q.refs++
	m.hostMu.Unlock()
	forget := func() {
		m.hostMu.Lock()
		defer m.hostMu.Unlock()
		q.refs--
		if q.refs == 0 {
			delete(m.hostQueues, id)
		}
	}
	if err := q.slot.Acquire(ctx, 1); err != nil {
		forget()
		return nil, err
	}
	return func() { q.slot.Release(1); forget() }, nil
}

type runUse struct {
	skills       map[string]bool
	diagFailures map[string]int
	diagPending  map[string]chan struct{}
	calls        int
	touched      time.Time
}

func (m *Module) rememberLoaded(ctx context.Context, name string) {
	id, ok := agent.RunID(ctx)
	if !ok {
		return
	}
	m.runMu.Lock()
	defer m.runMu.Unlock()
	if m.loaded == nil {
		m.loaded = make(map[int64]*runUse)
	}
	use := m.loaded[id]
	if use == nil {
		use = &runUse{skills: make(map[string]bool)}
		m.loaded[id] = use
	}
	use.skills[name] = true
	use.touched = time.Now()
	if len(m.loaded) > 2000 {
		ids := slices.Collect(maps.Keys(m.loaded))
		slices.SortFunc(ids, func(a, b int64) int {
			return m.loaded[a].touched.Compare(m.loaded[b].touched)
		})
		for _, id := range ids[:len(ids)/2] {
			delete(m.loaded, id)
		}
	}
}

const runSkillToolSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["skill", "tool", "host"],
  "properties": {
    "skill": {"type": "string", "description": "技能名，照 load_skill 时的写法。"},
    "tool": {"type": "string", "description": "工具名，取自该技能返回里的「自带工具」。"},
    "host": {"type": "string", "description": "组件所在的设备名、主机名，或 device:<id>（如 device:42）。同名时可用候选设备的 ID 重试。"},
    "args": {"type": "object", "description": "工具的参数，按名字给值。"},
    "container": {"type": "string", "description": "组件跑在容器里时的容器名（Pod 里写 Pod名/容器名）；跑在主机上时省略。"},
    "connection": {"type": "string", "description": "主机上登记的连接名；只有一个或没有时省略。"}
  }
}`

// runSkillToolDefinition is run_skill_tool as the model sees it; run carries a call out.
func runSkillToolDefinition(resident []string, run func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	return agent.Tool{
		Name:        "run_skill_tool",
		Category:    "技能",
		Tags:        []string{"组件诊断", "只读查询", "skill", "diagnostics"},
		Source:      "skill",
		MinRole:     "viewer",
		ReadOnly:    true,
		TurnState:   agent.TurnStateNeeds,
		Resident:    resident,
		Brief:       "调用已加载技能自带的只读工具，在目标主机上查询组件的实时状态。",
		Description: "调用技能自带的只读工具：由目标主机上的 Edge 执行只读查询、命令或脚本，返回输出。用来查指标和日志给不了的信息（例如消费组明细、当前会话、复制状态）。何时用：先用 load_skill 加载技能，它的返回里列出了自带工具和参数；指标能回答的问题先查指标。参数：skill 是技能名，tool 是工具名，host 是设备名、主机名或 device:<id>，args 是工具的参数；组件跑在容器里时用 container 指定容器名；同类组件有多个连接时用 connection 指定连接名。地址和凭据由主机上的配置提供，不要在参数里给。",
		Schema:      json.RawMessage(runSkillToolSchema),
		Digest:      digestSkillToolResult,
		Run:         run,
	}
}

func (m *Module) skillToolRunner(resident []string) agent.Tool {
	return runSkillToolDefinition(resident, m.runSkillTool)
}

func skillToolError(format string, args ...any) *agent.UserError {
	message, _ := redact.String(fmt.Sprintf(format, args...))
	return &agent.UserError{Message: message}
}

func (m *Module) toolForRun(ctx context.Context, skill, tool string, builtinScript bool) (string, declaredTool, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	c := m.snapshot()
	states, err := m.states(ctx)
	if err != nil {
		return "", declaredTool{}, skillToolError("无法读取技能的启用状态。")
	}
	folded := foldName(skill)
	e, found := findSkill(c, folded)
	name := e.Meta.Name
	if !found || !stateOf(states, name).Enabled {
		return "", declaredTool{}, notAvailable(c, states, strings.TrimSpace(skill), folded, found)
	}
	tools := append(slices.Clone(e.Tools), catalogTools(e, !m.diagnosticDisabled)...)
	i := slices.IndexFunc(tools, func(t declaredTool) bool { return t.nameForCall() == tool })
	if i < 0 {
		if len(tools) == 0 {
			return "", declaredTool{}, skillToolError("技能「%s」没有名为「%s」的工具。这个技能没有自带工具。", name, tool)
		}
		names := make([]string, 0, len(tools))
		for _, t := range tools {
			names = append(names, t.nameForCall())
		}
		return "", declaredTool{}, skillToolError("技能「%s」没有名为「%s」的工具。它的工具有：%s。", name, tool, strings.Join(names, "、"))
	}
	t := tools[i]
	t.builtin = e.source == SourceBuiltin
	if builtinScript && (!t.builtin || t.Script == nil) {
		return "", declaredTool{}, skillToolError("技能「%s」的内置脚本「%s」不可用。", name, tool)
	}

	var use *runUse
	if id, ok := agent.RunID(ctx); ok && !builtinScript {
		m.runMu.Lock()
		use = m.loaded[id]
		loaded := use != nil && use.skills[name]
		if loaded {
			use.touched = time.Now()
		}
		m.runMu.Unlock()
		if !loaded {
			return "", declaredTool{}, skillToolError("先用 load_skill 加载技能「%s」，再调用它的工具。", name)
		}
	}

	if i < len(e.Tools) {
		toolStates, err := m.toolStates(ctx)
		if err != nil {
			return "", declaredTool{}, skillToolError("无法读取技能工具的启用状态。")
		}
		s, recorded := toolStates[e.source+"/"+name+"/"+tool]
		enabled, stale := toolEnabled(e.source, t, s, recorded)
		switch {
		case len(t.lint) != 0:
			return "", declaredTool{}, skillToolError("工具「%s」的脚本没有通过只读检查，不能调用。", tool)
		case stale:
			return "", declaredTool{}, skillToolError("工具「%s」的内容变更后还没有重新启用，需要管理员在技能页查看并启用。", tool)
		case !enabled:
			return "", declaredTool{}, skillToolError("工具「%s」还没有启用，需要管理员在技能页查看并启用。", tool)
		}
		compatible, _ := ParseCompatibility(e.Meta.Compatibility)
		for _, c := range compatible {
			if c.Component == t.Component {
				t.versions = c.Versions
				break
			}
		}
	}

	if use != nil && t.Diagnostic == nil {
		m.runMu.Lock()
		defer m.runMu.Unlock()
		if use.calls >= m.maxToolCalls {
			return "", declaredTool{}, skillToolError("这次运行调用技能工具已达 %d 次上限，请根据已有结果下结论。", m.maxToolCalls)
		}
		use.calls++
	}
	return name, t, nil
}

var (
	toolContainerPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-/]{0,252}$`)
	toolConnectionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

func (m *Module) runSkillTool(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	return m.runTool(ctx, user, raw, nil)
}

// RunBuiltinScript runs a shipped script for a platform prefetch without loading it into model state.
// Enabled state, Edge grants, argument checks and auditing are shared with run_skill_tool.
func (m *Module) RunBuiltinScript(ctx context.Context, user auth.User, raw json.RawMessage) (edgeproto.SkillToolResult, error) {
	var result edgeproto.SkillToolResult
	_, err := m.runTool(ctx, user, raw, &result)
	return result, err
}

func (m *Module) runTool(ctx context.Context, user auth.User, raw json.RawMessage, builtinResult *edgeproto.SkillToolResult) (agent.ToolResult, error) {
	if !m.toolsEnabled || m.hosts == nil {
		return agent.ToolResult{}, skillToolError("技能工具未启用。")
	}
	var in struct {
		Skill      string         `json:"skill"`
		Tool       string         `json:"tool"`
		Host       string         `json:"host"`
		Args       map[string]any `json:"args"`
		Container  string         `json:"container"`
		Connection string         `json:"connection"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF ||
		strings.TrimSpace(in.Skill) == "" || in.Tool == "" || in.Host == "" {
		return agent.ToolResult{}, skillToolError("参数不对：需要 skill、tool 和 host。")
	}

	name, t, err := m.toolForRun(ctx, in.Skill, in.Tool, builtinResult != nil)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var args map[string]string
	if t.Diagnostic == nil {
		args, err = checkedToolArgs(t, in.Args)
		if err != nil {
			return agent.ToolResult{}, err
		}
	}
	if in.Container != "" && !toolContainerPattern.MatchString(in.Container) {
		return agent.ToolResult{}, skillToolError("container 的写法不对。")
	}
	if in.Connection != "" && !toolConnectionPattern.MatchString(in.Connection) {
		return agent.ToolResult{}, skillToolError("connection 的写法不对。")
	}
	if len(t.Runtimes) != 0 {
		process := slices.Contains(t.Runtimes, skilltool.RuntimeProcess)
		container := slices.Contains(t.Runtimes, skilltool.RuntimeContainer) || slices.Contains(t.Runtimes, skilltool.RuntimePod)
		if in.Container == "" && !process || in.Container != "" && !container {
			return agent.ToolResult{}, skillToolError("这个工具不适用于这种运行形态。")
		}
	}

	target := devices.ToolHostTarget{}
	if in.Container == "" {
		target = devices.ToolHostTarget{Component: t.Component, Connection: in.Connection, PreferHost: true}
	}
	host, err := m.hosts.FindToolHost(ctx, in.Host, target)
	switch {
	case errors.Is(err, devices.ErrNotFound):
		return agent.ToolResult{}, skillToolError("没有匹配「%s」的设备。", in.Host)
	case errors.Is(err, devices.ErrAmbiguousHost):
		return agent.ToolResult{}, skillToolError("%s", err)
	case errors.Is(err, devices.ErrToolHostOffline):
		return agent.ToolResult{}, skillToolError("与「%s」匹配的设备均离线。", in.Host)
	case err != nil:
		return agent.ToolResult{}, skillToolError("无法查找设备「%s」。", in.Host)
	}
	hostLabel := host.DisplayName()

	record := toolRun{
		Host: host.Name, Container: in.Container, Connection: in.Connection,
		Actor: cmp.Or(user.Username, "system"), Args: args, Status: "refused",
	}
	// Investigations use a synthetic user instead of running as the requester.
	if user.ID == 0 && user.Username == "picus-investigator" {
		record.Actor = "system"
	}
	if id, ok := agent.RunID(ctx); ok {
		record.AgentRunID = &id
	}
	// A call refused before it is sent is kept as it ends; one that is sent is kept, with its audit
	// entry, before it is sent: what ran on a host is never missing from the record.
	var sentID int64
	defer func() {
		if sentID != 0 {
			m.finishToolRun(ctx, sentID, record)
		} else if record.Status == "refused" {
			_, _ = m.recordToolRun(ctx, name, t.nameForCall(), host.ID, record)
		}
	}()
	refuse := func(detail string, err error) (agent.ToolResult, error) {
		record.Detail = detail
		return agent.ToolResult{}, err
	}

	waitCtx, stopWaiting := context.WithTimeout(ctx, time.Minute)
	releaseHost, err := m.waitToolHost(waitCtx, host.ID)
	stopWaiting()
	if err != nil {
		if ctx.Err() != nil {
			return refuse("queue_cancelled", ctx.Err())
		}
		return refuse("queue_timeout", skillToolError("等待主机「%s」执行技能工具超时，本次调用未发送。", hostLabel))
	}
	defer releaseHost()

	if t.Diagnostic != nil {
		release, detail, err := m.beginDiagnostic(ctx, diagnosticKey(host, t.Component, in.Connection))
		if err != nil {
			return refuse(detail, err)
		}
		defer func() { release(record.Status) }()
		args, err = checkedToolArgs(t, in.Args)
		if err != nil {
			var violation *skilltool.Violation
			if errors.As(err, &violation) {
				return refuse(violation.Rule, diagnosticRefusal(violation))
			}
			return refuse("invalid_args", err)
		}
		record.Args = make(map[string]string, len(args))
		for key, value := range args {
			record.Args[key], _ = redact.String(value)
		}
		request, err := skilltool.DiagnosticRequest(t.Diagnostic.Protocol, args)
		var violation *skilltool.Violation
		switch {
		case errors.As(err, &violation):
		case err != nil:
			return refuse("invalid_request", skillToolError("%s", err))
		default:
			violation = skilltool.CheckRequest(t.Component, request)
		}
		if violation != nil {
			return refuse(violation.Rule, diagnosticRefusal(violation))
		}
	}

	if !host.Online {
		return refuse("offline", skillToolError("主机「%s」不在线，无法执行。", hostLabel))
	}
	scope := host.SkillTools
	if scope != nil && !scope.Enabled {
		return refuse("skill_tools_disabled", skillToolError(toolGrantMessage, hostLabel))
	}
	if t.Script != nil && !t.scriptGranted(scope, name) {
		return refuse("skill_scripts_disabled", skillToolError(scriptGrantMessage, hostLabel))
	}

	sent := record
	sent.Status = "unknown"
	if sentID, err = m.recordToolRun(ctx, name, t.nameForCall(), host.ID, sent); err != nil {
		record.Status = "not_sent"
		return agent.ToolResult{}, skillToolError("无法记录这次调用，没有执行。")
	}
	record.Status = "unknown"
	timeout := time.Duration(cmp.Or(t.TimeoutSeconds, skilltool.DefaultTimeout)+10) * time.Second
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	response, err := m.hosts.Call(callCtx, host.ID, edgeproto.MethodSkillToolRun, edgeproto.SkillToolRunParams{
		Skill: name, Tool: t.Tool, Hash: t.hash, Args: in.Args, Script: string(t.script),
		Connection: in.Connection, Container: in.Container,
	})
	if err != nil {
		detail, userErr := skillCallError(err, host, t.Component, hostLabel, in.Container, in.Connection)
		// An Edge that answered refused it; no answer at all leaves what happened unknown.
		var edgeErr *devices.EdgeError
		if errors.As(err, &edgeErr) {
			record.Status = "refused"
		}
		return refuse(detail, userErr)
	}

	var result *edgeproto.SkillToolResult
	if err := json.Unmarshal(response, &result); err != nil || result == nil {
		record.Status = "failed"
		return refuse("invalid_response", skillToolError("主机「%s」的 Edge 返回了无法读取的技能工具结果。", hostLabel))
	}
	record.Status = "ok"
	switch {
	case result.TimedOut:
		record.Status = "timeout"
	case result.ExitCode != 0:
		record.Status = "failed"
	}
	if result.Connection != "" {
		record.Connection = result.Connection
	}
	record.ExitCode, record.DurationMS = result.ExitCode, result.DurationMS
	record.OutputBytes, record.Truncated = len(result.Output), result.Truncated
	if builtinResult != nil {
		*builtinResult = *result
		return agent.ToolResult{}, nil
	}
	return renderToolResult(name, t, hostLabel, in.Container, *result), nil
}

func (t declaredTool) scriptGranted(scope *edgeproto.SkillToolScope, skill string) bool {
	return scope != nil && (scope.Scripts || t.builtin && slices.Contains(scope.BuiltinScriptHashes[skill], t.hash))
}

func checkedToolArgs(t declaredTool, raw map[string]any) (map[string]string, error) {
	args, err := skilltool.CheckArgs(t.Tool, raw)
	if err != nil {
		var arg *skilltool.ArgError
		if errors.As(err, &arg) {
			reason := "格式不符合要求"
			switch arg.Reason {
			case "unknown parameter":
				reason = "没有这个参数"
			case "required":
				reason = "必填"
			case "wrong type":
				reason = "类型不对"
			case "out of range":
				reason = "超出范围"
			case "not an allowed value":
				reason = "不在允许的取值里"
			}
			if t.Diagnostic != nil {
				return nil, &skilltool.Violation{Rule: diagnosticArgRule(t.Diagnostic.Protocol, arg.Param),
					Reason: fmt.Sprintf("参数 %s 不对：%s", arg.Param, reason)}
			}
			return nil, skillToolError("参数 %s 不对：%s。\n%s", arg.Param, reason, toolParamLine(t.Params))
		}
		return nil, skillToolError("参数格式不符合要求。\n%s", toolParamLine(t.Params))
	}
	return args, nil
}

const (
	toolGrantMessage      = "主机「%s」的 Edge 关闭了技能工具（安装时加了 --no-skill-tools）。要使用，需要主机主人去掉这个参数重新运行安装命令。"
	scriptGrantMessage    = "主机「%s」未授权此脚本。内置脚本需要 Edge 具备匹配的白名单，自定义脚本需要主机主人在安装 Edge 时加上 --allow-skill-scripts（设备页的安装命令里可以勾选）。"
	defaultConnectionHint = "这台主机没有为这个组件登记连接，Edge 按默认地址 %s 不带口令连接；组件要口令或不在这个地址时会失败，需要主机主人在这台主机上执行 picus-edge connections add 登记连接、connections test 测试。"
)

func unsupportedToolEdge(host string) *agent.UserError {
	return skillToolError("主机「%s」的 Edge 版本不支持技能工具，需要升级 Edge。", host)
}

func skillCallError(err error, host devices.ToolHost, component, name, container, connection string) (string, *agent.UserError) {
	if errors.Is(err, devices.ErrEdgeOutdated) {
		return "edge_outdated", unsupportedToolEdge(name)
	}
	var edgeErr *devices.EdgeError
	if !errors.As(err, &edgeErr) {
		return "no_response", skillToolError("主机「%s」没有应答：%s", name, err.Error())
	}
	reason := cmp.Or(edgeErr.Code, edgeErr.Message)
	message := cmp.Or(edgeErr.Message, edgeErr.Code)
	switch reason {
	case edgeproto.CodeUnimplemented:
		return "edge_outdated", unsupportedToolEdge(name)
	case edgeproto.ReasonNotGranted:
		switch message {
		case "skill_tools_disabled":
			return message, skillToolError(toolGrantMessage, name)
		case "skill_scripts_disabled":
			return message, skillToolError(scriptGrantMessage, name)
		case "containers_disabled":
			return message, skillToolError("主机「%s」未授权访问容器运行时，不能在容器里执行。需要主机主人在安装 Edge 时加上 --collect-containers。", name)
		}
		return reason, skillToolError("主机「%s」未授权执行这个技能工具。", name)
	case edgeproto.ReasonMissingDependency:
		if strings.HasPrefix(message, "program_not_trusted: ") {
			return reason, skillToolError("主机「%s」上这个工具需要的程序不在受信任的位置（%s）。", name, message)
		}
		return reason, skillToolError("不适用：主机「%s」上没有这个工具需要的程序（%s）。", name, message)
	case edgeproto.ReasonNotApplicable:
		switch message {
		case "container_not_found":
			return message, skillToolError("不适用：主机「%s」上没有名为「%s」的运行中容器。", name, container)
		case "container_ambiguous":
			return message, skillToolError("主机「%s」上有多个容器匹配「%s」，请用 Pod名/容器名 或容器 ID 指定。", name, container)
		case "scripts_run_on_host_only":
			return message, skillToolError("脚本工具只在主机上执行，请去掉 container。")
		}
		return reason, skillToolError("不适用：%s。", message)
	case edgeproto.ReasonPermissionDenied:
		if message == "cannot_switch_user" {
			return message, skillToolError("主机「%s」的 Edge 无法以独立用户执行脚本类工具。", name)
		}
		return reason, skillToolError("主机「%s」上的连接配置不可用：%s。", name, message)
	case edgeproto.CodeBusy:
		return reason, skillToolError("主机「%s」的 Edge 正忙，稍后再试。", name)
	case "queue_timeout":
		return reason, skillToolError("等待主机「%s」上的技能工具执行槽位超时。", name)
	case "local_component_connection":
		return reason, skillToolError("%s 读取 Edge 所在主机的状态，请省略 connection。", component)
	case "connection_required":
		return reason, skillToolError("主机「%s」上没有登记 %s 连接。请主机主人用 picus-edge connections add 登记后再试。", name, component)
	case "unknown_connection", "ambiguous_connection":
		var names []string
		if host.SkillTools != nil {
			for _, c := range host.SkillTools.Connections {
				if c.Component == component {
					names = append(names, c.Name)
				}
			}
		}
		slices.Sort(names)
		if reason == "unknown_connection" {
			hint := ""
			if len(names) > 0 {
				hint = "可用的连接：" + strings.Join(names, "、") + "。"
			}
			return reason, skillToolError("主机「%s」上没有名为「%s」的连接。%s", name, connection, hint)
		}
		hint := "。"
		if len(names) > 0 {
			hint = "：" + strings.Join(names, "、") + "。"
		}
		return reason, skillToolError("主机「%s」上这个组件有多个连接，请用 connection 指定%s", name, hint)
	}
	if detail, ok := strings.CutPrefix(message, "not_readonly: "); ok {
		rule, _, _ := strings.Cut(detail, ": ")
		if hint := skilltool.RuleHint(rule); hint != "" {
			detail += "。" + hint
		}
		return "not_readonly", skillToolError("主机「%s」的 Edge 拒绝执行（%s）", name, detail)
	}
	if strings.HasPrefix(reason, "invalid_args:") {
		reason = "invalid_args"
	}
	switch reason {
	case "hash_mismatch", "not_readonly", "invalid_request", "invalid_args":
		return reason, skillToolError("主机「%s」的 Edge 拒绝执行（%s），平台和 Edge 的版本可能不一致。", name, message)
	default:
		return "edge_refused", skillToolError("主机「%s」的 Edge 拒绝执行：%s。", name, message)
	}
}

func renderToolResult(skill string, t declaredTool, host, container string, result edgeproto.SkillToolResult) agent.ToolResult {
	var header strings.Builder
	fmt.Fprintf(&header, "主机 %s", host)
	if container != "" {
		fmt.Fprintf(&header, "，容器 %s", container)
	}
	if result.Connection != "" {
		fmt.Fprintf(&header, "，连接 %s", result.Connection)
		if result.Address != "" {
			fmt.Fprintf(&header, "（%s）", result.Address)
		}
	} else if result.Address != "" {
		fmt.Fprintf(&header, "，地址 %s", result.Address)
	}
	component := cmp.Or(result.Component, t.Component)
	if component != "" {
		fmt.Fprintf(&header, "，组件 %s", component)
		if label := skilltool.VersionLabel(component, result.Version, result.Traits); label != "" {
			fmt.Fprintf(&header, " %s", label)
		} else if result.ExitCode != 0 || result.TimedOut {
			header.WriteString("（版本未知）")
		}
	}
	if result.Variant != "" {
		fmt.Fprintf(&header, "，写法 %s", result.Variant)
	}
	fmt.Fprintf(&header, "，退出码 %d，耗时 %d ms", result.ExitCode, result.DurationMS)
	outcome := fmt.Sprintf("退出码 %d", result.ExitCode)
	if result.TimedOut {
		header.WriteString("，已超时终止")
		outcome = "超时"
	}
	if result.Truncated {
		header.WriteString("，输出过长已截断")
	}
	if notice := versionNotice(host, component, result.Version, t.versions, result.Traits); notice != "" {
		header.WriteByte('\n')
		header.WriteString(notice)
	}
	if container == "" && result.Connection == "" && result.Address != "" && (result.ExitCode != 0 || result.TimedOut) {
		header.WriteByte('\n')
		fmt.Fprintf(&header, defaultConnectionHint, result.Address)
	}
	tool := skill + "/" + t.nameForCall()
	out := agent.ToolResult{
		Content: header.String() + "\n\n" + result.Output,
		Summary: fmt.Sprintf("%s @ %s：%s", tool, host, outcome),
	}
	if result.Unavailable != "" || result.TimedOut || result.ExitCode != 0 || strings.TrimSpace(result.Output) == "" {
		out.Observation = agent.ObservationNoData
	}
	if result.Unavailable != "" {
		out.Conclusion = "数据源未开启，无法判断：" + result.Unavailable
	} else if result.ExitCode != 0 || result.TimedOut {
		out.Content += "\n可按上面的版本号换用等价的只读写法重试"
		if t.Op != nil && t.retryDiagnostic != "" {
			out.Content += "\n也可以用 " + t.retryDiagnostic + " 自己写查询"
		}
	} else if !result.Truncated {
		text := strings.TrimSpace(result.Output)
		conclusion := ""
		if text == "" {
			conclusion = "结果为空"
		} else if t.NormalPattern != "" {
			pattern, err := regexp.Compile(`\A(?:` + t.NormalPattern + `)\z`)
			if err == nil && pattern.MatchString(text) {
				conclusion = "结果正常"
			}
		}
		if conclusion != "" {
			out.Conclusion = fmt.Sprintf("在主机 %s 上执行 %s，%s。", host, tool, conclusion)
		}
	}
	return out
}

// The engine supplies the same read_result reference for both live and replayed results.
func digestSkillToolResult(content string) (string, string, bool) {
	header, body, ok := strings.Cut(content, "\n\n")
	if !ok {
		return "", "", false
	}
	const byteLimit = 4 << 10
	firstLine, _, _ := strings.Cut(header, "\n")
	status := strings.LastIndex(firstLine, "，退出码 ")
	if status < 0 {
		return "", "", false
	}
	failed := !strings.HasPrefix(firstLine[status:], "，退出码 0，耗时 ") ||
		strings.Contains(firstLine[status:], "已超时终止")
	if failed {
		if len(body) <= byteLimit {
			return "", "", false
		}
		return header + "\n\n" + skillResultPrefix(body, byteLimit) + "\n……仅显示前 4 KB", "", true
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if len(lines) <= 40 && len(body) <= byteLimit {
		return "", "", false
	}
	preview := strings.Join(lines[:min(20, len(lines))], "\n")
	short := header + "\n\n" + skillResultPrefix(preview, byteLimit) + fmt.Sprintf("\n……共 %d 行", len(lines))
	return short, "", true
}

func skillResultPrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
