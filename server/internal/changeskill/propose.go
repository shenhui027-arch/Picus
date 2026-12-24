package changeskill

import (
	"bytes"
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

// ProposeTool is the only tool the model is offered. Its arguments supply draft prose.
const ProposeTool = "submit_skill_plan"

const proposeSystemBase = `为已生成的运维变更技能计划编写说明。输入包括计划步骤、去噪后的命令证据和操作员标注。命令记录只供参考。

写清技能做什么、适用场景、风险和待确认事项。可用 step_titles 为已有步骤改写短标题，键必须是 plan_steps 中的 id。失败或部分成功时，说明证据支持的失败点。证据不足时写进 open_questions。不要写脚本、命令行、主机名、IP 或真实路径。用 ` + ProposeTool + ` 提交一次说明文字。`

var proposeSystem = proposeSystemFor("zh-CN")

func proposeSystemFor(language string) string {
	lang := strings.ToLower(strings.TrimSpace(language))
	switch {
	case lang == "en" || strings.HasPrefix(lang, "en-"):
		return proposeSystemBase + "\n\nOutput language: write title, description, summary, risks, manual, open_questions, and step_titles in English; keep name in lowercase kebab-case and keep plan_steps IDs unchanged."
	case lang == "zh-tw" || lang == "zh-hk" || strings.HasPrefix(lang, "zh-hant"):
		return proposeSystemBase + "\n\n輸出語言：請使用繁體中文編寫標題、說明、摘要、風險、人工步驟、待確認事項與步驟短標題；name 保持小寫連字號格式，plan_steps 的 id 保持不變。"
	default:
		return proposeSystemBase + "\n\n输出语言：请使用简体中文编写标题、说明、摘要、风险、人工步骤、待确认事项与步骤短标题；name 保持小写连字符格式，plan_steps 的 id 保持不变。"
	}
}

const planSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "name": {"type": "string", "pattern": "^[a-z0-9]+(-[a-z0-9]+)*$", "maxLength": 64},
    "title": {"type": "string", "maxLength": 80},
    "description": {"type": "string", "maxLength": 1024},
    "summary": {"type": "string", "maxLength": 4000},
    "risks": {"type": "array", "items": {"type": "string", "maxLength": 500}, "maxItems": 20},
    "manual": {"type": "array", "items": {"type": "string", "maxLength": 500}, "maxItems": 20},
    "open_questions": {"type": "array", "items": {"type": "string", "maxLength": 500}, "maxItems": 20},
    "step_titles": {"type": "object", "additionalProperties": {"type": "string", "maxLength": 200}}
  }
}`

// Input limits of the proposal (design: bounded, masked structured evidence only).
const (
	maxProposeSteps      = 200       // candidate steps sent; the rest are summarised as a count
	maxProposeInputBytes = 128 << 10 // the user message
	maxProposeOutput     = 4096      // tokens
)

// ProposeInput is everything the model sees. No raw replay, no device names, no folded commands.
type ProposeInput struct {
	Language    string `json:"-"` // optional output locale: zh-CN (default), zh-TW, or en
	Component   string `json:"component"`
	Kind        string `json:"kind"`
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	Outcome     string `json:"outcome"` // the owner's label
	Note        string `json:"note"`    // the owner's note, masked
	// Hosts are aliases ("host-1", ...) for the recorded devices, in first-seen order.
	Hosts []ProposeHost `json:"hosts"`
	Steps []ProposeStep `json:"steps"`
	// FailedAttempts and Gaps are counts with short descriptions, not the commands.
	FailedAttempts int               `json:"failed_attempts"`
	Gaps           []string          `json:"gaps"`
	PlanSteps      []ProposePlanStep `json:"plan_steps"`
}

// ProposeHost is one recorded device as the model sees it.
type ProposeHost struct {
	Alias    string `json:"alias"`
	DeviceID int64  `json:"device_id"`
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

// ProposePlanStep identifies a built step whose title the model can refine.
type ProposePlanStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Action string `json:"action,omitempty"`
}

// BuildProposeInput assembles the model input. Device names are replaced by aliases.
// Candidate steps are bounded by count and encoded size, preferring observations.
func BuildProposeInput(src changes.Snapshot, evidence DenoiseResult, plan Plan) ProposeInput {
	in := ProposeInput{
		Component: plan.Component, Kind: plan.Kind, Outcome: src.Outcome,
		Hosts: []ProposeHost{}, Steps: []ProposeStep{}, Gaps: []string{},
		PlanSteps: make([]ProposePlanStep, 0, len(plan.Steps)),
	}
	for _, s := range plan.Steps {
		in.PlanSteps = append(in.PlanSteps, ProposePlanStep{ID: s.ID, Title: s.Title, Action: s.Action})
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

// Propose asks the model once for prose and reads its response without running any tools.
func Propose(ctx context.Context, client llm.Client, in ProposeInput) (PlanText, llm.Usage, error) {
	req, err := proposeRequest(in)
	if err != nil {
		return PlanText{}, llm.Usage{}, err
	}
	reply, err := client.Chat(ctx, req, nil)
	if err != nil {
		return PlanText{}, reply.Usage, fmt.Errorf("%w: %w", ErrProposal, err)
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
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !json.Valid(data) || jsonHasNUL(data) {
		return PlanText{}, reply.Usage, fmt.Errorf("%w (stop: %s): 说明文字须为 JSON 对象", ErrProposal, reply.StopReason)
	}
	var prose PlanText
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&prose); err != nil {
		return PlanText{}, reply.Usage, fmt.Errorf("%w (stop: %s): 说明文字的字段无效", ErrProposal, reply.StopReason)
	}
	return prose, reply.Usage, nil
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
		System: proposeSystemFor(in.Language), Messages: []llm.Message{{Role: llm.RoleUser, Text: string(data)}},
		Tools:     []llm.ToolSpec{{Name: ProposeTool, Description: "提交技能计划的说明文字", Schema: PlanSchema()}},
		MaxTokens: maxProposeOutput,
	}, nil
}

// PlanSchema returns the tool schema (for tests and the API documentation).
func PlanSchema() json.RawMessage { return json.RawMessage(planSchema) }
