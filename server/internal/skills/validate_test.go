package skills

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// shippedDir is the built-in skills directory of the repository, as the image ships it.
const shippedDir = "../../skills"

// platformTools are the tools a skill may name.
var platformTools = []string{
	"query_promql", "query_logql", "query_traces", "get_trace", "get_service_overview",
	"query_devices", "query_incidents", "search_knowledge", "get_topology",
	"query_kube", "log_stats", "log_overview", "log_samples",
	"service_anomalies", "trace_error_summary", "get_rca_candidates", "get_restarts", "get_metric_capabilities",
}

// skillMD is a SKILL.md that passes every rule; replace swaps parts of it out (old, new pairs).
func skillMD(name string, replace ...string) string {
	text := "---\nname: " + name + "\ndescription: \"服务错误率升高时，确定受影响的接口和起止时间。\"\n" +
		"metadata:\n  title: 测试技能\n  category: 测试\n  picus-tools: query_promql\n---\n## 步骤\n1. 用 `query_promql` 看看\n"
	return strings.NewReplacer(replace...).Replace(text)
}

func rulesOf(findings []Finding, level string) []string {
	var rules []string
	for _, f := range findings {
		if f.Level == level {
			rules = append(rules, f.Rule)
		}
	}
	slices.Sort(rules)
	return slices.Compact(rules)
}

