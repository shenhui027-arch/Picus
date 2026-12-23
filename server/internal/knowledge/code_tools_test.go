package knowledge

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/gitfetch/gitfetchtest"
	"picus/internal/httpapi"
)

// The agent's code tools against the real routes: a search finds the logged error at the version
// in use, read_code reads around it, code_calls goes up to the caller, find_definition names the
// source without being told it; each hit carries a ref and a link to the code page.
func TestCodeToolsReadTheRepository(t *testing.T) {
	env := newTestEnv(t)
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	env.startRepoSync()
	s.Commit("first", map[string]*string{
		"go.mod":         str("module example.com/shop\n\ngo 1.24\n"),
		"pool/pool.go":   str("package pool\n\nimport \"errors\"\n\nfunc Get() error {\n\treturn errors.New(\"pool exhausted\")\n}\n"),
		"api/api.go":     str("package api\n\nimport \"example.com/shop/pool\"\n\nfunc Handle() error {\n\treturn pool.Get()\n}\n"),
		"deploy/db.yaml": str("db:\n  host: pg\n  password=hunter2-prod\n"),
	})
	body, _ := json.Marshal(map[string]any{"name": "shop", "url": s.URL + "/repo.git", "branch": "master"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	synced := env.waitSynced()
	tools := agenttools.Builtin(httpapi.ReadOnly(env.module), nil, nil)
	viewer := auth.User{ID: 3, Username: "viewer", Role: "viewer"}
	run := func(name, args string) string {
		t.Helper()
		for _, tool := range tools {
			if tool.Name == name {
				res, err := tool.Run(t.Context(), viewer, json.RawMessage(args))
				if err != nil {
					t.Fatalf("%s(%s): %v", name, args, err)
				}
				return res.Content
			}
		}
		t.Fatalf("no tool %s", name)
		return ""
	}
	link := "/knowledge/repos/1/code?"

	found := run("search_code", `{"repo":"shop","query":"pool exhausted"}`)
	if !strings.Contains(found, `"pool/pool.go"`) || !strings.Contains(found, `"symbol":"Get"`) || !strings.Contains(found, link) || !strings.Contains(found, synced.GraphCommit[:12]) {
		t.Fatalf("search_code: %s", found)
	}
	read := run("read_code", `{"repo":"shop","path":"pool/pool.go","line":5,"lines":3}`)
	if !strings.Contains(read, "func Get() error") || !strings.Contains(read, "pool exhausted") || !strings.Contains(read, link) {
		t.Fatalf("read_code: %s", read)
	}
	callers := run("code_calls", `{"repo":"shop","name":"Get","path":"pool/pool.go","direction":"callers"}`)
	if !strings.Contains(callers, `"api/api.go"`) || !strings.Contains(callers, "Handle") {
		t.Fatalf("code_calls: %s", callers)
	}
	defs := run("find_definition", `{"name":"Handle"}`)
	if !strings.Contains(defs, `"shop"`) || !strings.Contains(defs, `"api/api.go"`) || !strings.Contains(defs, link) {
		t.Fatalf("find_definition: %s", defs)
	}
	// A credential in the code is masked before the lines are numbered: it never reaches the model.
	if config := run("read_code", `{"repo":"shop","path":"deploy/db.yaml"}`); strings.Contains(config, "hunter2-prod") || !strings.Contains(config, "host: pg") {
		t.Fatalf("read_code passed a credential on: %s", config)
	}
	if found := run("search_code", `{"repo":"shop","query":"password"}`); strings.Contains(found, "hunter2-prod") {
		t.Fatalf("search_code passed a credential on: %s", found)
	}
	// The report's evidence names the code the finding cites.
	title, heading, href, ok := agenttools.CodeSource("read_code", read, "pool/pool.go 第 6 行返回 pool exhausted")
	if !ok || !strings.Contains(title, "pool/pool.go") || heading == "" || !strings.HasPrefix(href, link) {
		t.Fatalf("evidence source: %q %q %q %v", title, heading, href, ok)
	}
}
