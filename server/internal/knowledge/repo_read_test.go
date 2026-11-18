package knowledge

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"

	"picus/internal/gitfetch/gitfetchtest"
)

// Code is read at a version from the Git server: a file's lines, a directory, a search and the
// diff between two versions, each answer naming the commit it read; a secret file is never read.
func TestReadCodeAtVersion(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	first := s.Commit("first", map[string]*string{
		"pool/pool.go":    str("package pool\n\nfunc Get() error {\n\treturn nil\n}\n"),
		"deploy/prod.env": str("KEY=hunter2\n"),
	})
	s.Tag("1.0.0", "")
	second := s.Commit("exhausted", map[string]*string{"pool/pool.go": str("package pool\n\nfunc Get() error {\n\treturn errExhausted\n}\n")})
	s.Tag("1.1.0", "")
	// env is allowed by the rules: the secret file is kept out by the secret patterns alone.
	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.0", "extensions": []string{"go", "env"}})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}

	var file fileAnswer
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/file?path=pool/pool.go&line=3&lines=2", nil, ""), &file)
	if file.Commit != first || file.Text != "func Get() error {\n\treturn nil\n" || file.StartLine != 3 || file.EndLine != 4 || file.NextLine != 5 || file.EOF {
		t.Fatalf("file at the version in use: %+v", file)
	}
	if rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/file?path=deploy/prod.env", nil, ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "repo_path_excluded") {
		t.Fatalf("secret file: %d %s", rec.Code, rec.Body.String())
	}

	var tree treeAnswer
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/tree?rev=1.1.0&path=pool", nil, ""), &tree)
	if tree.Commit != second || len(tree.Entries) != 1 || tree.Entries[0].Name != "pool.go" {
		t.Fatalf("tree: %+v", tree)
	}

	var found searchAnswer
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/search?rev=1.1.0&q=ERREXHAUSTED", nil, ""), &found)
	if found.Commit != second || !found.ScanComplete || len(found.Matches) != 1 || found.Matches[0].Path != "pool/pool.go" || found.Matches[0].Line != 4 {
		t.Fatalf("search: %+v", found)
	}
	// A page that ends inside a file goes on from the line after the last match it returned.
	var page searchAnswer
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/search?q=func+Get|return&regex=1&limit=1", nil, ""), &page)
	if len(page.Matches) != 1 || page.Matches[0].Line != 3 || page.ScanComplete || page.NextFrom == nil || *page.NextFrom != "pool/pool.go" || page.NextFromLine != 3 {
		t.Fatalf("first page: %+v", page)
	}
	var rest searchAnswer
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/search?q=func+Get|return&regex=1&limit=1&rev="+page.Commit+"&from=pool/pool.go&from_line=3", nil, ""), &rest)
	if len(rest.Matches) != 1 || rest.Matches[0].Line != 4 {
		t.Fatalf("second page: %+v", rest)
	}
	var none searchAnswer
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/search?q=hunter2", nil, ""), &none)
	if len(none.Matches) != 0 || !none.ScanComplete {
		t.Fatalf("a secret file was searched: %+v", none)
	}

	var diff struct {
		From, To string
		Files    []diffFile
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/compare?from=1.0.0&to=1.1.0", nil, ""), &diff)
	if diff.From != first || diff.To != second || len(diff.Files) != 1 || !strings.Contains(diff.Files[0].Diff, "+\treturn errExhausted") {
		t.Fatalf("compare: %+v", diff)
	}
}

// A Git server that cannot be reached is said so, apart from other failures.
func TestReadCodeUnreachable(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO knowledge_repos (name, url, branch, created_by, sync_requested, history_status)
		VALUES ('gone', $1, 'master', 'admin', false, 'ok')`, "http://"+addr+"/repo.git"); err != nil {
		t.Fatal(err)
	}
	rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/file?path=a.go&rev=master", nil, "")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "knowledge.repo_unreachable") {
		t.Fatalf("unreachable: %d %s", rec.Code, rec.Body.String())
	}
}

// A line longer than one answer is cut at a UTF-8 boundary and continued from where it was cut.
func TestSliceLinesContinuesLongLine(t *testing.T) {
	data := []byte("short\n" + strings.Repeat("é", 10) + "\nend")
	text, start, end, next, offset, eof := sliceLines(data, 2, 0, 10, 5)
	if text != "éé" || start != 2 || end != 2 || next != 2 || offset != 4 || eof {
		t.Fatalf("first part: %q %d %d %d %d %v", text, start, end, next, offset, eof)
	}
	text, _, _, next, offset, _ = sliceLines(data, 2, 18, 10, 5)
	if text != "é\n" || next != 3 || offset != 0 {
		t.Fatalf("rest of the line: %q %d %d", text, next, offset)
	}
}