func TestCheckRules(t *testing.T) {
	checker := Checker{Tools: platformTools}
	good := skillMD("demo")
	if pkg, findings := checker.Check("demo", []byte(good), nil, nil); len(findings) != 0 || pkg.Meta.Name != "demo" ||
		pkg.Meta.Title("") != "测试技能" || pkg.Meta.Category() != "测试" || !slices.Equal(pkg.Meta.Tools(), []string{"query_promql"}) ||
		!strings.HasPrefix(pkg.Body, "## 步骤") {
		t.Fatalf("a good skill: %+v %+v", pkg, findings)
	}

	long := strings.Repeat("字", 1025)
	for name, tc := range map[string]struct {
		dir   string
		data  string
		files []string
		level string
		rule  string
	}{
		"no file":             {"demo", "", nil, LevelError, "skill-md-missing"},
		"no front matter":     {"demo", "只有正文", nil, LevelError, "frontmatter-invalid"},
		"unclosed":            {"demo", "---\nname: demo\n正文", nil, LevelError, "frontmatter-invalid"},
		"metadata not string": {"demo", skillMD("demo", "category: 测试", "version: 1.0"), nil, LevelError, "frontmatter-invalid"},
		"no name":             {"", skillMD("demo", "name: demo\n", ""), nil, LevelError, "name-missing"},
		"upper case name":     {"Demo", skillMD("Demo"), nil, LevelError, "name-format"},
		"double hyphen":       {"a--b", skillMD("a--b"), nil, LevelError, "name-format"},
		"chinese name":        {"排查", skillMD("排查"), nil, LevelError, "name-format"},
		"long name":           {strings.Repeat("a", 65), skillMD(strings.Repeat("a", 65)), nil, LevelError, "name-format"},
		"reserved name":       {"new", skillMD("new"), nil, LevelError, "name-reserved"},
		"other directory":     {"other", good, nil, LevelError, "name-dir-mismatch"},
		"no description":      {"demo", skillMD("demo", "description: \"服务错误率升高时，确定受影响的接口和起止时间。\"\n", ""), nil, LevelError, "description-missing"},
		"long description":    {"demo", skillMD("demo", "服务错误率升高时，确定受影响的接口和起止时间。", long), nil, LevelError, "description-too-long"},
		"vague description":   {"demo", skillMD("demo", "服务错误率升高时，确定受影响的接口和起止时间。", "排查问题"), nil, LevelError, "description-vague"},
		"vague english":       {"demo", skillMD("demo", "服务错误率升高时，确定受影响的接口和起止时间。", "Helps with stuff"), nil, LevelError, "description-vague"},
		"long compatibility":  {"demo", skillMD("demo", "metadata:", "compatibility: "+strings.Repeat("a", 501)+"\nmetadata:"), nil, LevelError, "compatibility-too-long"},
		"no body":             {"demo", skillMD("demo", "## 步骤\n1. 用 `query_promql` 看看\n", ""), nil, LevelError, "body-empty"},
		"huge body":           {"demo", skillMD("demo", "看看", strings.Repeat("字", maxBodyRunes)), nil, LevelError, "body-too-large"},
		"missing link":        {"demo", good + "见 [错误码](references/errno.md)\n", nil, LevelError, "reference-missing"},
		"missing code path":   {"demo", good + "运行 `scripts/check.sh`\n", nil, LevelError, "reference-missing"},
		"escaping link":       {"demo", good + "见 [外面](../other/SKILL.md)\n", nil, LevelError, "reference-outside"},

		"no trigger":      {"demo", skillMD("demo", "服务错误率升高时，确定受影响的接口和起止时间。", "确定受影响的接口以及故障范围和影响面。"), nil, LevelWarning, "description-no-trigger"},
		"long body":       {"demo", good + strings.Repeat("一行\n", adviseBodyLines), nil, LevelWarning, "body-long"},
		"unknown tool":    {"demo", skillMD("demo", "picus-tools: query_promql", "picus-tools: query_zabbix"), nil, LevelWarning, "unknown-tool"},
		"unknown in body": {"demo", good + "再用 `get_everything` 查\n", nil, LevelWarning, "unknown-tool"},
		"data source":     {"demo", good + "到 Zabbix 里看主机状态\n", nil, LevelWarning, "unknown-datasource"},
		"unknown field":   {"demo", skillMD("demo", "metadata:", "disable-model-invocation: true\nmetadata:"), nil, LevelWarning, "unknown-field"},
		"scripts":         {"demo", good, []string{"scripts/check.sh"}, LevelWarning, "scripts-unreferenced"},
	} {
		var data []byte
		if tc.data != "" {
			data = []byte(tc.data)
		}
		_, findings := checker.Check(tc.dir, data, tc.files, nil)
		if !slices.Contains(rulesOf(findings, tc.level), tc.rule) {
			t.Errorf("%s: findings %+v, want %s %s", name, findings, tc.level, tc.rule)
		}
		if tc.level == LevelWarning && hasErrors(findings) {
			t.Errorf("%s: an advisory rule must not come with an error: %+v", name, findings)
		}
		for _, f := range findings {
			if f.Message["zh-CN"] == "" || f.Message["zh-TW"] == "" || f.Message["en"] == "" || strings.Contains(f.Message["en"], "%!") {
				t.Errorf("%s: %s has no message in every language: %q", name, f.Rule, f.Message)
			}
		}
	}

	// What is fine: links to the web and to anchors, files that are there, metric names in code,
	// anything inside a fenced block, and a skill written for another product with nothing of ours.
	fine := good + "见 [文档](https://example.com/a.md)、[上文](#步骤)、[本文](SKILL.md#步骤)、[站内页面](/knowledge/12)、[错误码](references/errno.md) 和 `scripts/check.sh`。\n" +
		"指标 `mysql_slave_status_last_io_errno` 不是工具。\n```\n[x](missing.md) `get_nothing` Zabbix\n```\n"
	if _, findings := checker.Check("demo", []byte(fine), []string{"references/errno.md", "scripts/check.sh"}, nil); hasErrors(findings) ||
		!slices.Equal(rulesOf(findings, LevelWarning), []string{"scripts-unreferenced"}) {
		t.Errorf("a fine skill: %+v", findings)
	}
	plain := "---\nname: pdf-forms\ndescription: Fill in PDF forms. Use when the user asks to complete a form.\nlicense: MIT\nallowed-tools: Bash(pdftk:*) Read\n---\nRead the form first.\n"
	if pkg, findings := checker.Check("pdf-forms", []byte(plain), nil, nil); len(findings) != 0 || pkg.Meta.Title("en") != "pdf-forms" || len(pkg.Meta.Tools()) != 0 {
		t.Errorf("a skill written to the specification alone: %+v %+v", pkg, findings)
	}
}

