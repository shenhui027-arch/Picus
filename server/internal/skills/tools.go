package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	loadSkillTool  = "load_skill"
	maxListed      = 40 // skills named in the system prompt
	maxSuggestions = 8  // names offered when a skill is not found
)

const loadSkillSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "name": {"type": "string", "description": "技能名称，照系统提示词里「可用技能」清单里的写法。"},
    "file": {"type": "string", "description": "技能附带文件的相对路径，照加载技能时返回的「附带文件」清单里的写法；给了它就只返回这个文件的内容。"}
  },
  "required": ["name"]
}`

const loadSkillDescription = "加载一个技能的全文。技能是针对一类问题写好的排查方法（适用场景、步骤、判断依据、后续建议），清单在系统提示词的「可用技能」里。" +
	"何时用：觉得某个技能和当前问题相关时，先加载它，再参考里面的只读步骤。" +
	"参数：name 是清单里的技能名称。返回技能的说明、建议使用的工具和正文；加载技能不会增加可用的工具，步骤里要用的仍是你已有的工具。" +
	"要阅读附带文件，把清单里的相对路径作为 file 参数传入。"

// Static loads skills once as a tool source with every skill enabled and no database.
func Static(dirs ...Dir) (agent.Source, error) {
	c, err := scan(dirs, Checker{})
	if err != nil {
		return nil, err
	}
	if len(c.problems) != 0 {
		return nil, fmt.Errorf("无法加载技能：%s", strings.Join(c.problems, "\n"))
	}
	if len(c.skills) == 0 {
		return nil, fmt.Errorf("没有找到技能")
	}
	return c, nil
}

func (c catalog) Tools(context.Context) ([]agent.Tool, string, error) {
	tools, note := skillTools(c, nil, func(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		return loadSkill(ctx, c, nil, raw, nil)
	})
	return tools, note, nil
}

// Tools implements agent.Source with the currently enabled skills.
func (m *Module) Tools(ctx context.Context) ([]agent.Tool, string, error) {
	c := m.snapshot()
	states, err := m.states(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("list enabled skills: %w", err)
	}
	tools, note := skillTools(c, states, m.runLoadSkill)
	return tools, note, nil
}

func skillTools(c catalog, states map[string]state, run func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error)) ([]agent.Tool, string) {
	names := enabledNames(c, states)
	if len(names) == 0 {
		return nil, ""
	}
	var note strings.Builder
	note.WriteString(agent.SkillCatalogHeading)
	for i, name := range names {
		if i == maxListed {
			fmt.Fprintf(&note, "\n（还有 %d 个技能没有列出，可以按名称用 load_skill 加载）", len(names)-maxListed)
			break
		}
		fmt.Fprintf(&note, "\n- %s：%s", name, oneLine(c.skills[name].Meta.Description))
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
		Run:         run,
	}
	return []agent.Tool{tool}, note.String()
}

func enabledNames(c catalog, states map[string]state) []string {
	var names []string
	for name := range c.skills {
		if stateOf(states, name).Enabled {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// foldName accepts both styles of parentheses in a title.
func foldName(s string) string {
	return strings.NewReplacer("（", "(", "）", ")").Replace(strings.TrimSpace(s))
}

func findSkill(c catalog, folded string) (entry, bool) {
	if e, ok := c.skills[folded]; ok {
		return e, true
	}
	for _, name := range slices.Sorted(maps.Keys(c.skills)) {
		e := c.skills[name]
		for _, title := range e.Meta.titles() {
			if foldName(title) == folded {
				return e, true
			}
		}
	}
	return entry{}, false
}

func (m *Module) runLoadSkill(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	states, err := m.states(ctx)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("find skill: %w", err)
	}
	return loadSkill(ctx, m.snapshot(), states, raw, m.countUse)
}

func loadSkill(ctx context.Context, c catalog, states map[string]state, raw json.RawMessage, count func(context.Context, string)) (agent.ToolResult, error) {
	var args struct {
		Name string  `json:"name"`
		File *string `json:"file"`
	}
	if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Name) == "" {
		return agent.ToolResult{}, &agent.UserError{Message: "参数不对：需要 name，也就是技能的名称。"}
	}
	folded := foldName(args.Name)
	e, found := findSkill(c, folded)
	name := e.Meta.Name
	if !found || !stateOf(states, name).Enabled {
		return agent.ToolResult{}, notAvailable(c, states, strings.TrimSpace(args.Name), folded, found)
	}
	if args.File != nil {
		file := path.Clean(*args.File)
		content, err := readAttachment(e, file)
		if err != nil {
			return agent.ToolResult{}, err
		}
		return agent.ToolResult{
			Content: fmt.Sprintf("技能：%s\n文件：%s\n\n%s", name, file, content),
			Summary: "读取技能文件：" + file,
		}, nil
	}
	if count != nil {
		count(ctx, name)
	}
	return agent.ToolResult{Content: renderForModel(e), Summary: "加载技能：" + name}, nil
}

func renderForModel(e entry) string {
	var out strings.Builder
	name := e.Meta.Name
	fmt.Fprintf(&out, "技能：%s", name)
	if title := e.Meta.Title(""); title != name {
		fmt.Fprintf(&out, "（%s）", title)
	}
	fmt.Fprintf(&out, "\n说明：%s\n", e.Meta.Description)
	if tools := e.Meta.Tools(); len(tools) > 0 {
		fmt.Fprintf(&out, "建议使用的工具：%s（只是建议，实际可用的工具以本次运行的工具表为准）\n", strings.Join(tools, "、"))
	}
	if len(e.Files) > 0 {
		fmt.Fprintf(&out, "附带文件：%s（需要时用 load_skill 的 file 参数读取；脚本只能阅读，不会被执行）\n", strings.Join(e.Files, "、"))
	}
	out.WriteString("\n")
	out.WriteString(e.Body)
	return out.String()
}

func readAttachment(e entry, file string) (string, error) {
	if !slices.Contains(e.Files, file) {
		if len(e.Files) == 0 {
			return "", &agent.UserError{Message: "这个技能没有附带文件。"}
		}
		return "", &agent.UserError{Message: "找不到这个附带文件。可用文件有：" + strings.Join(e.Files, "、") + "。"}
	}
	unreadable := &agent.UserError{Message: "读不到技能附带文件「" + file + "」。"}
	root, err := os.OpenRoot(e.path)
	if err != nil {
		return "", unreadable
	}
	defer root.Close()
	rel := filepath.FromSlash(file)
	info, err := root.Stat(rel)
	if err != nil {
		return "", unreadable
	}
	if !info.Mode().IsRegular() {
		return "", &agent.UserError{Message: "技能附带文件不是普通文件。"}
	}
	tooLarge := &agent.UserError{Message: fmt.Sprintf("技能附带文件不能超过 %d KB。", maxReadBytes>>10)}
	if info.Size() > maxReadBytes {
		return "", tooLarge
	}
	f, err := root.Open(rel)
	if err != nil {
		return "", unreadable
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	if err != nil {
		return "", unreadable
	}
	if len(data) > maxReadBytes {
		return "", tooLarge
	}
	if !utf8.Valid(data) {
		return "", &agent.UserError{Message: "技能附带文件不是 UTF-8 文本。"}
	}
	return string(data), nil
}

// notAvailable tells the model which skills it may ask for instead.
func notAvailable(c catalog, states map[string]state, shown, folded string, disabled bool) error {
	isSimilar := func(candidate string) bool {
		other := foldName(candidate)
		return strings.Contains(other, folded) || strings.Contains(folded, other)
	}
	var similar, rest []string
	for _, name := range enabledNames(c, states) {
		if isSimilar(name) || slices.ContainsFunc(c.skills[name].Meta.titles(), isSimilar) {
			similar = append(similar, name)
		} else {
			rest = append(rest, name)
		}
	}
	names := append(similar, rest...)
	if len(names) > maxSuggestions {
		names = names[:maxSuggestions]
	}
	problem := fmt.Sprintf("没有名为「%s」的技能。", shown)
	if disabled {
		problem = fmt.Sprintf("技能「%s」已停用，不能加载。", shown)
	}
	if len(names) == 0 {
		return &agent.UserError{Message: problem + "目前没有已启用的技能。"}
	}
	return &agent.UserError{Message: problem + "可用的技能有：" + strings.Join(names, "、") + "。请照清单里的名称再试。"}
}
