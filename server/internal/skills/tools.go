package skills

import (
	"cmp"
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
	LoadToolName        = "load_skill"
	SearchToolName      = "search_skills"
	maxListed           = 80 // skills named in the system prompt
	maxSuggestions      = 8  // names offered when a skill is not found
	compactOpsThreshold = 6  // catalog ops beyond this render as a compact name list after the body
	defaultSearchLimit  = 15
	maxSearchLimit      = 50
)

type catalogSnapshotKey struct{}

// WithCatalogSnapshot lets an investigation route using the enabled skills in its catalog.
func WithCatalogSnapshot(ctx context.Context, visit func(map[string]Meta)) context.Context {
	return context.WithValue(ctx, catalogSnapshotKey{}, visit)
}

const loadSkillSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "name": {"type": "string", "description": "技能名称，照系统提示词里「可用技能」清单或 search_skills 返回的写法。"},
    "file": {"type": "string", "description": "技能附带文件的相对路径，照加载技能时返回的「附带文件」清单里的写法；给了它就只返回这个文件的内容。"},
    "ops_detail": {"type": "boolean", "description": "为 true 时只返回本技能自带只读工具的完整说明和参数定义，不重复技能正文。"},
    "op": {"type": "string", "description": "可选，按操作名或关键字筛选本技能自带工具的完整说明和参数定义（不重复正文）。"}
  },
  "required": ["name"]
}`

const loadSkillDescription = "加载一个技能的全文。技能是针对一类问题写好的排查方法（适用场景、步骤、判断依据、后续建议），清单在系统提示词的「可用技能」里，也可用 search_skills 检索全部已启用技能。" +
	"何时用：觉得某个技能和当前问题相关时，先加载它，再参考里面的只读步骤。" +
	"参数：name 是清单里的技能名称。返回技能说明、正文和自带只读工具摘要（用 run_skill_tool 调用）；需要查看某项自带工具的完整参数定义时，传 op 或 ops_detail=true。" +
	"要阅读附带文件，把清单里的相对路径作为 file 参数传入。"

const searchSkillsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "关键字，按技能名、标题、分类、说明和适用组件匹配；留空则按分类或名称列出已启用技能。"},
    "category": {"type": "string", "description": "可选，只看这个分类下的技能（如 数据库、中间件、可观测性、容器）。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 50, "description": "最多返回多少条，默认 15。"}
  }
}`