// What the console rewrites keeps the fields it does not show.
func TestRenderKeepsUnknownFields(t *testing.T) {
	source := "---\nname: demo\ndescription: \"服务错误率升高时，确定受影响的接口和起止时间。\"\nlicense: MIT\n" +
		"metadata:\n  title: 旧名称\n  title.en: Old\n  version: \"2\"\nallowed-tools: Read\nargument-hint: \"[service]\"\n---\n旧正文\n"
	meta, _, problem, ok := parseSkill([]byte(source))
	if !ok {
		t.Fatal(problem)
	}
	Input{Title: "新名称", Category: "", Tools: []string{"query_promql", "query_logql"}}.apply(&meta)
	out := renderSkill(meta, "新正文")
	again, body, _, ok := parseSkill(out)
	if !ok || body != "新正文" || again.License != "MIT" || again.AllowedTools != "Read" || again.Extra["argument-hint"] != "[service]" ||
		again.Metadata["version"] != "2" || again.Title("") != "新名称" || again.Title("en") != "Old" || again.Category() != "" ||
		!slices.Equal(again.Tools(), []string{"query_promql", "query_logql"}) {
		t.Fatalf("rewritten:\n%s\n%+v", out, again)
	}
	if string(renderSkill(again, body)) != string(out) {
		t.Error("rendering is not stable")
	}
}

// Every skill the image ships passes the rules, names real tools and has the four sections. A new
// one under server/skills is checked by this test without being listed anywhere.
func TestShippedSkillsFollowTheRules(t *testing.T) {
	items, err := os.ReadDir(shippedDir)
	if err != nil {
		t.Fatal(err)
	}
	checker := Checker{Tools: platformTools}
	count := 0
	for _, item := range items {
		if !item.IsDir() {
			t.Errorf("%s: only skill directories belong here", item.Name())
			continue
		}
		dir := filepath.Join(shippedDir, item.Name())
		data, _ := os.ReadFile(filepath.Join(dir, skillFile))
		info, _ := os.Stat(dir)
		files, err := listSkillFiles(dir, info, 0)
		if err != nil {
			t.Fatal(err)
		}
		pkg, findings := checker.Check(item.Name(), data, files, func(file string) ([]byte, error) {
			return os.ReadFile(filepath.Join(dir, filepath.FromSlash(file)))
		})
		// Shared operations come from the catalog; skill-specific scripts live with the skill.
		for _, tool := range pkg.Tools {
			if tool.Script == nil {
				t.Errorf("%s: built-in %s must be a script or come from the shared catalog", item.Name(), tool.Name)
			}
		}
		if item.Name() == "service-latency" && (len(pkg.Tools) != 1 || pkg.Tools[0].Name != "transport_check") {
			t.Error("service-latency: missing transport_check script declaration")
		}
		for _, f := range findings {
			if f.Level == LevelError || f.Rule == "unknown-tool" || f.Rule == "description-no-trigger" || f.Rule == "unknown-field" {
				t.Errorf("%s: %s (%s line %d): %s", item.Name(), f.Rule, f.File, f.Line, f.Message["zh-CN"])
			}
		}
		if hasErrors(findings) {
			continue
		}
		count++
		if pkg.Meta.Title("") == pkg.Meta.Name || pkg.Meta.Category() == "" || pkg.Meta.Title("en") == pkg.Meta.Title("") {
			t.Errorf("%s: a built-in skill needs metadata title, title.en and category", item.Name())
		}
		for _, heading := range []string{"## 适用场景", "## 步骤", "## 判断依据", "## 需要人来做的后续"} {
			if !strings.Contains(pkg.Body, heading) {
				t.Errorf("%s has no %q", item.Name(), heading)
			}
		}
	}
	if count < 8 {
		t.Fatalf("%d built-in skills, want at least 8", count)
	}
}
