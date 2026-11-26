package changeskill

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/changes"
	"picus/internal/llm"
	"picus/internal/redact"
)

// ProposeTool is the only tool the model is offered: it hands in the plan. The model has no tool
// that reads or writes anything.
const ProposeTool = "submit_skill_plan"

// proposeSystem is the system prompt of the proposal. It is fixed: the per-change data goes in
// the user message (proposeInput), so the prefix stays stable and cacheable.
const proposeSystem = `你把一次已完成的运维变更整理成可复用的技能计划。输入是规则去噪后的命令记录（已脱敏、已截断）、操作员的结果标注，以及该组件登记的固定动作、只读探测和处置计划。

规则：
1. 只能用输入里 "actions" 列出的动作 ID，参数只能是该动作列出的参数；值写字面量，或写 {{参数名}} 引用你在 params 里声明的参数。没有合适动作的操作写成 manual 步骤，用一句话说明要人做什么。
2. 不写脚本、命令行、shell 片段、解释器调用。计划里没有放命令的字段，命令记录只是证据。
3. 前提检查、版本检查、验证只能用输入里 "probes" 列出的探测 ID。
4. 每个 change 步骤的 evidence 写它依据的命令记录 event_id（来自 steps[].event_id），并在 rollback 里给出撤销方式：动作或 manual。
5. 把采集主机映射成处置计划里的角色（如 canary、follower），不要写主机名、IP、真实路径；主机相关的值用参数或主机本地登记的键。
6. 版本对写成 from/to；能参数化的（服务单元、发行包、配置根）写进 params，取值限制在输入给出的范围内。
7. 证据不足以确定的地方写进 open_questions，不要猜。标注为失败或部分成功的变更，在 risks 和 manual 里写清失败点。
8. 用 ` + ProposeTool + ` 工具提交一次计划，不要输出别的内容。`

