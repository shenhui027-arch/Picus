package skills

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
)

func TestParseCompatibility(t *testing.T) {
	items, ok := ParseCompatibility(" mysql >=5.7 <9.0 ; tidb >=6.5 || =5.4 ; redis ")
	want := []Compat{{Component: "mysql", Versions: ">=5.7 <9.0"}, {Component: "tidb", Versions: ">=6.5 || =5.4"}, {Component: "redis"}}
	if !ok || !slices.Equal(items, want) {
		t.Fatalf("parsed %+v, ok %v", items, ok)
	}
	for _, s := range []string{"A workstation with Redis", "redis >=a", "mysql >=5;", "mysql; unknown", "mysql; mysql"} {
		if got, ok := ParseCompatibility(s); ok || len(got) != 0 {
			t.Errorf("accepted %q: %+v", s, got)
		}
	}
	md := strings.Replace(skillMD("redis-check"), "metadata:", "compatibility: User network access\nmetadata:", 1)
	_, findings := (Checker{}).Check("redis-check", []byte(md), nil, nil)
	if hasErrors(findings) || !slices.ContainsFunc(findings, func(f Finding) bool {
		return f.Rule == "compatibility-format" && f.Level == LevelWarning
	}) {
		t.Fatalf("free text findings: %+v", findings)
	}
}

func TestDistinctCatalogOperationCallNames(t *testing.T) {
	e := entry{Package: Package{Meta: Meta{Compatibility: "mysql >=5.7; tidb >=6.5"}}}
	tools := catalogTools(e, true)
	for name, component := range map[string]string{"processlist": "mysql", "tidb.processlist": "tidb"} {
		i := slices.IndexFunc(tools, func(t declaredTool) bool { return t.nameForCall() == name })
		if i < 0 || tools[i].Component != component || tools[i].Op.Name != "processlist" {
			t.Fatalf("%s did not resolve to %s", name, component)
		}
	}
}

type inventoryHosts struct{ fakeHosts }

func (h *inventoryHosts) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{{ID: h.host.ID, Name: h.host.Name, Facts: edgeproto.HostFacts{SkillTools: h.host.SkillTools}}}, nil
}

