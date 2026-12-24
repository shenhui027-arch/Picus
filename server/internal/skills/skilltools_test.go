package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/skilltool"
)

const scriptToolYAML = `version: 1
tools:
  - name: queue_depth
    title: 队列深度
    description: 列出每个队列的消息数。指标只有总数时用。
    component: rabbitmq
    params:
      - {name: vhost, type: string, pattern: "^[A-Za-z0-9._-]{1,64}$", required: true}
      - {name: limit, type: int, min: 1, max: 200, default: "50"}
    script:
      file: scripts/queue_depth.sh
      interpreter: sh
      args: ["{{vhost}}", "{{limit}}"]
`

const commandToolYAML = `version: 1
tools:
  - name: info
    description: 返回 INFO 的一段。没有指标时用。
    component: redis
    normal_pattern: "^role:master$"
    params:
      - {name: section, type: enum, values: [replication, memory], required: true}
    command:
      programs: [redis-cli]
      args: ["INFO", "{{section}}"]
`

func toolOf(t *testing.T, role, skill, tool string) SkillTool {
	t.Helper()
	got := do[Skill](t, 200, role, "GET", "/api/v1/skills/"+skill, nil)
	i := slices.IndexFunc(got.SkillTools, func(st SkillTool) bool { return st.Name == tool })
	if i < 0 {
		t.Fatalf("%s has no tool %s: %+v", skill, tool, got.SkillTools)
	}
	return got.SkillTools[i]
}

func errorCode(raw []byte) string {
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &p)
	return p.Code
}

