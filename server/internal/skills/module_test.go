package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
)

// setup empties the two directories and the state table.
func setup(t *testing.T) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	for _, dir := range []string{testBuiltin, testUser} {
		items, _ := os.ReadDir(dir)
		for _, item := range items {
			if err := os.RemoveAll(filepath.Join(dir, item.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, sql := range []string{`TRUNCATE skill_state`, `TRUNCATE skill_tool_state`, `DELETE FROM audit_log WHERE action LIKE 'skills.%'`} {
		if _, err := testPool.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	reload(t)
}

func reload(t *testing.T) {
	t.Helper()
	if err := testModule.Reload(); err != nil {
		t.Fatal(err)
	}
}

// request calls the API with a body of any content type.
func request(t *testing.T, role, method, path, contentType string, body []byte) (int, []byte, http.Header) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	req.AddCookie(testCookies[role])
	recorder := httptest.NewRecorder()
	testHandler.ServeHTTP(recorder, req)
	return recorder.Code, recorder.Body.Bytes(), recorder.Header()
}

func call(t *testing.T, role, method, path string, body any) (int, []byte) {
	t.Helper()
	var payload []byte
	if body != nil {
		payload, _ = json.Marshal(body)
	}
	status, raw, _ := request(t, role, method, path, "application/json", payload)
	return status, raw
}

// do calls the API and requires the status.
func do[T any](t *testing.T, want int, role, method, path string, body any) T {
	t.Helper()
	status, raw := call(t, role, method, path, body)
	if status != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, status, want, raw)
	}
	var value T
	if len(raw) > 0 && want != http.StatusNoContent {
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatalf("not JSON: %v: %s", err, raw)
		}
	}
	return value
}

// problem is an error answer, with the findings a refused skill comes with.
type problem struct {
	Code     string         `json:"code"`
	Params   map[string]any `json:"params"`
	Findings []Finding      `json:"findings"`
}

func sample(name string) Input {
	return Input{Name: name, Title: "我的技能", Description: "服务错误率升高时，确定受影响的接口和起止时间。", Category: "测试",
		Instructions: "## 步骤\n1. 看看", Tools: []string{"query_promql"}}
}

func listed(t *testing.T) map[string]Skill {
	t.Helper()
	list := do[struct {
		Items []Skill `json:"items"`
		Total int     `json:"total"`
	}](t, 200, "viewer", "GET", "/api/v1/skills", nil)
	out := map[string]Skill{}
	for _, s := range list.Items {
		if s.Instructions != "" {
			t.Errorf("the list carries the body of %s", s.Name)
		}
		out[s.Name] = s
	}
	return out
}

