package skills

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
)

func TestForWorkflowRendersCallableToolsAndGaps(t *testing.T) {
	setup(t)
	const name = "redis-check"
	const file = "references/notes.md"
	const notes = "先查看复制状态"
	put(t, testUser, name+"/SKILL.md", skillMD(name,
		"query_promql\n---", "query_promql get_topology\n---",
		"测试技能", "复制状态（Redis）"))
	put(t, testUser, name+"/tools.yaml", commandToolYAML)
	put(t, testUser, name+"/"+file, notes)
	put(t, testBuiltin, "plain/SKILL.md", skillMD("plain"))
	reload(t)

	ctx := context.Background()
	callable := func(tool string) bool { return tool == "query_promql" }
	skill, err := testModule.ForWorkflow(ctx, " 复制状态(Redis) ", callable)
	if err != nil {
		t.Fatal(err)
	}
	for _, unexpected := range []string{"run_skill_tool", "load_skill", "自带工具"} {
		if strings.Contains(skill.Text, unexpected) {
			t.Errorf("text mentions %q: %q", unexpected, skill.Text)
		}
	}
	_, suggestion, _ := strings.Cut(skill.Text, "建议使用的工具：")
	suggested, _, _ := strings.Cut(suggestion, "（")
	if suggested != "query_promql" {
		t.Errorf("suggested tools = %q, want only query_promql", suggested)
	}
	if want := "附带文件：" + file + "、tools.yaml（需要时用 read_skill_file 读取）"; !strings.Contains(skill.Text, want) {
		t.Errorf("text missing attachment line %q: %q", want, skill.Text)
	}

	if len(skill.Tools) != 1 {
		t.Fatalf("tools = %+v, want one attachment tool", skill.Tools)
	}
	tool := skill.Tools[0]
	if tool.Name != "read_skill_file" || !tool.ReadOnly || tool.TurnState != "" ||
		tool.MinRole != "viewer" || tool.Source != "skill" || tool.Resident != nil {
		t.Fatalf("attachment tool = %+v", tool)
	}
	_, attachmentHint, _ := strings.Cut(skill.Text, "（需要时用 ")
	reader, _, _ := strings.Cut(attachmentHint, " 读取）")
	for _, name := range append(strings.Split(suggested, "、"), reader) {
		if !callable(name) && name != tool.Name {
			t.Errorf("text recommends a tool the step cannot call: %q", name)
		}
	}
	read := func(file string) (agent.ToolResult, error) {
		raw, _ := json.Marshal(map[string]string{"file": file})
		return tool.Run(ctx, auth.User{Role: "viewer"}, raw)
	}
	result, err := read(file)
	if want := "技能：" + name + "\n文件：" + file + "\n\n" + notes; err != nil || result.Content != want || result.Summary != "读取技能文件："+file {
		t.Fatalf("read = %+v, %v, want content %q", result, err, want)
	}
	for _, file := range []string{"../x", "SKILL.md", "references/missing.md"} {
		var userErr *agent.UserError
		if _, err := read(file); !errors.As(err, &userErr) {
			t.Errorf("read %q: %v, want UserError", file, err)
		}
	}

	wantGaps := []Gap{
		{Code: GapSkillTools, Params: map[string]any{"skill": name, "tools": []string{"info"}}},
		{Code: GapSuggestedTools, Params: map[string]any{"skill": name, "tools": []string{"get_topology"}}},
	}
	if !reflect.DeepEqual(skill.Gaps, wantGaps) {
		t.Fatalf("gaps = %+v, want %+v", skill.Gaps, wantGaps)
	}
	_, downgrade, _ := strings.Cut(skill.Text, "本步骤调用不了：")
	downgrade, _, _ = strings.Cut(downgrade, "\n")
	names, instruction, _ := strings.Cut(downgrade, "。")
	var gapTools []string
	for _, gap := range skill.Gaps {
		gapTools = append(gapTools, gap.Params["tools"].([]string)...)
	}
	if !slices.Equal(strings.Split(names, "、"), gapTools) || instruction != "正文里用到它们的步骤跳过，并在分析里写明没有执行。" {
		t.Errorf("downgrade = %q, want tools %v and skip instruction", downgrade, gapTools)
	}

	got, err := testModule.WorkflowGaps(ctx, callable)
	if want := map[string][]Gap{name: skill.Gaps}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("catalog gaps = %+v, %v, want %+v", got, err, want)
	}
	if got := listed(t)[name].Uses; got != 1 {
		t.Errorf("uses = %d, want one use for the workflow load", got)
	}
}

func TestForWorkflowPlainTextMatchesLoadSkill(t *testing.T) {
	setup(t)
	const name = "plain"
	put(t, testBuiltin, name+"/SKILL.md", skillMD(name))
	reload(t)

	ctx := context.Background()
	skill, err := testModule.ForWorkflow(ctx, name, func(tool string) bool { return tool == "query_promql" })
	if err != nil {
		t.Fatal(err)
	}
	if len(skill.Tools) != 0 || len(skill.Gaps) != 0 {
		t.Fatalf("plain skill has tools or gaps: %+v", skill)
	}
	tools, _, err := testModule.Tools(ctx)
	if err != nil || len(tools) != 2 || tools[0].Name != "load_skill" || tools[1].Name != SearchToolName {
		t.Fatalf("tools = %+v, %v, want load_skill and search_skills", tools, err)
	}
	raw, _ := json.Marshal(map[string]string{"name": name})
	loaded, err := tools[0].Run(ctx, auth.User{Role: "viewer"}, raw)
	if err != nil || skill.Text != loaded.Content {
		t.Errorf("workflow text = %q, load_skill content = %q, error = %v", skill.Text, loaded.Content, err)
	}
}

func TestForWorkflowUnavailable(t *testing.T) {
	setup(t)
	put(t, testBuiltin, "off/SKILL.md", skillMD("off"))
	reload(t)
	do[Skill](t, 200, "admin", "POST", "/api/v1/skills/off/disable", nil)

	ctx := context.Background()
	callable := func(string) bool { return false }
	for _, name := range []string{"off", "missing"} {
		if _, err := testModule.ForWorkflow(ctx, name, callable); !errors.Is(err, ErrUnavailable) {
			t.Errorf("ForWorkflow(%q) = %v, want ErrUnavailable", name, err)
		}
	}
	if gaps, err := testModule.WorkflowGaps(ctx, callable); err != nil || len(gaps) != 0 {
		t.Errorf("catalog gaps = %+v, %v, want no entries", gaps, err)
	}
}
