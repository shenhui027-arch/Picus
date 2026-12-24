package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
)

func TestBuiltinCatalogIncludesAllShippedSkillsAndSearchSkills(t *testing.T) {
	source, err := Static(Dir{shippedDir, SourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	tools, note, err := source.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Previously dropped by maxListed=40.
	for _, dropped := range []string{"tempo-troubleshooting", "tidb-troubleshooting", "zookeeper-troubleshooting"} {
		if !strings.Contains(note, "\n- "+dropped+"：") {
			t.Fatalf("catalog note missing %s", dropped)
		}
	}
	if strings.Contains(note, "未展开") {
		t.Fatalf("shipped skills unexpectedly truncated: %s", note)
	}

	idx := slices.IndexFunc(tools, func(tl agent.Tool) bool { return tl.Name == SearchToolName })
	if idx < 0 {
		t.Fatalf("missing %s tool in %+v", SearchToolName, tools)
	}
	searchTool := tools[idx]
	if !searchTool.ReadOnly || !searchTool.ResidentFor(agent.RoleAssistant) {
		t.Fatalf("search_skills flags: ReadOnly=%v Resident=%v", searchTool.ReadOnly, searchTool.Resident)
	}

	res, err := searchTool.Run(context.Background(), auth.User{Role: "viewer"}, json.RawMessage(`{"query":"zookeeper"}`))
	if err != nil || !strings.Contains(res.Content, "zookeeper-troubleshooting") {
		t.Fatalf("search zookeeper = %+v, %v", res, err)
	}
	res, err = searchTool.Run(context.Background(), auth.User{Role: "viewer"}, json.RawMessage(`{"category":"可观测性"}`))
	if err != nil || !strings.Contains(res.Content, "tempo-troubleshooting") || !strings.Contains(res.Content, "loki-troubleshooting") {
		t.Fatalf("search category = %+v, %v", res, err)
	}
}

func TestSearchSkillsFindsOverflowSkills(t *testing.T) {
	c := catalog{skills: map[string]entry{}}
	for i := range maxListed + 10 {
		name := fmt.Sprintf("skill-%03d", i)
		desc := "general runbook"
		if i == maxListed+7 {
			desc = "special quantum-cache failover runbook"
		}
		c.skills[name] = entry{Package: Package{Meta: Meta{
			Name: name, Description: desc, Metadata: map[string]string{metaCategory: "缓存"},
		}}}
	}
	tools, note, err := c.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "search_skills") {
		t.Fatalf("overflow note should point to search_skills: %s", note)
	}
	search := tools[slices.IndexFunc(tools, func(tl agent.Tool) bool { return tl.Name == SearchToolName })]
	res, err := search.Run(context.Background(), auth.User{Role: "viewer"}, json.RawMessage(`{"query":"quantum-cache"}`))
	if err != nil || !strings.Contains(res.Content, fmt.Sprintf("skill-%03d", maxListed+7)) {
		t.Fatalf("search beyond maxListed failed: %+v, %v", res, err)
	}
}

func TestLoadSkillBodyFirstNeverTruncatesLargeRunbooks(t *testing.T) {
	source, err := Static(Dir{shippedDir, SourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	tools, _, err := source.Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	loadTool := tools[0]
	investigationLimit := agent.DefaultLimits(agent.KindInvestigation).MaxResultBytes
	chatLimit := agent.DefaultLimits(agent.KindChat).MaxResultBytes

	for _, name := range []string{
		"oracle-troubleshooting",
		"redis-troubleshooting",
		"postgres-troubleshooting",
		"kafka-troubleshooting",
		"sqlserver-troubleshooting",
		"elasticsearch-troubleshooting",
	} {
		raw, _ := json.Marshal(map[string]string{"name": name})
		res, err := loadTool.Run(context.Background(), auth.User{Role: "viewer"}, raw)
		if err != nil {
			t.Fatalf("load %s: %v", name, err)
		}
		toolsPos := strings.Index(res.Content, "自带工具（")
		if toolsPos < 0 {
			t.Fatalf("%s missing 自带工具 section", name)
		}
		criteriaPos := strings.Index(res.Content, "## 判断依据")
		if criteriaPos < 0 {
			criteriaPos = strings.Index(res.Content, "## 适用场景")
		}
		if criteriaPos < 0 || criteriaPos > toolsPos {
			t.Fatalf("%s body section (pos=%d) should appear before 自带工具 (pos=%d)", name, criteriaPos, toolsPos)
		}
		if toolsPos > chatLimit {
			t.Errorf("%s body ends at %d bytes (> chat limit %d): bottom of runbook would truncate!", name, toolsPos, chatLimit)
		}
		if len(res.Content) > investigationLimit {
			t.Errorf("%s total rendered size %d bytes exceeds investigation limit %d", name, len(res.Content), investigationLimit)
		}
		t.Logf("%s: body_end=%dB total=%dB", name, toolsPos, len(res.Content))
	}

	// Detailed op lookup returns full parameter descriptions without repeating SKILL.md body.
	detail, err := loadTool.Run(context.Background(), auth.User{Role: "viewer"}, json.RawMessage(`{"name":"redis-troubleshooting","op":"slowlog"}`))
	if err != nil || !strings.Contains(detail.Content, "slowlog") || !strings.Contains(detail.Content, "参数：") || strings.Contains(detail.Content, "## 判断依据") {
		t.Fatalf("op detail = %+v, %v", detail, err)
	}
	allDetail, err := loadTool.Run(context.Background(), auth.User{Role: "viewer"}, json.RawMessage(`{"name":"oracle-troubleshooting","ops_detail":true}`))
	if err != nil || !strings.Contains(allDetail.Content, "自带工具详情") || !strings.Contains(allDetail.Content, "参数：") || strings.Contains(allDetail.Content, "## 适用场景") {
		t.Fatalf("ops_detail = %+v, %v", allDetail, err)
	}
}
