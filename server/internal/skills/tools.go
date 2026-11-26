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
	"picus/internal/skilltool"
)

const (
	LoadToolName   = "load_skill"
	maxListed      = 40 // skills named in the system prompt
	catalogFull    = 12 // individual entries in an investigation, including the matched family's entries
	maxSuggestions = 8  // names offered when a skill is not found
)

type catalogOrderKey struct{}

// WithCatalogOrder lets an investigation put a family first using the same enabled skills the
// source uses to build its catalog. The returned names get full descriptions in the given order.
func WithCatalogOrder(ctx context.Context, order func(map[string]Meta) []string) context.Context {
	return context.WithValue(ctx, catalogOrderKey{}, order)
}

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
	"参数：name 是清单里的技能名称。返回技能的说明、建议使用的工具和正文；技能自带的只读工具列在返回里，用 run_skill_tool 调用；其余步骤用你已有的工具。" +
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

func (c catalog) Tools(ctx context.Context) ([]agent.Tool, string, error) {
	tools, note := skillTools(ctx, c, nil, func(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		return loadSkill(ctx, c, nil, nil, raw, true, true, nil, nil)
	})
	// Without devices nothing can run: the definition is there so that a replayed recording of a
	// call is answered under the tool's real description, and any other call is told why not.
	if len(tools) != 0 && slices.ContainsFunc(slices.Collect(maps.Values(c.skills)), func(e entry) bool { return len(e.Tools) != 0 || len(catalogTools(e, true)) != 0 }) {
		tools = append(tools, runSkillToolDefinition(tools[0].Resident, func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{}, &agent.UserError{Message: "不适用：这次运行没有接入主机，不能执行技能工具。请用指标和日志继续。"}
		}))
	}
	return tools, note, nil
}

// Tools implements agent.Source with the currently enabled skills.
func (m *Module) Tools(ctx context.Context) ([]agent.Tool, string, error) {
	c := m.snapshot()
	states, err := m.states(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("list enabled skills: %w", err)
	}
	tools, note := skillTools(ctx, c, states, m.runLoadSkill)
	if len(tools) == 0 || !m.toolsEnabled || m.hosts == nil {
		return tools, note, nil
	}
	for name, e := range c.skills {
		if stateOf(states, name).Enabled && len(catalogTools(e, !m.diagnosticDisabled)) != 0 {
			return append(tools, m.skillToolRunner(tools[0].Resident)), note, nil
		}
	}
	toolStates, err := m.toolStates(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("list enabled skill tools: %w", err)
	}
	for name, e := range c.skills {
		if !stateOf(states, name).Enabled {
			continue
		}
		for _, t := range e.Tools {
			s, recorded := toolStates[e.source+"/"+name+"/"+t.Name]
			if enabled, _ := toolEnabled(e.source, t, s, recorded); enabled {
				return append(tools, m.skillToolRunner(tools[0].Resident)), note, nil
			}
		}
	}
	return tools, note, nil
}

func skillTools(ctx context.Context, c catalog, states map[string]state, run func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error)) ([]agent.Tool, string) {
	names := enabledNames(c, states)
	if len(names) == 0 {
		return nil, ""
	}
	tool := agent.Tool{
		Name:        LoadToolName,
		Category:    "技能",
		Tags:        []string{"排查手册", "技能正文", "skill", "runbook"},
		Description: loadSkillDescription,
		Brief:       "按名称加载系统提示里列出的技能，返回它的步骤正文。",
		Resident:    []string{agent.RoleAssistant, agent.RoleInvestigation},
		Schema:      json.RawMessage(loadSkillSchema),
		MinRole:     "viewer",
		Source:      "skill",
		ReadOnly:    true,
		TurnState:   agent.TurnStateSets,
		Run:         run,
	}
	return []agent.Tool{tool}, catalogNote(ctx, c, names)
}

