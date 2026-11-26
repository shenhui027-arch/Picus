package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

// WorkflowSkill is a skill as an automated workflow step gets it. Nobody is there to pick a host,
// so the skill's own tools are left out; its files are read through a tool bound to this skill.
type WorkflowSkill struct {
	Text  string       // for the system prompt: names only what the step can call
	Tools []agent.Tool // read_skill_file bound to this skill when it has files; nothing else
	Gaps  []Gap        // what the skill asks for that the step cannot give it
}

// Gap is one thing a skill asks for that a workflow step cannot give it; the console words it from
// "workflows.skillGap.<code>" with Params.
type Gap struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

const (
	GapSkillTools     = "skill_tools"     // {skill, tools: []string}: declared tools that run on hosts
	GapSuggestedTools = "suggested_tools" // {skill, tools: []string}: suggested tools the step cannot call
)

// WorkflowGapCodes lists the codes of Gap, for the console's texts (reasoncodes).
func WorkflowGapCodes() []string { return []string{GapSkillTools, GapSuggestedTools} }

// ErrUnavailable means there is no enabled skill by that name or title.
var ErrUnavailable = errors.New("skill not found or disabled")

const readSkillFileTool = "read_skill_file"

const readSkillFileSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "file": {"type": "string", "description": "附带文件的相对路径，照技能正文前「附带文件」清单里的写法。"}
  },
  "required": ["file"]
}`

// ForWorkflow renders an enabled skill by name or title for a step with the given callable tools.
// It accepts either style of parentheses in a title and counts as a use of the skill.
func (m *Module) ForWorkflow(ctx context.Context, name string, callable func(tool string) bool) (WorkflowSkill, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	states, err := m.states(ctx)
	if err != nil {
		return WorkflowSkill{}, fmt.Errorf("find skill: %w", err)
	}
	e, found := findSkill(m.snapshot(), foldName(name))
	if !found || !stateOf(states, e.Meta.Name).Enabled {
		return WorkflowSkill{}, ErrUnavailable
	}

	suggested, own, unavailable := workflowToolNames(e, callable, !m.diagnosticDisabled)
	skill := WorkflowSkill{Gaps: skillGaps(e.Meta.Name, own, unavailable)}
	options := skillRenderOptions{suggestedTools: suggested}
	if len(e.Files) != 0 {
		options.attachmentHint = "需要时用 " + readSkillFileTool + " 读取"
		skill.Tools = []agent.Tool{m.workflowFileTool(e)}
	}
	if len(skill.Gaps) != 0 {
		options.downgrade = "本步骤调用不了：" + strings.Join(slices.Concat(own, unavailable), "、") +
			"。正文里用到它们的步骤跳过，并在分析里写明没有执行。"
	}
	skill.Text = renderSkillForModel(e, options)
	m.countUse(ctx, e.Meta.Name)
	return skill, nil
}

// WorkflowGaps gives the gaps of every enabled skill for a step whose tool table is callable;
// skills without gaps are left out. It does not count uses.
func (m *Module) WorkflowGaps(ctx context.Context, callable func(tool string) bool) (map[string][]Gap, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	states, err := m.states(ctx)
	if err != nil {
		return nil, fmt.Errorf("list enabled skills: %w", err)
	}
	result := make(map[string][]Gap)
	for name, e := range m.snapshot().skills {
		if !stateOf(states, name).Enabled {
			continue
		}
		_, own, unavailable := workflowToolNames(e, callable, !m.diagnosticDisabled)
		if gaps := skillGaps(name, own, unavailable); len(gaps) != 0 {
			result[name] = gaps
		}
	}
	return result, nil
}

func workflowToolNames(e entry, callable func(string) bool, diagnostics bool) (suggested, own, unavailable []string) {
	for _, tool := range e.Tools {
		own = append(own, tool.Name)
	}
	for _, tool := range catalogTools(e, diagnostics) {
		own = append(own, tool.nameForCall())
	}
	for _, tool := range e.Meta.Tools() {
		if callable(tool) {
			suggested = append(suggested, tool)
		} else {
			unavailable = append(unavailable, tool)
		}
	}
	return suggested, own, unavailable
}

func skillGaps(name string, own, unavailable []string) []Gap {
	var gaps []Gap
	if len(own) != 0 {
		gaps = append(gaps, Gap{Code: GapSkillTools, Params: map[string]any{"skill": name, "tools": own}})
	}
	if len(unavailable) != 0 {
		gaps = append(gaps, Gap{Code: GapSuggestedTools, Params: map[string]any{"skill": name, "tools": unavailable}})
	}
	return gaps
}

func (m *Module) workflowFileTool(e entry) agent.Tool {
	attachment := "本步骤技能「" + e.Meta.Name + "」的附带文件"
	return agent.Tool{
		Name:        readSkillFileTool,
		Category:    "技能",
		Tags:        []string{"技能附件", "skill", "attachment"},
		Brief:       "只读查看" + attachment + "。",
		Description: "只读查看" + attachment + "，返回文件内容。",
		Schema:      json.RawMessage(readSkillFileSchema),
		MinRole:     "viewer",
		Source:      "skill",
		ReadOnly:    true,
		Run: func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				File *string `json:"file"`
			}
			if err := json.Unmarshal(raw, &args); err != nil || args.File == nil {
				return agent.ToolResult{}, &agent.UserError{Message: "参数不对：需要 file，也就是附带文件的相对路径。"}
			}
			m.writeMu.Lock()
			defer m.writeMu.Unlock()
			return readSkillFile(e, *args.File)
		},
	}
}