func audited(t *testing.T) string {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `SELECT action || ' ' || target FROM audit_log WHERE action LIKE 'skills.%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for rows.Next() {
		var line string
		_ = rows.Scan(&line)
		lines = append(lines, line)
	}
	return strings.Join(lines, ",")
}

// Files put into, changed in and removed from the directories take effect on the next pass, the
// user directory wins over the built-in one, and one broken skill costs only itself.
func TestDirectoriesAreTheSource(t *testing.T) {
	setup(t)
	put(t, testBuiltin, "alpha/SKILL.md", skillMD("alpha", "测试技能", "内置的甲"))
	put(t, testBuiltin, "alpha/references/errno.md", "错误号表")
	put(t, testBuiltin, "beta/SKILL.md", skillMD("beta"))
	put(t, testBuiltin, "broken/SKILL.md", "没有 front matter")
	put(t, testBuiltin, "renamed/SKILL.md", skillMD("another-name"))
	put(t, testBuiltin, "empty/readme.md", "没有 SKILL.md")
	put(t, testBuiltin, ".incoming-1/SKILL.md", skillMD("hidden"))
	put(t, testBuiltin, "loose.md", skillMD("loose"))
	reload(t)
	got := listed(t)
	if len(got) != 2 || got["alpha"].Source != SourceBuiltin || got["alpha"].Title != "内置的甲" || !got["alpha"].Enabled ||
		!slices.Equal(got["alpha"].Files, []string{"references/errno.md"}) || got["beta"].Name != "beta" {
		t.Fatalf("after adding files: %+v", got)
	}

	// Added in the user directory under the same name: it replaces the built-in one.
	put(t, testUser, "alpha/SKILL.md", skillMD("alpha", "测试技能", "自己的甲"))
	reload(t)
	if a := listed(t)["alpha"]; a.Source != SourceUser || a.Title != "自己的甲" || !a.OverridesBuiltin || len(a.Files) != 0 {
		t.Fatalf("the user directory did not win: %+v", a)
	}
	// Changed.
	put(t, testUser, "alpha/SKILL.md", skillMD("alpha", "测试技能", "改过的甲"))
	reload(t)
	if a := listed(t)["alpha"]; a.Title != "改过的甲" {
		t.Fatalf("the change did not take effect: %+v", a)
	}
	// Broken while being edited: only this one drops out, and the built-in one shows again.
	put(t, testUser, "alpha/SKILL.md", "---\nname: alpha\n")
	reload(t)
	if got := listed(t); len(got) != 2 || got["alpha"].Source != SourceBuiltin {
		t.Fatalf("a broken user skill: %+v", got)
	}
	// Removed.
	if err := os.RemoveAll(filepath.Join(testBuiltin, "beta")); err != nil {
		t.Fatal(err)
	}
	reload(t)
	if got := listed(t); len(got) != 1 || got["beta"].Name != "" {
		t.Fatalf("after removing a directory: %+v", got)
	}

	// A directory that cannot be listed keeps what was loaded instead of emptying the catalog.
	blocked := New(testPool, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Dirs: []Dir{{testBuiltin, SourceBuiltin}, {filepath.Join(testBuiltin, "loose.md"), SourceUser}}})
	if err := blocked.Reload(); err == nil {
		t.Error("a path that is a file was read as an empty directory")
	}
}

func TestConsoleWritesTheUserDirectory(t *testing.T) {
	setup(t)
	put(t, testBuiltin, "shipped/SKILL.md", skillMD("shipped"))
	put(t, testBuiltin, "shipped/references/errno.md", "错误号表")
	reload(t)

	// Refused with the rules it breaks; nothing is written.
	bad := sample("Bad Name")
	bad.Description = "排查"
	status, raw := call(t, "admin", "POST", "/api/v1/skills", bad)
	var refused problem
	_ = json.Unmarshal(raw, &refused)
	if status != 400 || refused.Code != "skills.invalid" || !slices.Equal(rulesOf(refused.Findings, LevelError), []string{"description-vague", "name-dir-mismatch", "name-format"}) &&
		!slices.Equal(rulesOf(refused.Findings, LevelError), []string{"description-vague", "name-format"}) {
		t.Fatalf("a bad skill: %d %s", status, raw)
	}
	if items, _ := os.ReadDir(testUser); len(items) != 0 {
		t.Fatalf("a refused skill left files: %v", items)
	}

	created := do[Skill](t, 201, "admin", "POST", "/api/v1/skills", sample("mine"))
	if created.Name != "mine" || created.Title != "我的技能" || created.Source != SourceUser || !created.Enabled ||
		created.Category != "测试" || !slices.Equal(created.Tools, []string{"query_promql"}) || created.Instructions != "## 步骤\n1. 看看" {
		t.Fatalf("created = %+v", created)
	}
	if _, err := os.Stat(filepath.Join(testUser, "mine", skillFile)); err != nil {
		t.Fatal("the skill is not in the user directory: ", err)
	}
	if status, _ := call(t, "admin", "POST", "/api/v1/skills", sample("mine")); status != 409 {
		t.Errorf("same name again: status %d, want 409", status)
	}

	// An edit keeps the files beside SKILL.md and the fields the editor does not show; a rename moves
	// the directory and the state with it.
	put(t, testUser, "mine/references/notes.md", "笔记")
	put(t, testUser, "mine/SKILL.md", strings.Replace(string(mustRead(t, filepath.Join(testUser, "mine", skillFile))), "metadata:", "license: MIT\nmetadata:", 1))
	reload(t)
	do[Skill](t, 200, "admin", "POST", "/api/v1/skills/mine/disable", nil)
	changed := sample("mine-2")
	changed.Instructions = "新的正文，见 [笔记](references/notes.md)"
	updated := do[Skill](t, 200, "admin", "PUT", "/api/v1/skills/mine", changed)
	if updated.Name != "mine-2" || updated.Enabled || updated.Instructions != changed.Instructions || !slices.Equal(updated.Files, []string{"references/notes.md"}) {
		t.Fatalf("updated = %+v", updated)
	}
	if text := string(mustRead(t, filepath.Join(testUser, "mine-2", skillFile))); !strings.Contains(text, "license: MIT") {
		t.Errorf("the edit dropped a field it does not show:\n%s", text)
	}
	if status, _ := call(t, "viewer", "GET", "/api/v1/skills/mine", nil); status != 404 {
		t.Errorf("the old name: status %d, want 404", status)
	}

	// A built-in skill is read-only, can be switched off, and copies into the user directory whole.
	for _, req := range [][2]string{{"PUT", "/api/v1/skills/shipped"}, {"DELETE", "/api/v1/skills/shipped"}} {
		status, raw := call(t, "admin", req[0], req[1], sample("shipped"))
		var p problem
		_ = json.Unmarshal(raw, &p)
		if status != 409 || p.Code != "skills.readonly" {
			t.Errorf("%s a built-in skill: %d %s", req[0], status, raw)
		}
	}
	if off := do[Skill](t, 200, "admin", "POST", "/api/v1/skills/shipped/disable", nil); off.Enabled {
		t.Error("disable did not take effect")
	}
	copied := do[Skill](t, 201, "admin", "POST", "/api/v1/skills/shipped/copy", nil)
	if copied.Name != "shipped-copy" || copied.Source != SourceUser || copied.Title != "测试技能（副本）" || !slices.Equal(copied.Files, []string{"references/errno.md"}) {
		t.Fatalf("copy = %+v", copied)
	}

	do[struct{}](t, 204, "admin", "DELETE", "/api/v1/skills/mine-2", nil)
	if _, err := os.Stat(filepath.Join(testUser, "mine-2")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the deleted skill is still on disk")
	}
	if items, _ := os.ReadDir(testUser); len(items) != 1 {
		t.Errorf("something was left in the user directory: %v", items)
	}
	if got, want := audited(t), "skills.create skill:mine,skills.disable skill:mine,skills.update skill:mine-2,"+
		"skills.disable skill:shipped,skills.copy skill:shipped-copy,skills.delete skill:mine-2"; got != want {
		t.Errorf("audit = %s", got)
	}

	// Only admins write; everyone reads and downloads.
	for _, role := range []string{"viewer", "operator"} {
		for _, req := range [][2]string{
			{"POST", "/api/v1/skills"}, {"PUT", "/api/v1/skills/shipped-copy"}, {"DELETE", "/api/v1/skills/shipped-copy"},
			{"POST", "/api/v1/skills/shipped/enable"}, {"POST", "/api/v1/skills/shipped/disable"},
			{"POST", "/api/v1/skills/shipped/copy"}, {"POST", "/api/v1/skills/upload"},
		} {
			if status, _ := call(t, role, req[0], req[1], sample("y")); status != 403 {
				t.Errorf("%s %s %s: status %d, want 403", role, req[0], req[1], status)
			}
		}
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestUploadAndDownload(t *testing.T) {
	setup(t)
	put(t, testBuiltin, "shipped/SKILL.md", skillMD("shipped"))
	reload(t)
	upload := func(query string, data []byte) (int, problem, struct {
		Skill    Skill     `json:"skill"`
		Findings []Finding `json:"findings"`
	}) {
		status, raw, _ := request(t, "admin", "POST", "/api/v1/skills/upload"+query, "application/zip", data)
		var p problem
		var ok struct {
			Skill    Skill     `json:"skill"`
			Findings []Finding `json:"findings"`
		}
		_ = json.Unmarshal(raw, &p)
		_ = json.Unmarshal(raw, &ok)
		return status, p, ok
	}
	pack := func(name, body string) []byte {
		return zipOf(t, zipFile{name: name + "/SKILL.md", content: skillMD(name, "看看", body)},
			zipFile{name: name + "/scripts/check.sh", content: "#!/bin/sh\necho ok\n"})
	}

	status, _, ok := upload("", pack("nginx-5xx", "第一版"))
	if status != 201 || ok.Skill.Name != "nginx-5xx" || ok.Skill.Source != SourceUser || !slices.Equal(ok.Skill.Files, []string{"scripts/check.sh"}) ||
		!slices.Equal(rulesOf(ok.Findings, LevelWarning), []string{"scripts-unreferenced"}) {
		t.Fatalf("upload: %d %+v", status, ok)
	}

	// The same name again asks first, and changes nothing until told to overwrite.
	status, p, _ := upload("", pack("nginx-5xx", "第二版"))
	if status != 409 || p.Code != "skills.exists" || p.Params["name"] != "nginx-5xx" {
		t.Fatalf("upload over an existing skill: %d %+v", status, p)
	}
	if got := do[Skill](t, 200, "viewer", "GET", "/api/v1/skills/nginx-5xx", nil); !strings.Contains(got.Instructions, "第一版") {
		t.Fatalf("the refused upload changed the skill: %+v", got)
	}
	if status, _, ok := upload("?overwrite=true", pack("nginx-5xx", "第二版")); status != 201 || !strings.Contains(ok.Skill.Instructions, "第二版") {
		t.Fatalf("overwrite: %d %+v", status, ok)
	}

	// A built-in name may be uploaded: it replaces the built-in skill, and says so.
	if status, _, ok := upload("", pack("shipped", "自己的版本")); status != 201 || !ok.Skill.OverridesBuiltin ||
		!slices.Contains(rulesOf(ok.Findings, LevelWarning), "overrides-builtin") {
		t.Fatalf("upload over a built-in skill: %d %+v", status, ok)
	}

	// Refused: an archive that reaches outside, and a skill that breaks the rules. Neither leaves anything.
	before, _ := os.ReadDir(testUser)
	for name, data := range map[string][]byte{
		"traversal": zipOf(t, zipFile{name: "SKILL.md", content: skillMD("evil")}, zipFile{name: "../../evil.md", content: "x"}),
		"bad skill": zipOf(t, zipFile{name: "wrong/SKILL.md", content: skillMD("Wrong Name")}),
		"bad link":  zipOf(t, zipFile{name: "SKILL.md", content: skillMD("linked") + "见 [表](references/none.md)\n"}),
	} {
		status, p, _ := upload("", data)
		if status != 400 || p.Code != "skills.invalid" || !hasErrors(p.Findings) {
			t.Errorf("%s: %d %+v", name, status, p)
		}
	}
	if after, _ := os.ReadDir(testUser); len(after) != len(before) {
		t.Errorf("a refused upload left files: %v", after)
	}
	if status, _, _ := request(t, "admin", "POST", "/api/v1/skills/upload", "application/zip", make([]byte, maxZipBytes+1)); status != 413 {
		t.Errorf("an archive over the limit: status %d, want 413", status)
	}
	if status, _, _ := request(t, "admin", "POST", "/api/v1/skills/upload", "application/json", []byte("{}")); status != 415 {
		t.Errorf("not a zip: status %d, want 415", status)
	}

	// What is downloaded is the skill's directory, and uploads again as it is.
	status, raw, header := request(t, "viewer", "GET", "/api/v1/skills/nginx-5xx/download", "", nil)
	if status != 200 || header.Get("Content-Type") != "application/zip" || !strings.Contains(header.Get("Content-Disposition"), "nginx-5xx.zip") {
		t.Fatalf("download: %d %v", status, header)
	}
	do[struct{}](t, 204, "admin", "DELETE", "/api/v1/skills/nginx-5xx", nil)
	if status, _, ok := upload("", raw); status != 201 || !strings.Contains(ok.Skill.Instructions, "第二版") || len(ok.Skill.Files) != 1 {
		t.Fatalf("upload of a download: %d %+v", status, ok)
	}
	if got := audited(t); strings.Count(got, "skills.upload skill:nginx-5xx") != 3 || !strings.Contains(got, "skills.upload skill:shipped") {
		t.Errorf("audit = %s", got)
	}
}

func TestToolsListAndLoad(t *testing.T) {
	setup(t)
	ctx := context.Background()
	if tools, note, err := testModule.Tools(ctx); err != nil || len(tools) != 0 || note != "" {
		t.Fatalf("no skills: %v %q %v", tools, note, err)
	}
	put(t, testBuiltin, "often/SKILL.md", skillMD("often", "测试技能", "常用的（甲）")+"见 [错误码](references/errno.md)\n")
	put(t, testBuiltin, "often/references/errno.md", "1236 是位点问题")
	put(t, testBuiltin, "often/references/big.txt", strings.Repeat("x", maxReadBytes+1))
	put(t, testBuiltin, "often/assets/blob.png", "\xff\xfe\x00")
	put(t, testBuiltin, "seldom/SKILL.md", skillMD("seldom"))
	put(t, testBuiltin, "off/SKILL.md", skillMD("off"))
	put(t, filepath.Dir(testBuiltin), "outside.md", "不该读到")
	defer os.Remove(filepath.Join(filepath.Dir(testBuiltin), "outside.md"))
	reload(t)
	do[Skill](t, 200, "admin", "POST", "/api/v1/skills/off/disable", nil)

	tools, note, err := testModule.Tools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "load_skill" || tools[0].MinRole != "viewer" ||
		tools[0].Source != "skill" || !tools[0].ReadOnly || tools[0].TurnState != agent.TurnStateSets {
		t.Fatalf("tools = %+v %v", tools, err)
	}
	// Only name and description reach the prompt: the body waits until the skill is asked for.
	if want := agent.SkillCatalogHeading + "\n- often：服务错误率升高时，确定受影响的接口和起止时间。\n- seldom：服务错误率升高时，确定受影响的接口和起止时间。"; note != want {
		t.Errorf("note = %q, want %q", note, want)
	}
	run := func(args map[string]string) (string, error) {
		raw, _ := json.Marshal(args)
		result, err := tools[0].Run(ctx, auth.User{Role: "viewer"}, raw)
		return result.Content, err
	}
	content, err := run(map[string]string{"name": "often"})
	if err != nil || !strings.Contains(content, "1. 用 `query_promql` 看看") || !strings.Contains(content, "references/errno.md") || strings.Contains(content, "1236") {
		t.Fatalf("load = %q %v", content, err)
	}
	// By the title people know it by, whichever parentheses are typed.
	if content, err := run(map[string]string{"name": " 常用的(甲) "}); err != nil || !strings.Contains(content, "看看") {
		t.Fatalf("load by title = %q %v", content, err)
	}
	if got := listed(t)["often"]; got.Uses != 2 || got.LastUsedAt == nil {
		t.Errorf("after two loads: uses %d, last used %v", got.Uses, got.LastUsedAt)
	}
	if content, err := run(map[string]string{"name": "often", "file": "references/errno.md"}); err != nil || !strings.Contains(content, "1236 是位点问题") {
		t.Fatalf("file = %q %v", content, err)
	}
	if got := listed(t)["often"]; got.Uses != 2 {
		t.Errorf("reading a file counted as a use: %d", got.Uses)
	}
	var userErr *agent.UserError
	for _, file := range []string{"../../outside.md", "../outside.md", "missing.md", "references/big.txt", "assets/blob.png", "SKILL.md", "/etc/passwd"} {
		if content, err := run(map[string]string{"name": "often", "file": file}); !errors.As(err, &userErr) {
			t.Errorf("file %q: content %q, err %v, want a UserError", file, content, err)
		}
	}
	for _, name := range []string{"nothing-like-it", "off"} {
		if _, err := run(map[string]string{"name": name}); !errors.As(err, &userErr) || !strings.Contains(err.Error(), "often") {
			t.Errorf("load %q: err = %v, want a UserError listing the available skills", name, err)
		}
	}
}

// The source an evaluation uses: the same answers from the files alone, and an error rather than a
// run that is quietly missing skills.
func TestStatic(t *testing.T) {
	source, err := Static(Dir{shippedDir, SourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	tools, note, err := source.Tools(context.Background())
	if err != nil || len(tools) != 2 || tools[1].Name != "run_skill_tool" ||
		tools[1].TurnState != agent.TurnStateNeeds || !strings.Contains(note, "- mysql-replication：") {
		t.Fatalf("tools = %+v, note = %q, err = %v", tools, note, err)
	}
	for _, name := range []string{"mysql-replication", "MySQL 复制排查"} {
		raw, _ := json.Marshal(map[string]string{"name": name})
		result, err := tools[0].Run(context.Background(), auth.User{Role: "viewer"}, raw)
		if err != nil || !strings.Contains(result.Content, "## 判断依据") || !strings.Contains(result.Content, "- replica_status：") {
			t.Fatalf("load %q = %q %v", name, result.Content, err)
		}
	}
	dir := t.TempDir()
	if _, err := Static(Dir{dir, SourceBuiltin}); err == nil {
		t.Error("no skills at all was not an error")
	}
	put(t, dir, "good/SKILL.md", skillMD("good"))
	put(t, dir, "bad/SKILL.md", "没有 front matter")
	if _, err := Static(Dir{dir, SourceBuiltin}); err == nil {
		t.Error("a skipped skill was not an error")
	}
}

// The skills an earlier version kept in the database become files once, with what was known about them.
func TestExportLegacy(t *testing.T) {
	setup(t)
	ctx := context.Background()
	put(t, testBuiltin, "mysql-replication/SKILL.md", skillMD("mysql-replication", "测试技能", "MySQL 复制排查"))
	reload(t)
	for _, sql := range []string{
		`DROP TABLE IF EXISTS skills`,
		`CREATE TABLE skills (id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name TEXT NOT NULL UNIQUE, description TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '', instructions TEXT NOT NULL, tools TEXT[] NOT NULL DEFAULT '{}', builtin BOOLEAN NOT NULL DEFAULT false,
			enabled BOOLEAN NOT NULL DEFAULT true, uses BIGINT NOT NULL DEFAULT 0, last_used_at TIMESTAMPTZ, owner TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`INSERT INTO skills (name, description, instructions, builtin, enabled, uses) VALUES ('MySQL 复制排查', '内置', '内置正文', true, false, 9)`,
		`INSERT INTO skills (name, description, category, instructions, tools, uses, last_used_at) VALUES
			('Nginx 5xx 排查', 'Nginx 返回 5xx 增多时，区分是上游故障还是自身问题。', '中间件', '## 步骤' || chr(10) || '1. 看日志', '{query_logql,query_promql}', 4, now())`,
		`INSERT INTO skills (name, description, instructions, enabled) VALUES ('值班交接', '短', '交接时看什么', false)`,
		`INSERT INTO skills (name, description, instructions) VALUES ('Redis 排查', 'Redis 变慢或报错时，确定是内存、连接数还是慢命令造成的。', '库里的正文')`,
	} {
		if _, err := testPool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	// A directory that already has the name one of them would get holds another skill.
	put(t, testUser, "redis/SKILL.md", skillMD("redis", "看看", "目录里原有的正文"))
	if err := testModule.ExportLegacy(ctx); err != nil {
		t.Fatal(err)
	}
	var left bool
	if err := testPool.QueryRow(ctx, `SELECT to_regclass('public.skills') IS NOT NULL`).Scan(&left); err != nil || left {
		t.Fatalf("the old table is still there: %v %v", left, err)
	}
	got := listed(t)
	if b := got["mysql-replication"]; b.Enabled || b.Uses != 9 || b.Source != SourceBuiltin {
		t.Errorf("the built-in skill lost its state: %+v", b)
	}
	n := do[Skill](t, 200, "viewer", "GET", "/api/v1/skills/nginx-5xx", nil)
	if n.Title != "Nginx 5xx 排查" || n.Category != "中间件" || !slices.Equal(n.Tools, []string{"query_logql", "query_promql"}) ||
		n.Instructions != "## 步骤\n1. 看日志" || n.Uses != 4 || n.LastUsedAt == nil || !n.Enabled || n.Source != SourceUser {
		t.Errorf("exported skill = %+v", n)
	}
	// One that does not pass the rules is written all the same, for a person to fix: nothing is lost.
	var written string
	items, _ := os.ReadDir(testUser)
	for _, item := range items {
		if text := string(mustRead(t, filepath.Join(testUser, item.Name(), skillFile))); strings.Contains(text, "值班交接") {
			written = text
		}
	}
	if !strings.Contains(written, "交接时看什么") || len(got) != 4 {
		t.Errorf("the skill with a short description: file %q, listed %d", written, len(got))
	}
	if kept := do[Skill](t, 200, "viewer", "GET", "/api/v1/skills/redis", nil); !strings.Contains(kept.Instructions, "目录里原有的正文") {
		t.Errorf("the export overwrote a skill that was there: %+v", kept)
	}
	if moved := do[Skill](t, 200, "viewer", "GET", "/api/v1/skills/skill-4", nil); moved.Title != "Redis 排查" || moved.Instructions != "库里的正文" {
		t.Errorf("the skill whose name was taken = %+v", moved)
	}
	// A second start has nothing to do.
	if err := testModule.ExportLegacy(ctx); err != nil {
		t.Fatal(err)
	}
}
