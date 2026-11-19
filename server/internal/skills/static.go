package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

// Builtin is the built-in skills as a tool source that needs no database: the catalog for the
// system prompt and load_skill answering from the embedded files, as an evaluation has them.
func Builtin() (agent.Source, error) {
	items, err := loadBuiltins(embeddedBuiltins())
	if err != nil {
		return nil, err
	}
	return builtinSource(items), nil
}

type builtinSource []Input

func (items builtinSource) Tools(context.Context) ([]agent.Tool, string, error) {
	var note strings.Builder
	note.WriteString(agent.SkillCatalogHeading)
	for i, s := range items {
		if i == maxListed {
			fmt.Fprintf(&note, "\n（还有 %d 个技能没有列出，可以按名称用 load_skill 加载）", len(items)-maxListed)
			break
		}
		fmt.Fprintf(&note, "\n- %s：%s", s.Name, oneLine(s.Description))
	}
	tool := agent.Tool{
		Name:        loadSkillTool,
		Description: loadSkillDescription,
		Brief:       "按名称加载系统提示里列出的技能，返回它的步骤正文。",
		Resident:    []string{agent.RoleAssistant, agent.RoleInvestigation},
		Schema:      json.RawMessage(loadSkillSchema),
		MinRole:     "viewer",
		Source:      "skill",
		ReadOnly:    true,
		Run: func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Name) == "" {
				return agent.ToolResult{}, &agent.UserError{Message: "参数不对：需要 name，也就是技能的名称。"}
			}
			name := foldName(args.Name)
			for _, s := range items {
				if foldName(s.Name) != name {
					continue
				}
				var out strings.Builder
				fmt.Fprintf(&out, "技能：%s\n说明：%s\n", s.Name, s.Description)
				if len(s.Tools) > 0 {
					fmt.Fprintf(&out, "建议使用的工具：%s（只是建议，实际可用的工具以本次运行的工具表为准）\n", strings.Join(s.Tools, "、"))
				}
				out.WriteString("\n" + s.Instructions)
				return agent.ToolResult{Content: out.String(), Summary: "加载技能：" + s.Name}, nil
			}
			var similar, rest []string
			for _, s := range items {
				other := foldName(s.Name)
				if strings.Contains(other, name) || strings.Contains(name, other) {
					similar = append(similar, s.Name)
				} else {
					rest = append(rest, s.Name)
				}
			}
			names := append(similar, rest...)
			if len(names) > maxSuggestions {
				names = names[:maxSuggestions]
			}
			problem := fmt.Sprintf("没有名为「%s」的技能。", strings.TrimSpace(args.Name))
			return agent.ToolResult{}, &agent.UserError{Message: problem + "可用的技能有：" + strings.Join(names, "、") + "。请照清单里的名称再试。"}
		},
	}
	return []agent.Tool{tool}, note.String(), nil
}
