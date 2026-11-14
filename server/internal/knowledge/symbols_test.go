package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type definitionsResponse struct {
	Items []SymbolDef `json:"items"`
	Total int         `json:"total"`
}

type referencesResponse struct {
	Items []SymbolRef `json:"items"`
	Total int         `json:"total"`
	Files int         `json:"files"`
}

// The symbol index follows the files of a source: built at the first sync, rebuilt for a file that
// changes, emptied for a file that goes, and gone with the source.
func TestSymbolIndexFollowsTheFiles(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.startRepoSync()
	server, web := newGitServer(t, "")
	server.commit(map[string]*string{
		"pool/pool.go":   str("package pool\n\n// Pool hands out connections.\ntype Pool struct{ size int }\n\n// Acquire takes a connection.\nfunc (p *Pool) Acquire() error {\n\treturn nil\n}\n"),
		"api/handler.go": str("package api\n\nfunc Serve(p *pool.Pool) {\n\tif err := p.Acquire(); err != nil {\n\t\tpanic(err)\n\t}\n}\n"),
		"jobs/worker.py": str("def drain(pool):\n    pool.Acquire()\n"),
	})
	body, _ := json.Marshal(map[string]any{"name": "gateway", "url": web.URL + "/gateway.git", "branch": "master"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()
	lookup := func(kind, name string, into any) {
		t.Helper()
		decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/symbols/"+kind+"?repo=1&name="+name, nil, ""), into)
	}

	var defs definitionsResponse
	lookup("definitions", "Acquire", &defs)
	if defs.Total != 1 || defs.Items[0].Path != "pool/pool.go" || defs.Items[0].Container != "Pool" || defs.Items[0].Kind != "method" ||
		defs.Items[0].StartLine != 6 || defs.Items[0].EndLine != 9 || defs.Items[0].Signature != "func (p *Pool) Acquire() error {" {
		t.Fatalf("definitions of Acquire: %+v", defs)
	}
	var refs referencesResponse
	lookup("references", "Acquire", &refs)
	var got []string
	for _, r := range refs.Items {
		got = append(got, r.Path+":"+itoa(int64(r.Line))+" in "+r.In)
	}
	if refs.Total != 2 || refs.Files != 2 || !slices.Equal(got, []string{"api/handler.go:4 in Serve", "jobs/worker.py:2 in drain"}) {
		t.Fatalf("references of Acquire: %d in %d files, %q", refs.Total, refs.Files, got)
	}
	if !strings.Contains(refs.Items[0].Text, "p.Acquire()") {
		t.Fatalf("reference line: %q", refs.Items[0].Text)
	}

	// The method is renamed and the Python file removed.
	server.commit(map[string]*string{
		"pool/pool.go":   str("package pool\n\ntype Pool struct{ size int }\n\nfunc (p *Pool) Take() error {\n\treturn nil\n}\n"),
		"jobs/worker.py": nil,
	})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("sync: %d", rec.Code)
	}
	env.waitSynced()
	lookup("definitions", "Acquire", &defs)
	lookup("references", "Acquire", &refs)
	if defs.Total != 0 || refs.Total != 1 || refs.Items[0].Path != "api/handler.go" {
		t.Fatalf("after the change: %d definitions, references %+v", defs.Total, refs.Items)
	}
	lookup("definitions", "Take", &defs)
	if defs.Total != 1 {
		t.Fatalf("the renamed method is not indexed: %+v", defs)
	}

	if rec := env.do("admin", http.MethodDelete, "/api/v1/knowledge/repos/1", nil, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	var symbols, references int
	_ = env.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM knowledge_symbols), (SELECT count(*) FROM knowledge_symbol_refs)`).Scan(&symbols, &references)
	if symbols != 0 || references != 0 {
		t.Fatalf("after the source went: %d symbols, %d references", symbols, references)
	}
}

// Go references keep what other declarations may be (selectors, names from other files) and leave
// out what cannot be: locals, parameters, package names, standard library names, predeclared identifiers.
func TestGoReferencesLeaveOutLocals(t *testing.T) {
	_, refs, err := goUnits(`package srv

import "net/http"

func Handle(w http.ResponseWriter, req *http.Request) {
	count := len(req.Header)
	render(w, count, defaultLimit)
	req.Context()
}
`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range refs {
		got = append(got, r.name)
	}
	slices.Sort(got)
	if want := []string{"Context", "Header", "defaultLimit", "render"}; !slices.Equal(got, want) {
		t.Fatalf("references %q, want %q", got, want)
	}
}
