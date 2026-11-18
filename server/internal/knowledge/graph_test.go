package knowledge

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"picus/internal/gitfetch/gitfetchtest"
)

type testCall struct {
	Path   string    `json:"path"`
	Line   int       `json:"line"`
	Text   string    `json:"text"`
	Caller *graphDef `json:"caller"`
	Target *graphDef `json:"target"`
	Reason string    `json:"reason"`
	Name   string    `json:"name"`
	Depth  int       `json:"depth"`
}

// The sync builds the graph of the version it reads: calls through an import resolve to the
// imported package's declaration, a call on an unknown receiver only gets candidates, imports
// resolve to files, and a search match carries the declaration it sits in. A new commit is
// published whole; files that did not change are not parsed again.
func TestCodeGraph(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	s.Commit("first", map[string]*string{
		"go.mod":       str("module example.com/shop\n\ngo 1.24\n"),
		"pool/pool.go": str("package pool\n\nfunc Get() error {\n\treturn nil\n}\n\nfunc Run() {}\n"),
		"api/api.go":   str("package api\n\nimport \"example.com/shop/pool\"\n\nfunc Handle() error {\n\tfactory().Run()\n\treturn pool.Get()\n}\n\nfunc Run() {}\n"),
		"web/app.py":   str("from util import parse\n\ndef main():\n    return parse()\n"),
		"web/util.py":  str("def parse():\n    return 1\n"),
	})
	body, _ := json.Marshal(map[string]any{"name": "shop", "url": s.URL + "/repo.git", "branch": "master"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	synced := env.waitSynced()
	if synced.GraphCommit == "" || synced.Stats.GraphError != "" {
		t.Fatalf("graph not built: %+v", synced)
	}

	var callers struct {
		Commit string     `json:"commit"`
		Calls  []testCall `json:"calls"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/graph/calls?name=Get&path=pool/pool.go&direction=callers&lines=1", nil, ""), &callers)
	if callers.Commit != synced.GraphCommit || len(callers.Calls) != 1 || callers.Calls[0].Path != "api/api.go" || callers.Calls[0].Line != 7 ||
		callers.Calls[0].Caller == nil || callers.Calls[0].Caller.Name != "Handle" || !strings.Contains(callers.Calls[0].Text, "pool.Get()") {
		t.Fatalf("callers of Get: %+v", callers)
	}
	var callees struct {
		Calls []testCall `json:"calls"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/graph/calls?name=Handle&direction=callees", nil, ""), &callees)
	byName := map[string]testCall{}
	for _, c := range callees.Calls {
		byName[c.Name] = c
	}
	if get := byName["Get"]; get.Target == nil || get.Target.Path != "pool/pool.go" {
		t.Fatalf("Handle → pool.Get not resolved: %+v", callees)
	}
	// factory().Run(): the receiver is unknown, so neither Run is taken for it.
	if run := byName["Run"]; run.Target != nil || run.Reason == "" {
		t.Fatalf("a call on an unknown receiver was resolved: %+v", run)
	}
	var pyCallees struct {
		Calls []testCall `json:"calls"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/graph/calls?name=main&direction=callees", nil, ""), &pyCallees)
	if len(pyCallees.Calls) != 1 || pyCallees.Calls[0].Target == nil || pyCallees.Calls[0].Target.Path != "web/util.py" {
		t.Fatalf("python call through from-import: %+v", pyCallees)
	}

	var importers struct {
		Imports []struct {
			Path string `json:"path"`
		} `json:"imports"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/graph/imports?path=pool/pool.go&direction=imported_by", nil, ""), &importers)
	if len(importers.Imports) != 1 || importers.Imports[0].Path != "api/api.go" {
		t.Fatalf("imported by: %+v", importers)
	}

	var found searchAnswer
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/search?q=pool.Get", nil, ""), &found)
	if len(found.Matches) != 1 || found.Matches[0].Symbol != "Handle" {
		t.Fatalf("search match without its symbol: %+v", found)
	}

	// A second commit changes one file: the graph moves to it whole, the others are reused.
	second := s.Commit("second", map[string]*string{"pool/pool.go": str("package pool\n\nfunc Get() error {\n\treturn errBusy\n}\n\nfunc Run() {}\n")})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code/100 != 2 {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body.String())
	}
	resynced := env.waitSynced()
	if resynced.GraphCommit != second || resynced.Graph == nil || resynced.Graph.Stats.Reused != 3 {
		t.Fatalf("second graph: %+v %+v", resynced, resynced.Graph)
	}
	var snapshots int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*) FROM code_snapshots`).Scan(&snapshots); err != nil || snapshots != 1 {
		t.Fatalf("snapshots: %d %v", snapshots, err)
	}
	if rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/graph/definitions?name=Get&rev="+synced.GraphCommit, nil, ""); rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "knowledge.graph_not_built") {
		t.Fatalf("an old commit answered from the new graph: %d %s", rec.Code, rec.Body.String())
	}

	// Excluding a directory takes the graph down at once: nothing of the old rules stays visible.
	body, _ = json.Marshal(map[string]any{"name": "shop", "url": s.URL + "/repo.git", "branch": "master", "exclude_paths": []string{"api"}, "interval_minutes": 0})
	if rec := env.do("admin", http.MethodPut, "/api/v1/knowledge/repos/1", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	// Either no graph yet, or one rebuilt under the new rules: never Handle from api/.
	if rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/graph/definitions?name=Handle", nil, ""); rec.Code == http.StatusOK {
		var defs struct {
			Definitions []graphDef `json:"definitions"`
		}
		decode(t, rec, &defs)
		if len(defs.Definitions) != 0 {
			t.Fatalf("the graph of the old rules is still answered: %+v", defs)
		}
	}
}