const searchSkillsDescription = "按关键字或分类搜索全部已启用的技能（包括系统提示里未展开的技能），返回匹配的技能名称、分类和简述；找到后用 load_skill 加载正文。"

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
	tools, note := skillTools(ctx, c, nil,
		func(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			return loadSkill(ctx, c, nil, nil, raw, true, true, nil, nil)
		},
		func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			return searchSkills(c, nil, raw)
		},
	)
	// Without devices nothing can run: the definition is there so that a replayed recording of a
	// call is answered under the tool's real description, and any other call is told why not.
	if len(tools) != 0 && slices.ContainsFunc(slices.Collect(maps.Values(c.skills)), func(e entry) bool { return len(e.Tools) != 0 || len(catalogTools(e, true)) != 0 }) {
		tools = append(tools, runSkillToolDefinition(tools[0].Resident, func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{}, &agent.UserError{Message: "不适用：这次运行没有接入主机，不能执行技能工具。其他只读工具的可用性请分别核实。"}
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
	tools, note := skillTools(ctx, c, states, m.runLoadSkill, m.runSearchSkills)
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

func skillTools(ctx context.Context, c catalog, states map[string]state,
	runLoad func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error),
	runSearch func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error)) ([]agent.Tool, string) {
	names := enabledNames(c, states)
	if len(names) == 0 {
		return nil, ""
	}
	if visit, ok := ctx.Value(catalogSnapshotKey{}).(func(map[string]Meta)); ok {
		available := make(map[string]Meta, len(names))
		for _, name := range names {
			available[name] = c.skills[name].Meta
		}
		visit(available)
	}
	resident := []string{agent.RoleAssistant, agent.RoleInvestigation}
	load := agent.Tool{
		Name:        LoadToolName,
		Category:    "技能",
		Tags:        []string{"排查手册", "技能正文", "skill", "runbook"},
		Description: loadSkillDescription,
		Brief:       "按名称加载系统提示里列出的技能，返回它的步骤正文。",
		Resident:    resident,
		Schema:      json.RawMessage(loadSkillSchema),
		MinRole:     "viewer",
		Source:      "skill",
		ReadOnly:    true,
		TurnState:   agent.TurnStateSets,
		Run:         runLoad,
	}
	search := agent.Tool{
		Name:        SearchToolName,
		Category:    "技能",
		Tags:        []string{"搜索技能", "排查手册", "skill", "search"},
		Description: searchSkillsDescription,
		Brief:       "按关键字或分类搜索全部已启用技能，找到后用 load_skill 加载。",
		Resident:    resident,
		Schema:      json.RawMessage(searchSkillsSchema),
		MinRole:     "viewer",
		Source:      "skill",
		ReadOnly:    true,
		Run:         runSearch,
	}
	return []agent.Tool{load, search}, catalogNote(c, names)
}

func catalogNote(c catalog, names []string) string {
	var note strings.Builder
	note.WriteString(agent.SkillCatalogHeading)
	for _, name := range names[:min(len(names), maxListed)] {
		fmt.Fprintf(&note, "\n- %s：%s", name, oneLine(c.skills[name].Meta.Description))
	}
	if overflow := len(names) - maxListed; overflow > 0 {
		fmt.Fprintf(&note, "\n（还有 %d 个已启用技能未展开，可用 search_skills 按关键字搜索全部技能，或按名称用 load_skill 加载）", overflow)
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

func (m *Module) runSearchSkills(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	states, err := m.states(ctx)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("search enabled skills: %w", err)
	}
	return searchSkills(m.snapshot(), states, raw)
}

func searchSkills(c catalog, states map[string]state, raw json.RawMessage) (agent.ToolResult, error) {
	var args struct {
		Query    string `json:"query"`
		Category string `json:"category"`
		Limit    int    `json:"limit"`
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return agent.ToolResult{}, &agent.UserError{Message: "参数不对：query、category 应为字符串，limit 应为正整数。"}
		}
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	limit = min(limit, maxSearchLimit)
	query := strings.TrimSpace(args.Query)
	category := strings.TrimSpace(args.Category)
	terms := strings.Fields(strings.ToLower(query))

	type scored struct {
		name  string
		entry entry
		score int
	}
	names := enabledNames(c, states)
	var hits []scored
	for _, name := range names {
		e := c.skills[name]
		if category != "" && !strings.EqualFold(strings.TrimSpace(e.Meta.Category()), category) {
			continue
		}
		if len(terms) == 0 {
			hits = append(hits, scored{name: name, entry: e, score: 1})
			continue
		}
		if score := scoreSkillMatch(e, terms); score > 0 {
			hits = append(hits, scored{name: name, entry: e, score: score})
		}
	}
	slices.SortFunc(hits, func(a, b scored) int {
		if d := cmp.Compare(b.score, a.score); d != 0 {
			return d
		}
		return cmp.Compare(a.name, b.name)
	})
	if len(hits) == 0 {
		var categories []string
		for _, name := range names {
			if cat := strings.TrimSpace(c.skills[name].Meta.Category()); cat != "" && !slices.Contains(categories, cat) {
				categories = append(categories, cat)
			}
		}
		slices.Sort(categories)
		msg := fmt.Sprintf("没有匹配到已启用技能（当前共 %d 个已启用技能）。", len(names))
		if len(categories) > 0 {
			msg += "可用分类：" + strings.Join(categories, "、") + "。"
		}
		return agent.ToolResult{Content: msg, Summary: "搜索技能：无命中"}, nil
	}
	shown := hits[:min(len(hits), limit)]
	var out strings.Builder
	fmt.Fprintf(&out, "命中 %d 个已启用技能（共 %d 个，展示前 %d 个；需要时用 load_skill 加载正文）：", len(hits), len(names), len(shown))
	for _, h := range shown {
		meta := h.entry.Meta
		cat := strings.TrimSpace(meta.Category())
		if cat != "" {
			fmt.Fprintf(&out, "\n- %s（%s）：%s", h.name, cat, oneLine(meta.Description))
		} else {
			fmt.Fprintf(&out, "\n- %s：%s", h.name, oneLine(meta.Description))
		}
	}
	return agent.ToolResult{Content: out.String(), Summary: fmt.Sprintf("搜索技能：命中 %d 个", len(hits))}, nil
}

func scoreSkillMatch(e entry, terms []string) int {
	name := strings.ToLower(e.Meta.Name)
	var titleParts []string
	for _, t := range e.Meta.titles() {
		titleParts = append(titleParts, strings.ToLower(t))
	}
	titles := strings.Join(titleParts, " ")
	cat := strings.ToLower(e.Meta.Category())
	compat := strings.ToLower(e.Meta.Compatibility)
	desc := strings.ToLower(strings.Join([]string{
		e.Meta.Description,
		e.Meta.Metadata["description.en"],
		e.Meta.Metadata["description.zh-TW"],
		e.Meta.Metadata["picus-alerts"],
		e.Meta.Metadata[metaTools],
	}, " "))
	total := 0
	for _, term := range terms {
		termScore := 0
		switch {
		case name == term:
			termScore = 100
		case strings.Contains(name, term):
			termScore = 40
		case strings.Contains(titles, term):
			termScore = 30
		case strings.Contains(compat, term) || strings.Contains(cat, term):
			termScore = 20
		case strings.Contains(desc, term):
			termScore = 10
		}
		if termScore == 0 {
			return 0
		}
		total += termScore
	}
	return total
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
		Name      string  `json:"name"`
		File      *string `json:"file"`
		OpsDetail bool    `json:"ops_detail"`
		Op        string  `json:"op"`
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
	if showTools {
		enabledTools = append(enabledTools, catalogTools(e, diagnostics)...)
	}
	if args.OpsDetail || strings.TrimSpace(args.Op) != "" {
		return renderOpsDetail(name, enabledTools, strings.TrimSpace(args.Op)), nil
	}
	if count != nil {
		count(ctx, name)
	}
	content := renderForModel(e, enabledTools)
	compatible, _ := ParseCompatibility(e.Meta.Compatibility)
	if notices := loadVersionNotices(ctx, compatible, inventory); len(notices) > 0 {
		content += "\n\n" + strings.Join(notices, "\n")
	}
	return agent.ToolResult{Content: content, Summary: "加载技能：" + name}, nil
}

func renderOpsDetail(skillName string, tools []declaredTool, filter string) agent.ToolResult {
	if len(tools) == 0 {
		return agent.ToolResult{Content: fmt.Sprintf("技能「%s」没有可用的自带只读工具。", skillName), Summary: "查看技能工具：" + skillName}
	}
	needle := strings.ToLower(filter)
	var matched []declaredTool
	for _, t := range tools {
		if needle == "" || strings.Contains(strings.ToLower(t.nameForCall()), needle) ||
			strings.Contains(strings.ToLower(t.Title), needle) || strings.Contains(strings.ToLower(t.Description), needle) {
			matched = append(matched, t)
		}
	}
	if len(matched) == 0 {
		names := make([]string, 0, len(tools))
		for _, t := range tools {
			names = append(names, t.nameForCall())
		}
		return agent.ToolResult{
			Content: fmt.Sprintf("技能「%s」没有匹配「%s」的自带工具。可用操作：%s。", skillName, filter, strings.Join(names, "、")),
			Summary: "查看技能工具：无匹配",
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "技能：%s 自带工具详情（共 %d/%d 个；用 run_skill_tool 调用，skill 填本技能名）：\n", skillName, len(matched), len(tools))
	for _, t := range matched {
		writeDetailedTool(&out, t)
	}
	return agent.ToolResult{Content: strings.TrimRight(out.String(), "\n"), Summary: fmt.Sprintf("查看技能工具：%s（%d 个）", skillName, len(matched))}
}

func writeDetailedTool(out *strings.Builder, t declaredTool) {
	label := t.nameForCall()
	if t.Op != nil && t.Title != "" {
		label += "（" + oneLine(t.Title) + "）"
	}
	fmt.Fprintf(out, "- %s：%s\n  %s\n", label, oneLine(t.Description), toolParamLine(t.Params))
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
	if options.downgrade != "" {
		out.WriteString(options.downgrade + "\n")
	}
	out.WriteString("\n")
	out.WriteString(e.Body)
	if tools := options.ownTools; len(tools) > 0 {
		out.WriteString("\n\n自带工具（只读，在目标主机上执行；用 run_skill_tool 调用，skill 填本技能名）：\n")
		var custom, ops []declaredTool
		for _, t := range tools {
			if t.Op == nil && t.Diagnostic == nil {
				custom = append(custom, t)
			} else {
				ops = append(ops, t)
			}
		}
		for _, t := range custom {
			writeDetailedTool(&out, t)
		}
		if len(ops) <= compactOpsThreshold {
			for _, t := range ops {
				writeDetailedTool(&out, t)
			}
		} else {
			labels := make([]string, 0, len(ops))
			for _, t := range ops {
				label := t.nameForCall()
				if t.Title != "" {
					label += "（" + oneLine(t.Title) + "）"
				}
				labels = append(labels, label)
			}
			fmt.Fprintf(&out, "- 内置操作（%d 个）：%s\n", len(ops), strings.Join(labels, "、"))
			fmt.Fprintf(&out, "（查看具体操作的参数与说明：调用 load_skill 并传 name=%q 和 op=\"操作名\"，或 ops_detail=true）", name)
		}
	}
	return strings.TrimRight(out.String(), "\n")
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
