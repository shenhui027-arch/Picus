package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// tag tags the newest commit; annotated tags carry a message, as releases usually do.
func (g *gitServer) tag(name string, annotated bool) {
	g.t.Helper()
	head, err := g.repo.Head()
	if err != nil {
		g.t.Fatal(err)
	}
	var opts *git.CreateTagOptions
	if annotated {
		opts = &git.CreateTagOptions{Message: name, Tagger: &object.Signature{Name: "t", Email: "t@example.invalid", When: time.Now()}}
	}
	if _, err := g.repo.CreateTag(name, head.Hash(), opts); err != nil {
		g.t.Fatal(err)
	}
}

func TestSortTagsNewestVersionFirst(t *testing.T) {
	got := sortTags([]string{"3.5.9", "nightly", "v3.5.10", "3.5.10-rc1", "3.4", "build-7", "4.0.0"})
	want := []string{"4.0.0", "v3.5.10", "3.5.10-rc1", "3.5.9", "3.4", "nightly", "build-7"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// With a version in use the code is indexed at its tag, and only the release notes come from the
// branch; switching to another version cuts again only the files that differ, and the source says
// which version its index holds.
func TestVersionInUseIndexesTheTag(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.startRepoSync()
	server, web := newGitServer(t, "")
	first := server.commit(map[string]*string{
		"a.go": str("package a\n\nfunc A() {}\n"), "b.go": str("package a\n\nfunc B() { /* one */ }\n"), "CHANGELOG.md": str("# 3.5.15\n"),
	})
	server.tag("3.5.15", true)
	second := server.commit(map[string]*string{"b.go": str("package a\n\nfunc B() { /* two */ }\n"), "CHANGELOG.md": str("# 3.5.16\n")})
	server.tag("3.5.16", false)
	tip := server.commit(map[string]*string{"b.go": str("package a\n\nfunc B() { /* unreleased */ }\n"), "CHANGELOG.md": str("# 3.5.17\n\n修复 B\n")})

	var check struct {
		OK     bool     `json:"ok"`
		Commit string   `json:"commit"`
		Tags   []string `json:"tags"`
	}
	body, _ := json.Marshal(map[string]any{"url": web.URL + "/lib.git", "branch": "master", "version": "3.5.15"})
	decode(t, env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/check", strings.NewReader(string(body)), "application/json"), &check)
	if !check.OK || check.Commit != first || !slices.Equal(check.Tags, []string{"3.5.16", "3.5.15"}) {
		t.Fatalf("check: %+v", check)
	}

	source := func(version string) string {
		body, _ := json.Marshal(map[string]any{"name": "lib", "url": web.URL + "/lib.git", "branch": "master", "version": version})
		return string(body)
	}
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(source("3.5.15")), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	file := func(path string) (body, commit string, chunk int64) {
		t.Helper()
		if err := env.pool.QueryRow(ctx, `SELECT d.body, d.repo_commit, min(c.id) FROM knowledge_documents d JOIN knowledge_chunks c ON c.document_id = d.id
			WHERE d.repo_path = $1 GROUP BY d.id`, path).Scan(&body, &commit, &chunk); err != nil {
			t.Fatal(path, err)
		}
		return body, commit, chunk
	}
	synced := env.waitSynced()
	b, bCommit, _ := file("b.go")
	notes, notesCommit, _ := file("CHANGELOG.md")
	_, _, aChunk := file("a.go")
	if synced.Status != "ok" || synced.IndexedVersion != "3.5.15" || synced.LastCommit != first || synced.NotesCommit != tip || synced.Stats.NotesFiles != 1 ||
		!strings.Contains(b, "one") || bCommit != first || !strings.Contains(notes, "3.5.17") || notesCommit != tip {
		t.Fatalf("at 3.5.15: %+v; b.go %q at %s; notes %q at %s", synced, b, bCommit, notes, notesCommit)
	}

	if rec := env.do("admin", http.MethodPut, "/api/v1/knowledge/repos/1", strings.NewReader(source("3.5.16")), "application/json"); rec.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", rec.Code, rec.Body.String())
	}
	synced = env.waitSynced()
	b, bCommit, _ = file("b.go")
	_, aCommit, aChunkAfter := file("a.go")
	if synced.IndexedVersion != "3.5.16" || synced.LastCommit != second || !strings.Contains(b, "two") || bCommit != second ||
		aChunkAfter != aChunk || aCommit != second {
		t.Fatalf("at 3.5.16: %+v; b.go %q at %s; a.go cut again %v, at %s", synced, b, bCommit, aChunkAfter != aChunk, aCommit)
	}

	rec := env.do("admin", http.MethodPut, "/api/v1/knowledge/repos/1", strings.NewReader(source("9.9.9")), "application/json")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "knowledge.repo_version_not_found") {
		t.Fatalf("missing version: %d %s", rec.Code, rec.Body.String())
	}
}