// planSchema is the JSON Schema of the tool's arguments: the Plan shape, closed
// (additionalProperties false everywhere), so a script field cannot even be expressed. It is
// checked again by DecodePlan and ValidatePlan; the schema only guides the model.
const planSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["name", "title", "description", "component", "kind", "summary", "roles", "params", "version_pairs", "steps", "rollback"],
  "properties": {
    "name": {"type": "string", "pattern": "^[a-z0-9]+(-[a-z0-9]+)*$", "maxLength": 64},
    "title": {"type": "string", "maxLength": 80},
    "description": {"type": "string", "maxLength": 1024, "description": "做什么、什么时候用，给智能体判断是否加载"},
    "component": {"type": "string"},
    "kind": {"type": "string", "enum": ["upgrade", "config_change"]},
    "summary": {"type": "string", "maxLength": 4000},
    "risks": {"type": "array", "items": {"type": "string", "maxLength": 500}, "maxItems": 20},
    "manual": {"type": "array", "items": {"type": "string", "maxLength": 500}, "maxItems": 20},
    "roles": {"type": "array", "minItems": 1, "maxItems": 8, "items": {
      "type": "object", "additionalProperties": false, "required": ["name", "min_nodes", "order"],
      "properties": {
        "name": {"type": "string", "pattern": "^[a-z][a-z0-9-]{0,31}$"},
        "min_nodes": {"type": "integer", "minimum": 0, "maximum": 64},
        "order": {"type": "integer", "minimum": 1, "maximum": 8},
        "source_devices": {"type": "array", "items": {"type": "integer"}}
      }}},
    "params": {"type": "array", "maxItems": 32, "items": {
      "type": "object", "additionalProperties": false, "required": ["name", "kind", "required"],
      "properties": {
        "name": {"type": "string", "pattern": "^[a-z][a-z0-9_]{0,31}$"},
        "kind": {"type": "string", "enum": ["unit", "package", "version", "path_key", "int", "enum"]},
        "values": {"type": "array", "items": {"type": "string", "maxLength": 128}, "maxItems": 32},
        "min": {"type": "integer"},
        "max": {"type": "integer"},
        "default": {"type": "string", "maxLength": 128},
        "required": {"type": "boolean"}
      }}},
    "version_pairs": {"type": "array", "minItems": 1, "maxItems": 16, "items": {
      "type": "object", "additionalProperties": false, "required": ["from", "to"],
      "properties": {"from": {"type": "string", "maxLength": 64}, "to": {"type": "string", "maxLength": 64}}}},
    "steps": {"type": "array", "minItems": 1, "maxItems": 64, "items": {
      "type": "object", "additionalProperties": false, "required": ["id", "phase", "role", "title", "evidence"],
      "properties": {
        "id": {"type": "string", "pattern": "^s[0-9]{1,3}$"},
        "phase": {"type": "string", "enum": ["precheck", "version_check", "change", "verify"]},
        "role": {"type": "string"},
        "title": {"type": "string", "maxLength": 200},
        "action": {"type": "string", "description": "change 步骤：输入 actions 里的动作 ID"},
        "params": {"type": "object", "additionalProperties": {"type": "string", "maxLength": 256}},
        "probes": {"type": "array", "items": {"type": "string"}, "maxItems": 16},
        "manual": {"type": "string", "maxLength": 1000, "description": "没有合适动作时，给人看的说明"},
        "evidence": {"type": "array", "items": {"type": "integer"}, "maxItems": 64},
        "depends_on": {"type": "array", "items": {"type": "string"}, "maxItems": 16}
      }}},
    "rollback": {"type": "array", "maxItems": 64, "items": {
      "type": "object", "additionalProperties": false, "required": ["for_step"],
      "properties": {
        "for_step": {"type": "string"},
        "action": {"type": "string"},
        "params": {"type": "object", "additionalProperties": {"type": "string", "maxLength": 256}},
        "manual": {"type": "string", "maxLength": 1000}
      }}},
    "open_questions": {"type": "array", "items": {"type": "string", "maxLength": 500}, "maxItems": 20}
  }
}`

// Input limits of the proposal (design: bounded, masked structured evidence only).
const (
	maxProposeSteps      = 200       // candidate steps sent; the rest are summarised as a count
	maxProposeInputBytes = 128 << 10 // the user message
	maxProposeOutput     = 16000     // tokens
)

// ProposeInput is everything the model sees. No raw replay, no device names, no folded commands.
type ProposeInput struct {
	Component   string `json:"component"`
	Kind        string `json:"kind,omitempty"` // requested HandlingPlan kind, "" = model chooses
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	Outcome     string `json:"outcome"` // the owner's label
	Note        string `json:"note"`    // the owner's note, masked
	// Hosts are aliases ("host-1", ...) for the recorded devices, in first-seen order.
	Hosts []ProposeHost `json:"hosts"`
	Steps []ProposeStep `json:"steps"`
	// FailedAttempts and Gaps are counts with short descriptions, not the commands.
	FailedAttempts int      `json:"failed_attempts"`
	Gaps           []string `json:"gaps"`
	// Actions are the entry's mappings with whether the action catalog has the action; Probes the
	// entry's Versions and Checks; Plans its HandlingPlans; Bounds the values params may take.
	Actions []ProposeAction `json:"actions"`
	Probes  []ProposeProbe  `json:"probes"`
	Plans   []HandlingPlan  `json:"plans"`
	Bounds  ProposeBounds   `json:"bounds"`
}

// ProposeHost is one recorded device as the model sees it.
type ProposeHost struct {
	Alias    string `json:"alias"`
	DeviceID int64  `json:"device_id"` // echoed back in roles[].source_devices
}

// ProposeStep is one candidate step as the model sees it.
type ProposeStep struct {
	EventID  int64    `json:"event_id"`
	Host     string   `json:"host"` // alias
	Kind     string   `json:"kind"`
	Class    string   `json:"class"`
	Evidence string   `json:"evidence,omitempty"`
	Mapping  string   `json:"mapping,omitempty"`
	Action   string   `json:"action,omitempty"`
	Cwd      string   `json:"cwd,omitempty"`
	Command  string   `json:"command"` // masked, clipped
	ExitCode *int     `json:"exit_code,omitempty"`
	Reasons  []string `json:"reasons,omitempty"`
	// AtSeconds is seconds since the first event of the change.
	AtSeconds int64 `json:"at_seconds"`
}

// ProposeAction is one allowlisted action the model may choose.
type ProposeAction struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Params     []string `json:"params"`     // action parameter names (actioncatalog)
	Registered bool     `json:"registered"` // false: a step using it will be marked not executable
	Mapping    string   `json:"mapping"`
}

// ProposeProbe is one fixed probe the model may assert.
type ProposeProbe struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Version bool   `json:"version"` // from Entry.Versions
}

// ProposeBounds are the values parameters may take.
type ProposeBounds struct {
	Units        []string `json:"units"`
	Packages     []string `json:"packages"`
	ConfigRoots  []string `json:"config_roots"` // keys only, never paths
	InstallRoots []string `json:"install_roots"`
}

// BuildProposeInput assembles the model input from the evidence map and the entry. Device names
// never appear: hosts are aliased in first-seen order. Steps beyond maxProposeSteps are dropped
// (kept checks first, then the oldest) and counted in Gaps as "truncated:<n>"; the marshalled
// input is kept under maxProposeInputBytes the same way.
func BuildProposeInput(src changes.Snapshot, kind string, evidence DenoiseResult, entry Entry) ProposeInput {
	in := ProposeInput{
		Component: entry.Name, Kind: kind, Outcome: src.Outcome, Plans: entry.Plans,
		Hosts: []ProposeHost{}, Steps: []ProposeStep{}, Gaps: []string{},
		Actions: []ProposeAction{}, Probes: []ProposeProbe{},
		Bounds: ProposeBounds{Units: entry.Units, Packages: entry.Packages, InstallRoots: entry.InstallRoots},
	}
	aliases := map[int64]string{}
	deviceNames := map[string]string{}
	host := func(id int64) string {
		if aliases[id] == "" {
			aliases[id] = "host-" + strconv.Itoa(len(in.Hosts)+1)
			in.Hosts = append(in.Hosts, ProposeHost{Alias: aliases[id], DeviceID: id})
		}
		return aliases[id]
	}
	for _, e := range src.Events {
		alias := host(e.DeviceID)
		if e.DeviceName != "" {
			deviceNames[e.DeviceName] = alias
		}
	}
	for _, w := range src.Windows {
		alias := host(w.DeviceID)
		if w.DeviceName != "" {
			deviceNames[w.DeviceName] = alias
		}
	}
	names := slices.Sorted(maps.Keys(deviceNames))
	slices.SortStableFunc(names, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, 2*len(names))
	for _, name := range names {
		pairs = append(pairs, name, deviceNames[name])
	}
	replacer := strings.NewReplacer(pairs...)
	mask := func(s string, limit int) string {
		s, _ = redact.String(replacer.Replace(s))
		runes := []rune(s)
		return string(runes[:min(limit, len(runes))])
	}
	in.Note = mask(src.Note, 2000)
	in.FromVersion, in.ToVersion = mask(src.FromVersion, 64), mask(src.ToVersion, 64)
	for _, a := range entry.Actions {
		action, ok := lookupAction(a.Action)
		params := []string{}
		if ok {
			for _, p := range action.Params {
				params = append(params, p.Name)
			}
		} else {
			params = slices.Sorted(maps.Keys(a.Params))
		}
		in.Actions = append(in.Actions, ProposeAction{ID: a.Action, Title: a.Title, Params: params, Registered: ok, Mapping: a.Name})
	}
	for _, p := range entry.Versions {
		in.Probes = append(in.Probes, ProposeProbe{ID: p.ID, Kind: p.Kind, Version: true})
	}
	for _, p := range entry.Checks {
		in.Probes = append(in.Probes, ProposeProbe{ID: p.ID, Kind: p.Kind})
	}
	for _, root := range entry.ConfigRoots {
		in.Bounds.ConfigRoots = append(in.Bounds.ConfigRoots, root.Key)
	}
	for _, s := range evidence.Side {
		if s.Reason == SideFailedAttempt {
			in.FailedAttempts++
		}
	}
	gapCounts := map[string]int{}
	for _, gap := range evidence.Gaps {
		gapCounts[gap.Gap]++
	}
	for _, gap := range slices.Sorted(maps.Keys(gapCounts)) {
		text := mask(gap, 160)
		if n := gapCounts[gap]; n > 1 {
			text += ":" + strconv.Itoa(n)
		}
		in.Gaps = append(in.Gaps, text)
	}

	priority := make([]int, len(evidence.Steps))
	for i := range priority {
		priority[i] = i
	}
	slices.SortStableFunc(priority, func(a, b int) int {
		if evidence.Steps[a].Kind == evidence.Steps[b].Kind {
			return 0
		}
		if evidence.Steps[a].Kind == CandidateCheck {
			return -1
		}
		if evidence.Steps[b].Kind == CandidateCheck {
			return 1
		}
		return 0
	})
	keep := min(len(priority), maxProposeSteps)
	selected := slices.Clone(priority[:keep])
	slices.Sort(selected)
	for _, idx := range selected {
		s := evidence.Steps[idx]
		var seconds int64
		if len(src.Events) != 0 {
			seconds = max(0, int64(s.Ref.StartedAt.Sub(src.Events[0].StartedAt)/time.Second))
		}
		in.Steps = append(in.Steps, ProposeStep{EventID: s.Ref.EventID, Host: host(s.Ref.DeviceID), Kind: s.Kind, Class: s.Class,
			Evidence: s.Evidence, Mapping: s.Mapping, Action: s.Action, Cwd: mask(s.Cwd, changes.MaxCwdRunes),
			Command: mask(s.Command, changes.MaxCommandRunes), ExitCode: s.ExitCode, Reasons: s.Reasons, AtSeconds: seconds})
	}
	gaps := in.Gaps
	for {
		in.Gaps = gaps
		if n := len(priority) - keep; n > 0 {
			in.Gaps = append(in.Gaps, "truncated:"+strconv.Itoa(n))
		}
		data, _ := json.Marshal(in)
		if len(data) <= maxProposeInputBytes || keep == 0 {
			return in
		}
		keep--
		pos, _ := slices.BinarySearch(selected, priority[keep])
		selected = slices.Delete(selected, pos, pos+1)
		in.Steps = slices.Delete(in.Steps, pos, pos+1)
	}
}

// Propose asks the model once and reads its plan without running any tools.
func Propose(ctx context.Context, client llm.Client, in ProposeInput) (Plan, []Finding, llm.Usage, error) {
	req, err := proposeRequest(in)
	if err != nil {
		return Plan{}, nil, llm.Usage{}, err
	}
	reply, err := client.Chat(ctx, req, nil)
	if err != nil {
		return Plan{}, nil, reply.Usage, fmt.Errorf("%w: %w", ErrProposal, err)
	}
	var data json.RawMessage
	switch {
	case len(reply.ToolCalls) == 1 && reply.ToolCalls[0].Name == ProposeTool:
		data = reply.ToolCalls[0].Arguments
	case len(reply.ToolCalls) == 0:
		for start := strings.IndexByte(reply.Text, '{'); start >= 0; {
			text := reply.Text[start:]
			if json.NewDecoder(strings.NewReader(text)).Decode(&data) == nil {
				break
			}
			next := strings.IndexByte(text[1:], '{')
			if next < 0 {
				break
			}
			start += next + 1
		}
	}
	if len(data) == 0 || jsonHasNUL(data) {
		return Plan{}, nil, reply.Usage, fmt.Errorf("%w (stop: %s)", ErrProposal, reply.StopReason)
	}
	plan, findings := DecodePlan(data)
	if slices.ContainsFunc(findings, func(f Finding) bool { return f.Field == "$" }) {
		return Plan{}, findings, reply.Usage, fmt.Errorf("%w (stop: %s)", ErrProposal, reply.StopReason)
	}
	return plan, findings, reply.Usage, nil
}

func proposeRequest(in ProposeInput) (llm.Request, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return llm.Request{}, fmt.Errorf("%w: %w", ErrProposal, err)
	}
	if len(data) > maxProposeInputBytes {
		return llm.Request{}, fmt.Errorf("%w: 提炼输入超过 128 KiB", ErrProposal)
	}
	return llm.Request{
		System: proposeSystem, Messages: []llm.Message{{Role: llm.RoleUser, Text: string(data)}},
		Tools:     []llm.ToolSpec{{Name: ProposeTool, Description: "提交审阅用的技能计划", Schema: PlanSchema()}},
		MaxTokens: maxProposeOutput,
	}, nil
}

// PlanSchema returns the tool schema (for tests and the API documentation).
func PlanSchema() json.RawMessage { return json.RawMessage(planSchema) }