func catalogNote(ctx context.Context, c catalog, names []string) string {
	var note strings.Builder
	note.WriteString(agent.SkillCatalogHeading)
	order, routed := ctx.Value(catalogOrderKey{}).(func(map[string]Meta) []string)
	if !routed {
		for i, name := range names {
			if i == maxListed {
				fmt.Fprintf(&note, "\n（还有 %d 个技能没有列出，可以按名称用 load_skill 加载）", len(names)-maxListed)
				break
			}
			fmt.Fprintf(&note, "\n- %s：%s", name, oneLine(c.skills[name].Meta.Description))
		}
		return note.String()
	}
	available := make(map[string]Meta, len(names))
	for _, name := range names {
		available[name] = c.skills[name].Meta
	}
	listed := make(map[string]bool)
	for _, name := range order(available) {
		if meta, ok := available[name]; ok && !listed[name] {
			fmt.Fprintf(&note, "\n- %s：%s", name, oneLine(meta.Description))
			listed[name] = true
		}
	}
	var other []string
	for _, name := range names {
		if !listed[name] {
			other = append(other, name)
		}
	}
	individual := min(len(other), max(0, catalogFull-len(listed)))
	for _, name := range other[:individual] {
		fmt.Fprintf(&note, "\n- %s", name)
	}
	if overflow := other[individual:]; len(overflow) > 0 {
		fmt.Fprintf(&note, "\n另有 %d 个：%s", len(overflow), strings.Join(overflow, "、"))
	}
	return note.String()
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
	inventory, _ := m.hosts.(deviceInventory)
	return loadSkill(ctx, m.snapshot(), states, m.toolStates, raw, m.toolsEnabled && m.hosts != nil,
		!m.diagnosticDisabled, inventory, func(ctx context.Context, name string) {
			m.countUse(ctx, name)
			m.rememberLoaded(ctx, name)
		})
}

func loadSkill(ctx context.Context, c catalog, states map[string]state, readToolStates func(context.Context) (map[string]toolState, error), raw json.RawMessage, showTools, diagnostics bool, inventory deviceInventory, count func(context.Context, string)) (agent.ToolResult, error) {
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
		return readSkillFile(e, *args.File)
	}
	var enabledTools []declaredTool
	if showTools && len(e.Tools) != 0 {
		var toolStates map[string]toolState
		if readToolStates != nil {
			var err error
			toolStates, err = readToolStates(ctx)
			if err != nil {
				return agent.ToolResult{}, fmt.Errorf("list enabled skill tools: %w", err)
			}
		}
		for _, t := range e.Tools {
			s, recorded := toolStates[e.source+"/"+name+"/"+t.Name]
			if enabled, _ := toolEnabled(e.source, t, s, recorded); enabled {
				enabledTools = append(enabledTools, t)
			}
		}
	}
	if count != nil {
		count(ctx, name)
	}
	if showTools {
		enabledTools = append(enabledTools, catalogTools(e, diagnostics)...)
	}
	content := renderForModel(e, enabledTools)
	compatible, _ := ParseCompatibility(e.Meta.Compatibility)
	if notices := loadVersionNotices(ctx, compatible, inventory); len(notices) > 0 {
		content += "\n\n" + strings.Join(notices, "\n")
	}
	return agent.ToolResult{Content: content, Summary: "加载技能：" + name}, nil
}

func readSkillFile(e entry, file string) (agent.ToolResult, error) {
	file = path.Clean(file)
	if len(e.Files) == 0 {
		return agent.ToolResult{}, &agent.UserError{Message: "这个技能没有附带文件。"}
	}
	if !slices.Contains(e.Files, file) {
		return agent.ToolResult{}, &agent.UserError{Message: "找不到这个附带文件。可用文件有：" + strings.Join(e.Files, "、") + "。"}
	}
	content, err := readAttachment(e.path, file, maxReadBytes)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if len(content) > maxReadBytes {
		return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("技能附带文件不能超过 %d KB。", maxReadBytes>>10)}
	}
	if !utf8.Valid(content) {
		return agent.ToolResult{}, &agent.UserError{Message: "技能附带文件不是 UTF-8 文本。"}
	}
	return agent.ToolResult{
		Content: fmt.Sprintf("技能：%s\n文件：%s\n\n%s", e.Meta.Name, file, content),
		Summary: "读取技能文件：" + file,
	}, nil
}