func TestCatalogAndDiagnosticSkillTools(t *testing.T) {
	setup(t)
	md := strings.Replace(skillMD("redis-check"), "metadata:", "compatibility: 'redis >=7.0'\nmetadata:", 1)
	put(t, testBuiltin, "redis-check/SKILL.md", md)
	put(t, testBuiltin, "redis-check/tools.yaml", commandToolYAML)
	reload(t)

	hosts := &inventoryHosts{fakeHosts: fakeHosts{
		host: devices.ToolHost{ID: 7, Name: "node-1", Online: true, SkillTools: &edgeproto.SkillToolScope{
			Enabled: true, Connections: []edgeproto.SkillConnection{{Name: "cache", Component: "redis", Version: "6.2.1"}},
		}},
		result: edgeproto.SkillToolResult{Component: "redis", Version: "6.2.1", Connection: "cache", Output: "service output"},
	}}
	testModule.hosts, testModule.toolsEnabled, testModule.maxToolCalls = hosts, true, 50
	t.Cleanup(func() { testModule.hosts, testModule.toolsEnabled, testModule.diagnosticDisabled = nil, false, false })
	user := auth.User{Username: "viewer", Role: "viewer"}
	ctx := agent.WithRunID(context.Background(), 4202)
	load := func(ctx context.Context) string {
		t.Helper()
		got, err := testModule.runLoadSkill(ctx, user, json.RawMessage(`{"name":"redis-check"}`))
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	run := func(ctx context.Context, name, connection string, args map[string]any) (agent.ToolResult, error) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"skill": "redis-check", "tool": name, "host": "node-1", "args": args, "connection": connection})
		if err != nil {
			t.Fatal(err)
		}
		return testModule.runSkillTool(ctx, user, raw)
	}
	refused := func(ctx context.Context, connection, command, pattern string) {
		t.Helper()
		before := len(hosts.calls)
		_, err := run(ctx, "redis_command", connection, map[string]any{"command": command})
		var refusal *agent.UserError
		if !errors.As(err, &refusal) || !strings.Contains(refusal.Message, pattern) || before != len(hosts.calls) {
			t.Fatalf("%s: err %v, calls %d -> %d", command, err, before, len(hosts.calls))
		}
	}
	content := load(ctx)
	if !strings.Contains(content, "- info：") || strings.Count(content, "- info") != 1 || !strings.Contains(content, "slowlog（慢日志）") ||
		!strings.Contains(content, "redis_command") || !strings.Contains(content, "主机 node-1 的 redis 版本是 6.2.1") {
		t.Fatalf("load_skill: %s", content)
	}

	refused(ctx, "", "GET key", "redis.business_key")
	hosts.result.ExitCode = 1
	hosts.result.Variant = "<7"
	hosts.result.Output = "ERR original component error"
	result, err := run(ctx, "latency", "", nil)
	if err != nil || !strings.Contains(result.Content, "连接 cache，组件 redis 6.2.1，写法 <7") ||
		!strings.Contains(result.Content, "不在本技能声明的适用范围（>=7.0）") ||
		!strings.Contains(result.Content, "ERR original component error\n可按上面的版本号换用等价的只读写法重试\n也可以用 redis_command 自己写查询") {
		t.Fatalf("unexpected status from operation: %+v, %v", result, err)
	}
	if got := hosts.calls[len(hosts.calls)-1]; got.Tool.Op == nil || got.Hash != got.Tool.Hash(nil) {
		t.Fatalf("sent operation: %+v", got)
	}
	hosts.result.ExitCode = 0
	hosts.result.Variant = ""
	if _, err := run(ctx, "redis_command", "cache", map[string]any{"command": "INFO"}); err != nil {
		t.Fatal(err)
	}
	refused(ctx, "", "GET key", "redis.business_key")
	hosts.err = &devices.EdgeError{Message: "not_readonly"}
	if _, err := run(ctx, "redis_command", "cache", map[string]any{"command": "INFO"}); err == nil {
		t.Fatal("expected an Edge refusal")
	}
	hosts.err = nil
	hosts.result.TimedOut = true
	if got, err := run(ctx, "redis_command", "", map[string]any{"command": "INFO"}); err != nil ||
		!strings.Contains(got.Content, "可按上面的版本号换用等价的只读写法重试") {
		t.Fatalf("timed out diagnostic: %+v, %v", got, err)
	}
	id, _ := agent.RunID(ctx)
	calls := testModule.loaded[id].calls
	refused(ctx, "cache", "INFO", "连续失败 3 次")
	if testModule.loaded[id].calls != calls {
		t.Error("blocked diagnostic used the investigation budget")
	}

	hosts.host.SkillTools.Connections = append(hosts.host.SkillTools.Connections, edgeproto.SkillConnection{Name: "cache-b", Component: "redis"})
	hosts.result.Connection, hosts.result.TimedOut = "cache-b", false
	if _, err := run(ctx, "redis_command", "cache-b", map[string]any{"command": "INFO"}); err != nil {
		t.Fatalf("another connection inherited the failure limit: %v", err)
	}

	another := agent.WithRunID(context.Background(), 4203)
	load(another)
	hosts.result.Connection = "cache"
	if _, err := run(another, "redis_command", "cache", map[string]any{"command": "INFO"}); err != nil {
		t.Fatalf("another run inherited the failure limit: %v", err)
	}

	testModule.diagnosticDisabled = true
	if got := load(another); strings.Contains(got, "redis_command") || !strings.Contains(got, "latency") {
		t.Fatalf("diagnostic switch: %s", got)
	}
	refused(another, "", "INFO", "没有名为")
}