// A tool of a site's own skill runs only after an administrator has read and enabled exactly what
// would run; a script the lint objects to cannot be enabled at all.
func TestToolEnablingFollowsTheContent(t *testing.T) {
	setup(t)
	put(t, testUser, "mq-check/SKILL.md", skillMD("mq-check"))
	put(t, testUser, "mq-check/tools.yaml", scriptToolYAML)
	put(t, testUser, "mq-check/scripts/queue_depth.sh", "#!/bin/sh\nrabbitmqctl -q list_queues -p \"$1\" name messages | head -n \"$2\"\n")
	reload(t)

	tool := toolOf(t, "viewer", "mq-check", "queue_depth")
	if tool.Enabled || tool.Stale || tool.Blocked || tool.Kind != "script" || len(tool.Hash) != 64 ||
		!strings.Contains(tool.Content, "rabbitmqctl -q list_queues") {
		t.Fatalf("a new tool of a user skill: %+v", tool)
	}
	path := "/api/v1/skills/mq-check/tools/queue_depth"
	if status, _ := call(t, "operator", "PUT", path, map[string]any{"enabled": true, "hash": tool.Hash}); status != 403 {
		t.Fatalf("an operator enabled a tool: %d", status)
	}
	if status, raw := call(t, "admin", "PUT", path, map[string]any{"enabled": true, "hash": strings.Repeat("0", 64)}); status != 409 || errorCode(raw) != "skills.tool_changed" {
		t.Fatalf("enabling what was not read: %d %s", status, raw)
	}
	do[Skill](t, 200, "admin", "PUT", path, map[string]any{"enabled": true, "hash": tool.Hash})
	if got := toolOf(t, "viewer", "mq-check", "queue_depth"); !got.Enabled || got.UpdatedBy == "" {
		t.Fatalf("after enabling: %+v", got)
	}
	var audited int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'skills.tool_enable' AND target = 'mq-check/queue_depth'`).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("audit entries of the enabling: %d %v", audited, err)
	}

	// The script changes: what was enabled is no longer what would run.
	put(t, testUser, "mq-check/scripts/queue_depth.sh", "#!/bin/sh\nrabbitmqctl -q list_queues -p \"$1\" name messages consumers | head -n \"$2\"\n")
	reload(t)
	changed := toolOf(t, "viewer", "mq-check", "queue_depth")
	if changed.Enabled || !changed.Stale || changed.Hash == tool.Hash {
		t.Fatalf("after the script changed: %+v", changed)
	}
	if status, raw := call(t, "admin", "PUT", path, map[string]any{"enabled": true, "hash": tool.Hash}); status != 409 || errorCode(raw) != "skills.tool_changed" {
		t.Fatalf("enabling with the old hash: %d %s", status, raw)
	}

	// A script that deletes a queue is shown with what the lint found, and stays off.
	put(t, testUser, "mq-check/scripts/queue_depth.sh", "#!/bin/sh\nrabbitmqctl delete_queue \"$1\"\nrm -rf /var/lib/rabbitmq\n")
	reload(t)
	unsafe := toolOf(t, "viewer", "mq-check", "queue_depth")
	if unsafe.Enabled || !unsafe.Blocked || len(unsafe.Checks) == 0 || unsafe.Checks[0].Rule != "file-remove" || unsafe.Checks[0].Line != 3 {
		t.Fatalf("a script the lint objects to: %+v", unsafe)
	}
	if status, raw := call(t, "admin", "PUT", path, map[string]any{"enabled": true, "hash": unsafe.Hash}); status != 409 || errorCode(raw) != "skills.tool_unsafe" {
		t.Fatalf("enabling a blocked tool: %d %s", status, raw)
	}

	// A command template outside the read-only policy is refused with the skill.
	put(t, testUser, "bad-redis/SKILL.md", skillMD("bad-redis"))
	put(t, testUser, "bad-redis/tools.yaml", strings.Replace(commandToolYAML, `["INFO", "{{section}}"]`, `["FLUSHALL"]`, 1))
	reload(t)
	if status, _ := call(t, "viewer", "GET", "/api/v1/skills/bad-redis", nil); status != 404 {
		t.Fatalf("a skill with a writing command was loaded: %d", status)
	}
}

// A built-in skill's tools are on as shipped; a user skill of the same name starts over.
func TestBuiltinToolsAreOnAndKeptApart(t *testing.T) {
	setup(t)
	put(t, testBuiltin, "redis-check/SKILL.md", skillMD("redis-check"))
	put(t, testBuiltin, "redis-check/tools.yaml", commandToolYAML)
	reload(t)
	shipped := toolOf(t, "viewer", "redis-check", "info")
	if !shipped.Enabled || shipped.Kind != "command" || shipped.Component != "redis" {
		t.Fatalf("a built-in tool: %+v", shipped)
	}
	path := "/api/v1/skills/redis-check/tools/info"
	do[Skill](t, 200, "admin", "PUT", path, map[string]any{"enabled": false, "hash": shipped.Hash})

	put(t, testUser, "redis-check/SKILL.md", skillMD("redis-check"))
	put(t, testUser, "redis-check/tools.yaml", commandToolYAML)
	reload(t)
	own := toolOf(t, "viewer", "redis-check", "info")
	if own.Enabled || own.Stale {
		t.Fatalf("the overriding skill's tool took over the built-in one's state: %+v", own)
	}
	do[Skill](t, 200, "admin", "PUT", path, map[string]any{"enabled": true, "hash": own.Hash})
	do[struct{}](t, 204, "admin", "DELETE", "/api/v1/skills/redis-check", nil)
	if back := toolOf(t, "viewer", "redis-check", "info"); back.Enabled {
		t.Fatalf("removing the override switched the built-in tool back on: %+v", back)
	}
}

type fakeHosts struct {
	host         devices.ToolHost
	result       edgeproto.SkillToolResult
	err          error
	calls        []edgeproto.SkillToolRunParams
	target       devices.ToolHostTarget
	calledDevice int64
}

func TestPrefetchSharesLoadedSkillState(t *testing.T) {
	const name = "sample-check"
	c := catalog{skills: map[string]entry{name: {Package: Package{Meta: Meta{Name: name}, Body: "sample instructions"}}}}
	m := &Module{}
	tools, _ := skillTools(t.Context(), c, nil, func(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		return loadSkill(ctx, c, nil, nil, raw, false, true, nil, m.rememberLoaded)
	}, nil)
	// Stand in for the database-backed runner to check the state it receives from the engine.
	tools = append(tools, runSkillToolDefinition(nil, func(ctx context.Context, _ auth.User, _ json.RawMessage) (agent.ToolResult, error) {
		id, _ := agent.RunID(ctx)
		m.runMu.Lock()
		defer m.runMu.Unlock()
		if use := m.loaded[id]; use == nil || !use.skills[name] {
			return agent.ToolResult{}, &agent.UserError{Message: "skill was not loaded for this run"}
		}
		return agent.ToolResult{Content: "loaded skill is available"}, nil
	}))
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("", "run_skill_tool", map[string]string{"skill": name, "tool": "check", "host": "node-1"})),
		llmtest.Text("done"),
	)
	engine := agent.NewMemory(nil)
	res, err := engine.Run(t.Context(), agent.Request{
		Kind: agent.KindInvestigation, User: auth.User{Username: "viewer", Role: "viewer"}, Model: model, Tools: tools,
		History:  []llm.Message{{Role: llm.RoleUser, Text: "check the sample"}},
		Prefetch: []agent.Prefetch{{Name: LoadToolName, Arguments: json.RawMessage(`{"name":"sample-check"}`)}},
	})
	if err != nil || res.Status != agent.StatusCompleted {
		t.Fatalf("run = %+v, error = %v", res, err)
	}
	if first := model.Requests()[0].Messages[0].Text; !strings.Contains(first, "sample instructions") {
		t.Fatalf("first message lacked skill instructions: %q", first)
	}
	steps, err := engine.Steps(t.Context(), res.RunID)
	if err != nil || !slices.ContainsFunc(steps, func(step agent.Step) bool {
		return step.Name == "run_skill_tool" && step.Status == agent.StepOK && strings.Contains(step.Result, "loaded skill is available")
	}) {
		t.Fatalf("tool could not read the prefetched state: %+v, %v", steps, err)
	}
}

func TestPrefetchAllowsRunSkillTool(t *testing.T) {
	setup(t)
	put(t, testBuiltin, "redis-check/SKILL.md", skillMD("redis-check"))
	put(t, testBuiltin, "redis-check/tools.yaml", commandToolYAML)
	reload(t)
	hosts := &fakeHosts{
		host: devices.ToolHost{ID: 7, Name: "node-1", Online: true, EdgeRuntime: "host",
			SkillTools: &edgeproto.SkillToolScope{Enabled: true}},
		result: edgeproto.SkillToolResult{Output: "role:slave\nmaster_link_status:down\n", Program: "redis-cli"},
	}
	testModule.hosts, testModule.toolsEnabled, testModule.maxToolCalls = hosts, true, 10
	t.Cleanup(func() { testModule.hosts, testModule.toolsEnabled = nil, false })
	tools, _, err := testModule.Tools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("", "run_skill_tool", `{"skill":"redis-check","tool":"info","host":"node-1","args":{"section":"replication"}}`)),
		llmtest.Text("done"),
	)
	engine := agent.NewMemory(nil)
	res, err := engine.Run(t.Context(), agent.Request{
		Kind: agent.KindInvestigation, User: auth.User{Username: "viewer", Role: "viewer"}, Model: model, Tools: tools,
		History:  []llm.Message{{Role: llm.RoleUser, Text: "check replication"}},
		Prefetch: []agent.Prefetch{{Name: LoadToolName, Arguments: json.RawMessage(`{"name":"redis-check"}`)}},
	})
	if err != nil || res.Status != agent.StatusCompleted || len(hosts.calls) != 1 {
		t.Fatalf("run = %+v, error = %v, Edge calls = %d", res, err, len(hosts.calls))
	}
	first := model.Requests()[0].Messages[0].Text
	if !strings.Contains(first, "自带工具") || !strings.Contains(first, "- info：") {
		t.Fatalf("first message lacked skill instructions: %q", first)
	}
	steps, err := engine.Steps(t.Context(), res.RunID)
	if err != nil || !slices.ContainsFunc(steps, func(step agent.Step) bool {
		return step.Name == "run_skill_tool" && step.Status == agent.StepOK && strings.Contains(step.Result, "master_link_status:down")
	}) {
		t.Fatalf("tool result absent: %+v, %v", steps, err)
	}
}

func (f *fakeHosts) FindToolHost(_ context.Context, name string, target devices.ToolHostTarget) (devices.ToolHost, error) {
	f.target = target
	if !strings.EqualFold(name, f.host.Name) && name != fmt.Sprintf("device:%d", f.host.ID) {
		return devices.ToolHost{}, devices.ErrNotFound
	}
	return f.host, nil
}

func (f *fakeHosts) Call(_ context.Context, id int64, method string, params any) (json.RawMessage, error) {
	if method != edgeproto.MethodSkillToolRun {
		return nil, errors.New("unexpected method " + method)
	}
	f.calledDevice = id
	f.calls = append(f.calls, params.(edgeproto.SkillToolRunParams))
	if f.err != nil {
		return nil, f.err
	}
	return json.Marshal(f.result)
}

func TestScriptGrantByEdgeScope(t *testing.T) {
	for _, tc := range []struct {
		name    string
		builtin bool
		scope   *edgeproto.SkillToolScope
		want    bool
	}{
		{"pinned builtin", true, &edgeproto.SkillToolScope{Enabled: true, BuiltinScriptHashes: map[string][]string{"skill": {"hash"}}}, true},
		{"unknown hash", true, &edgeproto.SkillToolScope{Enabled: true, BuiltinScriptHashes: map[string][]string{"skill": {"old"}}}, false},
		{"copied user script", false, &edgeproto.SkillToolScope{Enabled: true, BuiltinScriptHashes: map[string][]string{"skill": {"hash"}}}, false},
		{"old Edge", true, &edgeproto.SkillToolScope{Enabled: true}, false},
		{"no scope", true, nil, false},
		{"custom grant", false, &edgeproto.SkillToolScope{Enabled: true, Scripts: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := declaredTool{builtin: tc.builtin, hash: "hash"}
			if got := tool.scriptGranted(tc.scope, "skill"); got != tc.want {
				t.Errorf("granted = %t, want %t", got, tc.want)
			}
		})
	}
}

// A call reaches the Edge only for a loaded skill, an enabled tool, valid arguments and a host that
// can take it; every refusal says why, and what ran is kept.
func TestRunSkillTool(t *testing.T) {
	setup(t)
	if _, err := testPool.Exec(context.Background(), `TRUNCATE skill_tool_runs`); err != nil {
		t.Fatal(err)
	}
	put(t, testBuiltin, "redis-check/SKILL.md", skillMD("redis-check"))
	put(t, testBuiltin, "redis-check/tools.yaml", commandToolYAML)
	put(t, testUser, "mq-check/SKILL.md", skillMD("mq-check"))
	put(t, testUser, "mq-check/tools.yaml", scriptToolYAML)
	put(t, testUser, "mq-check/scripts/queue_depth.sh", "#!/bin/sh\nrabbitmqctl -q list_queues -p \"$1\" name messages | head -n \"$2\"\n")
	reload(t)

	hosts := &fakeHosts{
		host: devices.ToolHost{ID: 7, Name: "node-1", Online: true, EdgeRuntime: "host",
			SkillTools: &edgeproto.SkillToolScope{Enabled: true}},
		result: edgeproto.SkillToolResult{Output: "role:slave\nmaster_link_status:down\n", DurationMS: 12, Program: "redis-cli", Address: "127.0.0.1:6379"},
	}
	testModule.hosts, testModule.toolsEnabled, testModule.maxToolCalls = hosts, true, 50
	t.Cleanup(func() { testModule.hosts, testModule.toolsEnabled = nil, false })

	ctx := agent.WithRunID(context.Background(), 4201)
	tools, _, err := testModule.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := func(name string) agent.Tool {
		i := slices.IndexFunc(tools, func(tool agent.Tool) bool { return tool.Name == name })
		if i < 0 {
			t.Fatalf("no tool %s among %d", name, len(tools))
		}
		return tools[i]
	}
	user := auth.User{Username: "viewer", Role: "viewer"}
	run := func(args map[string]any) (agent.ToolResult, error) {
		raw, _ := json.Marshal(args)
		return byName("run_skill_tool").Run(ctx, user, raw)
	}
	refused := func(name string, args map[string]any, want string) {
		t.Helper()
		before := len(hosts.calls)
		_, err := run(args)
		var userErr *agent.UserError
		if !errors.As(err, &userErr) || !strings.Contains(userErr.Message, want) {
			t.Errorf("%s: err = %v, want a UserError with %q", name, err, want)
		}
		if len(hosts.calls) != before {
			t.Errorf("%s: the Edge was called", name)
		}
	}
	info := map[string]any{"skill": "redis-check", "tool": "info", "host": "node-1", "args": map[string]any{"section": "replication"}}

	refused("a skill not loaded in this run", info, "load_skill")
	loaded, err := byName("load_skill").Run(ctx, user, json.RawMessage(`{"name":"redis-check"}`))
	if err != nil || !strings.Contains(loaded.Content, "自带工具") || !strings.Contains(loaded.Content, "- info：") {
		t.Fatalf("load_skill does not list the tool: %q %v", loaded.Content, err)
	}
	if _, err := byName("load_skill").Run(ctx, user, json.RawMessage(`{"name":"mq-check"}`)); err != nil {
		t.Fatal(err)
	}

	refused("a tool that is not enabled", map[string]any{"skill": "mq-check", "tool": "queue_depth", "host": "node-1", "args": map[string]any{"vhost": "orders"}}, "还没有启用")
	refused("an unknown tool", map[string]any{"skill": "redis-check", "tool": "flush", "host": "node-1"}, "info")
	refused("a value outside the declaration", map[string]any{"skill": "redis-check", "tool": "info", "host": "node-1", "args": map[string]any{"section": "replication --eval x"}}, "section")
	refused("an argument that was not declared", map[string]any{"skill": "redis-check", "tool": "info", "host": "node-1", "args": map[string]any{"section": "memory", "host": "10.0.0.9"}}, "host")
	refused("an unknown host", map[string]any{"skill": "redis-check", "tool": "info", "host": "node-9", "args": map[string]any{"section": "memory"}}, "node-9")

	// The owner did not allow it: said so by the platform from facts, and by the Edge itself.
	hosts.host.SkillTools = &edgeproto.SkillToolScope{}
	refused("a host whose owner turned them off", info, "--no-skill-tools")
	hosts.host.SkillTools = nil
	hosts.err = &devices.EdgeError{Code: edgeproto.ReasonNotGranted, Message: "skill_tools_disabled"}
	if _, err := run(info); err == nil || !strings.Contains(err.Error(), "--no-skill-tools") {
		t.Errorf("the Edge's own refusal: %v", err)
	}
	hosts.err = &devices.EdgeError{Code: edgeproto.ReasonMissingDependency, Message: "program_not_found: redis-cli"}
	if _, err := run(info); err == nil || !strings.Contains(err.Error(), "不适用") {
		t.Errorf("a host without the program: %v", err)
	}
	hosts.err = nil
	hosts.host.SkillTools = &edgeproto.SkillToolScope{Enabled: true}

	result, err := run(info)
	if err != nil || !strings.Contains(result.Content, "master_link_status:down") || !strings.Contains(result.Content, "node-1") || result.Conclusion != "" {
		t.Fatalf("a call that found something: %+v %v", result, err)
	}
	sent := hosts.calls[len(hosts.calls)-1]
	if sent.Skill != "redis-check" || sent.Tool.Name != "info" || sent.Hash != sent.Tool.Hash(nil) || sent.Script != "" {
		t.Fatalf("what was sent to the Edge: %+v", sent)
	}
	if hosts.target != (devices.ToolHostTarget{Component: "redis", PreferHost: true}) ||
		hosts.calledDevice != 7 || !strings.Contains(result.Content, "设备 ID 7，运行形态 host") {
		t.Fatalf("resolved route = %+v, device = %d, result = %s", hosts.target, hosts.calledDevice, result.Content)
	}

	// Output that says all is well is given to the model as one sentence.
	hosts.result.Output = "role:master\n"
	info["host"] = "device:7"
	result, err = run(info)
	if err != nil || result.Conclusion == "" || !strings.Contains(result.Conclusion, "node-1") {
		t.Fatalf("a call that found nothing wrong: %+v %v", result, err)
	}
	testModule.maxToolCalls = 1 // every attempt of the run counts, the refused ones too
	refused("more calls than a run may make", info, "上限")

	var runs, okRuns, audited int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*), count(*) FILTER (WHERE status = 'ok') FROM skill_tool_runs WHERE skill = 'redis-check' AND tool = 'info' AND host = 'node-1'`).Scan(&runs, &okRuns); err != nil || okRuns != 2 || runs < 4 {
		t.Fatalf("kept runs: %d, ok %d, %v", runs, okRuns, err)
	}
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'skills.tool_run' AND target = 'redis-check/info'`).Scan(&audited); err != nil || audited != runs {
		t.Fatalf("audit entries: %d for %d runs, %v", audited, runs, err)
	}
	listed := do[struct {
		Items []map[string]any `json:"items"`
	}](t, 200, "viewer", "GET", "/api/v1/skills/redis-check/tools/info/runs", nil)
	if len(listed.Items) != runs || listed.Items[0]["status"] != "ok" || listed.Items[0]["host"] != "node-1" {
		t.Fatalf("the runs as the console lists them: %+v", listed.Items)
	}
}

// A host run that failed without a registered connection tells the model why it may have: the Edge
// used the component's default address without a password.
func TestToolResultExplainsDefaultConnection(t *testing.T) {
	tool := declaredTool{}
	tool.Name = "info"
	failed := edgeproto.SkillToolResult{ExitCode: 1, Address: "127.0.0.1:6379", Output: "NOAUTH Authentication required."}
	if got := renderToolResult("redis-check", tool, "node-1", "", failed).Content; !strings.Contains(got, "没有为这个组件登记连接") || !strings.Contains(got, "127.0.0.1:6379") {
		t.Errorf("a failed run on the default address: %q", got)
	}
	registered := failed
	registered.Connection = "cache"
	ok := failed
	ok.ExitCode = 0
	for name, result := range map[string]edgeproto.SkillToolResult{"on a registered connection": registered, "that worked": ok} {
		if got := renderToolResult("redis-check", tool, "node-1", "", result).Content; strings.Contains(got, "登记连接") {
			t.Errorf("a run %s: %q", name, got)
		}
	}
	if got := renderToolResult("redis-check", tool, "node-1", "redis-0", failed).Content; strings.Contains(got, "登记连接") {
		t.Errorf("a run in a container: %q", got)
	}
}

func TestSkillToolDigest(t *testing.T) {
	digest := runSkillToolDefinition(nil, nil).Digest
	if digest == nil {
		t.Fatal("run_skill_tool has no digest")
	}
	tool := declaredTool{}
	tool.Name, tool.Component = "status", "mysql"
	tool.Op = &skilltool.Operation{Name: "status"}
	body := strings.Repeat("normal line\n", 20) + "first omitted line\n" + strings.Repeat("tail\n", 20)
	result := renderToolResult("mysql-check", tool, "db", "", edgeproto.SkillToolResult{Version: "8.4.3", Output: body})
	short, conclusion, ok := digest(result.Content)
	if !ok || conclusion != "" || !strings.Contains(short, "组件 mysql 8.4.3") ||
		strings.Count(short, "normal line") != 20 || !strings.Contains(short, "共 41 行") ||
		strings.Contains(short, "first omitted line") || !strings.Contains(result.Content, "first omitted line") {
		t.Fatalf("summary=%q, conclusion=%q, ok=%v", short, conclusion, ok)
	}
	line := "server error: " + strings.Repeat("detail\n", 80)
	result = renderToolResult("mysql-check", tool, "db", "", edgeproto.SkillToolResult{Version: "8.4.3", ExitCode: 1, Output: line})
	if _, _, ok := digest(result.Content); ok {
		t.Fatal("failure smaller than 4 KiB was summarized based on line count")
	}

	large := "ERROR 1064\nx" + strings.Repeat("坏", 1500) + "\nlast error detail"
	result = renderToolResult("mysql-check", tool, "db", "", edgeproto.SkillToolResult{Version: "8.4.3", ExitCode: 1, Output: large})
	short, _, ok = digest(result.Content)
	if !ok || !strings.Contains(short, "ERROR 1064") || !strings.Contains(short, "前 4 KB") ||
		strings.Contains(short, "last error detail") || strings.Contains(short, "�") ||
		!strings.Contains(result.Content, large) {
		t.Fatalf("failure preview=%q, ok=%v", short, ok)
	}
}

func TestSkillToolNormalConclusion(t *testing.T) {
	tool := declaredTool{}
	tool.Name, tool.NormalPattern = "status", "healthy"
	tool.Op = &skilltool.Operation{Name: "status"}
	for _, output := range []string{"", "healthy\n"} {
		result := renderToolResult("db-check", tool, "db", "", edgeproto.SkillToolResult{Output: output})
		if (result.Observation == agent.ObservationNoData) != (output == "") {
			t.Fatalf("observation for %q = %q", output, result.Observation)
		}
		if result.Conclusion == "" {
			t.Fatalf("normal result did not get a conclusion: %q", output)
		}
	}
	for _, failed := range []edgeproto.SkillToolResult{
		{Output: "healthy", ExitCode: 1}, {Output: "partial", TimedOut: true}, {Output: "unavailable", Unavailable: "disabled"},
	} {
		if renderToolResult("db-check", tool, "db", "", failed).Observation != agent.ObservationNoData {
			t.Fatalf("failed query counted as an observation: %+v", failed)
		}
	}
	result := renderToolResult("db-check", tool, "db", "", edgeproto.SkillToolResult{Truncated: true})
	if result.Conclusion != "" {
		t.Fatal("truncated output was declared normal")
	}
}

func TestDiagnosticSharesRunCallBudget(t *testing.T) {
	ctx := agent.WithRunID(context.Background(), 9)
	m := Module{maxToolCalls: 1, loaded: map[int64]*runUse{9: {calls: 1}}}
	if _, reason, err := m.beginDiagnostic(ctx, "db"); reason != "run_call_limit" || err == nil {
		t.Fatalf("budget refusal: %s %v", reason, err)
	}
}

func TestUnavailableToolResult(t *testing.T) {
	tool := declaredTool{Tool: skilltool.Tool{Name: "command_latency", Component: "redis", NormalPattern: ".*"}}
	result := renderToolResult("redis-check", tool, "cache", "", edgeproto.SkillToolResult{
		Version: "8.0.2", Traits: map[string]string{"flavor": "valkey", "role": "replica"},
		Unavailable: "延迟统计未开启", Output: "unavailable: 延迟统计未开启",
	})
	if result.Conclusion != "数据源未开启，无法判断：延迟统计未开启" ||
		!strings.Contains(result.Content, "组件 redis 8.0.2（valkey，replica）") {
		t.Fatalf("result: %+v", result)
	}
}