func renderForModel(e entry, tools []declaredTool) string {
	return renderSkillForModel(e, skillRenderOptions{
		suggestedTools: e.Meta.Tools(),
		attachmentHint: "需要时用 load_skill 的 file 参数读取",
		ownTools:       tools,
	})
}

type skillRenderOptions struct {
	suggestedTools []string
	attachmentHint string
	ownTools       []declaredTool
	downgrade      string
}

func renderSkillForModel(e entry, options skillRenderOptions) string {
	var out strings.Builder
	name := e.Meta.Name
	fmt.Fprintf(&out, "技能：%s", name)
	if title := e.Meta.Title(""); title != name {
		fmt.Fprintf(&out, "（%s）", title)
	}
	fmt.Fprintf(&out, "\n说明：%s\n", e.Meta.Description)
	if tools := options.suggestedTools; len(tools) > 0 {
		fmt.Fprintf(&out, "建议使用的工具：%s（只是建议，实际可用的工具以本次运行的工具表为准）\n", strings.Join(tools, "、"))
	}
	if len(e.Files) > 0 {
		fmt.Fprintf(&out, "附带文件：%s（%s）\n", strings.Join(e.Files, "、"), options.attachmentHint)
	}
	if tools := options.ownTools; len(tools) > 0 {
		out.WriteString("自带工具（只读，在目标主机上执行；用 run_skill_tool 调用，skill 填本技能名）：\n")
		for _, t := range tools {
			label := t.nameForCall()
			if t.Op != nil && t.Title != "" {
				label += "（" + oneLine(t.Title) + "）"
			}
			fmt.Fprintf(&out, "- %s：%s\n  %s\n", label, oneLine(t.Description), toolParamLine(t.Params))
		}
	}
	if options.downgrade != "" {
		out.WriteString(options.downgrade + "\n")
	}
	out.WriteString("\n")
	out.WriteString(e.Body)
	return out.String()
}

func toolParamLine(params []skilltool.Param) string {
	if len(params) == 0 {
		return "参数：无"
	}
	var out strings.Builder
	out.WriteString("参数：")
	for i, p := range params {
		if i > 0 {
			out.WriteString("；")
		}
		fmt.Fprintf(&out, "%s（%s", p.Name, p.Type)
		if p.Required {
			out.WriteString("，必填")
		}
		switch p.Type {
		case skilltool.TypeInt:
			fmt.Fprintf(&out, "，%d–%d", p.Min, p.Max)
		case skilltool.TypeEnum:
			fmt.Fprintf(&out, "，取值 %s", strings.Join(p.Values, "|"))
		}
		if p.Default != "" {
			fmt.Fprintf(&out, "，默认 %s", oneLine(p.Default))
		}
		fmt.Fprintf(&out, "）%s", oneLine(p.Description))
	}
	return out.String()
}

// readAttachment returns up to limit+1 bytes so the caller can detect a file over its limit.
func readAttachment(dir, file string, limit int) ([]byte, error) {
	unreadable := &agent.UserError{Message: "读不到技能附带文件「" + file + "」。"}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, unreadable
	}
	defer root.Close()
	rel := filepath.FromSlash(file)
	info, err := root.Stat(rel)
	if err != nil {
		return nil, unreadable
	}
	if !info.Mode().IsRegular() {
		return nil, &agent.UserError{Message: "技能附带文件不是普通文件。"}
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, unreadable
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, unreadable
	}
	return data, nil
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
