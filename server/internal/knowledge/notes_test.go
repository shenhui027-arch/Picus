package knowledge

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"picus/internal/gitfetch/gitfetchtest"
)

// Release notes come in as ordinary documents: one with front matter the knowledge base refuses is
// skipped without holding up the others, and a note emptied on the branch leaves the knowledge base.
func TestReleaseNotesAreDocuments(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	s.Commit("first", map[string]*string{
		"main.go":          str("package main\n\nfunc main() {}\n"),
		"CHANGELOG.md":     str("# 1.0.0\n\n修复连接池耗尽。\n"),
		"RELEASE-NOTES.md": str("---\ntype: release\n---\n# 说明\n"),
	})
	s.Tag("1.0.0", "")
	body, _ := json.Marshal(map[string]any{"name": "app", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.0"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	notes := func() []string {
		t.Helper()
		rows, err := env.pool.Query(t.Context(), `SELECT path || ' ' || doc_type FROM knowledge_documents WHERE repo_id = 1 ORDER BY path`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var row string
			_ = rows.Scan(&row)
			out = append(out, row)
		}
		return out
	}
	if synced := env.waitSynced(); synced.Stats.NotesSkipped != 1 || synced.Stats.NotesError != "" {
		t.Fatalf("first sync: %+v", synced.Stats)
	}
	if got := strings.Join(notes(), ","); got != "repos/1/CHANGELOG.md manual" {
		t.Fatalf("notes: %s", got)
	}

	s.Commit("empty", map[string]*string{"CHANGELOG.md": str("\n")})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code/100 != 2 {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()
	if got := notes(); len(got) != 0 {
		t.Fatalf("an emptied note stayed: %v", got)
	}
}
