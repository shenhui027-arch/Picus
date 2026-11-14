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
	"github.com/go-git/go-git/v5/plumbing"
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

func TestPreReleasesSortByNumber(t *testing.T) {
	got := sortTags([]string{"1.0.0-rc.2", "1.0.0-rc.10", "1.0.0", "1.0.0-rc.1"})
	if want := []string{"1.0.0", "1.0.0-rc.10", "1.0.0-rc.2", "1.0.0-rc.1"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// Release notes rules are anchored at the top and take documents only, so code that merely looks
// like notes (ChangeSet.go, pkg/releases/) stays at the version in use. Notes that cannot be read
// leave the code index alone and keep the notes indexed before. A moved tag is followed, a deleted
// one fails the sync with its own reason while the check still lists the tags, a tag of a tag is
// peeled, and an invalid name is refused.
func TestVersionEdgeCases(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.startRepoSync()
	server, web := newGitServer(t, "")
	first := server.commit(map[string]*string{
		"a.go": str("package a\n\nfunc A() {}\n"), "ChangeSet.go": str("package a\n\nfunc Set() { /* one */ }\n"),
		"pkg/releases/x.go": str("package releases\n\nfunc X() { /* one */ }\n"), "CHANGELOG.md": str("# 1\n"), "releases/3.5.md": str("# 3.5 one\n"),
	})
	server.tag("3.5.15", true)
	tip := server.commit(map[string]*string{
		"ChangeSet.go": str("package a\n\nfunc Set() { /* two */ }\n"), "pkg/releases/x.go": str("package releases\n\nfunc X() { /* two */ }\n"),
		"CHANGELOG.md": str("# 2\n"), "releases/3.5.md": str("# 3.5 two\n"),
	})
	source := func(version string) string {
		body, _ := json.Marshal(map[string]any{"name": "lib", "url": web.URL + "/lib.git", "branch": "master", "version": version})
		return string(body)
	}
	commitOf := func(path string) (body, commit string) {
		t.Helper()
		if err := env.pool.QueryRow(ctx, `SELECT body, repo_commit FROM knowledge_documents WHERE repo_path = $1`, path).Scan(&body, &commit); err != nil {
			t.Fatal(path, err)
		}
		return body, commit
	}
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(source("3.5.15")), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	synced := env.waitSynced()
	for _, path := range []string{"ChangeSet.go", "pkg/releases/x.go"} {
		if body, commit := commitOf(path); commit != first || !strings.Contains(body, "one") {
			t.Fatalf("%s at %s: %q", path, commit, body)
		}
	}
	if _, commit := commitOf("releases/3.5.md"); commit != tip || synced.Stats.NotesFiles != 2 {
		t.Fatalf("notes at %s, %d notes files", commit, synced.Stats.NotesFiles)
	}

	server.refuse.Store(tip)
	sync := func() Repo {
		t.Helper()
		if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/1/sync", nil, ""); rec.Code != http.StatusAccepted {
			t.Fatalf("sync: %d", rec.Code)
		}
		return env.waitSynced()
	}
	synced = sync()
	notes, _ := commitOf("CHANGELOG.md")
	if synced.Status != "partial" || synced.Stats.NotesError == "" || synced.Stats.Files != 5 || synced.LastCommit != first || notes != "# 2\n" {
		t.Fatalf("notes refused: %+v", synced)
	}
	server.refuse.Store("")

	// The tag moves to the newest commit.
	if err := server.repo.DeleteTag("3.5.15"); err != nil {
		t.Fatal(err)
	}
	server.tag("3.5.15", false)
	if synced = sync(); synced.LastCommit != tip || synced.Status != "ok" {
		t.Fatalf("moved tag: %+v", synced)
	}

	// A tag of an annotated tag.
	release, err := server.repo.CreateTag("3.5.16", plumbing.NewHash(tip), &git.CreateTagOptions{Message: "3.5.16", Tagger: &object.Signature{Name: "t", Email: "t@example.invalid", When: time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.repo.CreateTag("3.5.16-signed", release.Hash(), &git.CreateTagOptions{Message: "signed", Tagger: &object.Signature{Name: "t", Email: "t@example.invalid", When: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if rec := env.do("admin", http.MethodPut, "/api/v1/knowledge/repos/1", strings.NewReader(source("3.5.16-signed")), "application/json"); rec.Code != http.StatusOK {
		t.Fatalf("nested tag: %d %s", rec.Code, rec.Body.String())
	}
	if synced = env.waitSynced(); synced.LastCommit != tip || synced.IndexedVersion != "3.5.16-signed" {
		t.Fatalf("nested tag: %+v", synced)
	}

	// The version in use is deleted on the server.
	if err := server.repo.DeleteTag("3.5.16-signed"); err != nil {
		t.Fatal(err)
	}
	if synced = sync(); synced.Status != "failed" || synced.ErrorCode != "knowledge.repo_version_not_found" || synced.LastCommit != tip {
		t.Fatalf("deleted tag: %+v", synced)
	}
	var check struct {
		OK   bool     `json:"ok"`
		Code string   `json:"code"`
		Tags []string `json:"tags"`
	}
	body, _ := json.Marshal(map[string]any{"url": web.URL + "/lib.git", "branch": "master", "version": "3.5.16-signed"})
	decode(t, env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/check", strings.NewReader(string(body)), "application/json"), &check)
	if check.OK || check.Code != "knowledge.repo_version_not_found" || len(check.Tags) != 2 {
		t.Fatalf("check of a deleted tag: %+v", check)
	}

	rec := env.do("admin", http.MethodPut, "/api/v1/knowledge/repos/1", strings.NewReader(source("bad..name")), "application/json")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "knowledge.repo_version_invalid") {
		t.Fatalf("invalid name: %d %s", rec.Code, rec.Body.String())
	}
}
