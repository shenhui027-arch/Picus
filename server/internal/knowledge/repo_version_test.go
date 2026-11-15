package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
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
	if synced.Status != "partial" || synced.Stats.NotesError == "" || synced.Stats.Files != 3 || synced.Stats.NotesFiles != 2 || synced.LastCommit != first || notes != "# 2\n" {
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

func TestNotesRules(t *testing.T) {
	paths, err := normalizeRepoRules([]string{"CHANGELOG*", "docs/*/release_notes", "releases/", "Docs/Notes"}, false)
	if err != nil {
		t.Fatal(err)
	}
	rules := repoRules{notesPaths: paths, exclude: []string{".env*"}}
	for path, want := range map[string]bool{
		"CHANGELOG.md": true, "changelog": true, "CHANGELOG-2025.txt": true, "ChangeSet.java": false, "CHANGELOG.go": false,
		"releases/1.0.md": true, "releases/run": false, "releases/Makefile": false, "pkg/releases/1.0.md": false, "releases/.env.md": false,
		"docs/en/release_notes/3.5.md": true, "docs/release_notes/3.5.md": false, "docs/notes/a.md": true, "docs/notes/a.java": false,
	} {
		if got := rules.notes(path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
	if (repoRules{exclude: []string{".env*"}}).notes("CHANGELOG.md") {
		t.Error("notes without a version")
	}
}

// Release notes stand apart from the code: their own limits (the code filling its own does not keep
// them out), their own time (running out of it leaves the code index stored), and a failure to read
// them does not make the next sync fetch the code again. When a limit cuts the code short, the
// folders left out are named, to a viewer too.
func TestNotesStandApart(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.startRepoSync()
	defer func(files int, timeout time.Duration) { repoFilesMax, repoNotesTimeout = files, timeout }(repoFilesMax, repoNotesTimeout)
	repoFilesMax = 2
	server, web := newGitServer(t, "")
	code := server.commit(map[string]*string{
		"a.go": str("package a\n\nfunc A() {}\n"), "b/x.go": str("package b\n\nfunc X() {}\n"), "c/y.go": str("package c\n\nfunc Y() {}\n"),
		"d/z.go": str("package d\n\nfunc Z() {}\n"), "d/w.go": str("package d\n\nfunc W() {}\n"), "CHANGELOG.md": str("# 1\n"), "releases/1.md": str("# 1\n"),
	})
	server.tag("1.0.0", false)
	tip := server.commit(map[string]*string{"CHANGELOG.md": str("# 2\n")})
	body, _ := json.Marshal(map[string]any{"name": "lib", "url": web.URL + "/lib.git", "branch": "master", "version": "1.0.0"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	synced := env.waitSynced()
	if synced.Stats.Files != 2 || synced.Stats.NotesFiles != 2 || synced.NotesCommit != tip || !slices.Equal(synced.Stats.LimitsHit, []string{"files"}) ||
		len(synced.Stats.Unindexed) != 2 || synced.Stats.Unindexed[0] != (UnindexedDir{"d", 2}) || synced.Stats.Unindexed[1] != (UnindexedDir{"c", 1}) {
		t.Fatalf("code over its limit: %+v", synced.Stats)
	}
	var list struct {
		Items []RepoSummary `json:"items"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos", nil, ""), &list)
	if len(list.Items) != 1 || !slices.Equal(list.Items[0].Unindexed, []string{"d", "c"}) {
		t.Fatalf("viewer list: %+v", list.Items)
	}

	// The branch moves and its notes fail on schedule twice: the code is not fetched again.
	tip = server.commit(map[string]*string{"CHANGELOG.md": str("# 3\n")})
	server.refuse.Store(tip)
	scheduled := func() Repo {
		t.Helper()
		if _, err := env.pool.Exec(ctx, `UPDATE knowledge_repos SET next_sync_at = now() - interval '1 second', last_attempt_at = NULL`); err != nil {
			t.Fatal(err)
		}
		env.module.wakeRepoSync()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if repo := env.waitSynced(); repo.LastAttemptAt != nil {
				return repo
			}
		}
		t.Fatal("no scheduled sync")
		return Repo{}
	}
	codeFetches := server.fetches(code)
	for range 2 {
		synced = scheduled()
		if synced.Stats.NotesError == "" || synced.Stats.NotesFiles != 2 || synced.LastCommit != code || synced.Stats.Files != 2 {
			t.Fatalf("notes refused: %+v", synced)
		}
	}
	if server.fetches(code) != codeFetches {
		t.Fatalf("the code was fetched again: %d times, before %d", server.fetches(code), codeFetches)
	}
	server.refuse.Store("")

	// The tag moves, and the notes run out of their time: the code at the new tag is stored all the
	// same.
	moved := server.commit(map[string]*string{"b/x.go": str("package b\n\nfunc X() { /* moved */ }\n")})
	if err := server.repo.DeleteTag("1.0.0"); err != nil {
		t.Fatal(err)
	}
	server.tag("1.0.0", false)
	server.slow.Store(server.commit(map[string]*string{"CHANGELOG.md": str("# 4\n")})) // the branch, past the tag
	repoNotesTimeout = 300 * time.Millisecond
	synced = scheduled()
	var moveBody string
	if err := env.pool.QueryRow(ctx, `SELECT body FROM knowledge_documents WHERE repo_path = 'b/x.go'`).Scan(&moveBody); err != nil {
		t.Fatal(err)
	}
	if synced.Status != "partial" || synced.Stats.NotesError != "knowledge.repo_timeout" || synced.LastCommit != moved || synced.Stats.Files != 2 ||
		!strings.Contains(moveBody, "moved") {
		t.Fatalf("notes out of time: %+v; b/x.go %q", synced, moveBody)
	}
}

// Release notes left out are counted apart from the code and anew on each read: a branch that keeps
// moving does not pile them up, and once the file is gone the source is whole again.
func TestNotesSkippedDoNotPileUp(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	env.startRepoSync()
	server, web := newGitServer(t, "")
	big := strings.Repeat("a line of release notes\n", repoFileMax/20)
	server.commit(map[string]*string{"a.go": str("package a\n\nfunc A() {}\n"), "CHANGELOG.md": str("# 1\n"), "releases/big.md": str(big)})
	server.tag("1.0.0", false)
	body, _ := json.Marshal(map[string]any{"name": "lib", "url": web.URL + "/lib.git", "branch": "master", "version": "1.0.0"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	synced := env.waitSynced()
	if synced.Status != "partial" || synced.Stats.NotesSkipped != 1 || synced.Stats.SkippedLarge != 0 || synced.Stats.NotesFiles != 1 {
		t.Fatalf("first: %+v", synced.Stats)
	}
	scheduled := func() Repo {
		t.Helper()
		if _, err := env.pool.Exec(ctx, `UPDATE knowledge_repos SET next_sync_at = now() - interval '1 second', last_attempt_at = NULL`); err != nil {
			t.Fatal(err)
		}
		env.module.wakeRepoSync()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if repo := env.waitSynced(); repo.LastAttemptAt != nil {
				return repo
			}
		}
		t.Fatal("no scheduled sync")
		return Repo{}
	}
	for i := range 2 {
		server.commit(map[string]*string{"CHANGELOG.md": str(fmt.Sprintf("# %d\n", i+2))})
		if synced = scheduled(); synced.Status != "partial" || synced.Stats.NotesSkipped != 1 || synced.Stats.SkippedLarge != 0 {
			t.Fatalf("branch moved %d times: %+v", i+1, synced.Stats)
		}
	}
	server.commit(map[string]*string{"releases/big.md": nil})
	if synced = scheduled(); synced.Status != "ok" || synced.Stats.NotesSkipped != 0 {
		t.Fatalf("the large file gone: %+v", synced)
	}
}

// The stored token stays with the server it was saved for, decided under the row's lock: a save
// that was prepared while the source still pointed at one server (and chose to keep "the stored
// token") does not end up with the token another save stored meanwhile for another server. A check
// result is recorded only for the address it was made at.
func TestTokenAndCheckStayWithTheirServer(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	if _, err := env.pool.Exec(ctx, `TRUNCATE knowledge_repos RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	in := repoInput{name: "lib", url: "https://a.example/lib.git", branch: "main", extensions: []string{"go"}, includePaths: []string{}, excludePaths: []string{}, notesPaths: []string{}, intervalMinutes: 60}
	row, err := env.module.store.createRepo(ctx, in, []byte("sealed-for-a"), "admin")
	if err != nil {
		t.Fatal(err)
	}
	// Another administrator moves the source to server B, with B's token.
	moved := in
	moved.url = "https://b.example/lib.git"
	if _, err := env.module.store.updateRepo(ctx, row.ID, moved, []byte("sealed-for-b"), "admin"); err != nil {
		t.Fatal(err)
	}
	// The first save arrives: server A again, no new token, "keep the stored one".
	row, err = env.module.store.updateRepo(ctx, row.ID, in, nil, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if row.URL != in.url || row.tokenSealed != nil {
		t.Fatalf("server A was saved with the token %q", row.tokenSealed)
	}
	// Same server, no new token: the stored one stays.
	if _, err := env.module.store.updateRepo(ctx, row.ID, in, []byte("sealed-for-a"), "admin"); err != nil {
		t.Fatal(err)
	}
	renamed := in
	renamed.name = "lib2"
	if row, err = env.module.store.updateRepo(ctx, row.ID, renamed, nil, "admin"); err != nil || string(row.tokenSealed) != "sealed-for-a" {
		t.Fatalf("the token of the same server was dropped: %q %v", row.tokenSealed, err)
	}

	if err := env.module.store.recordHistory(ctx, row.ID, "https://b.example/lib.git", "ok", ""); err != nil {
		t.Fatal(err)
	}
	if row, _ = env.module.store.repo(ctx, row.ID); row.History.Status != "" {
		t.Fatalf("a check of another address was recorded: %+v", row.History)
	}
	if err := env.module.store.recordHistory(ctx, row.ID, in.url, "ok", ""); err != nil {
		t.Fatal(err)
	}
	if row, _ = env.module.store.repo(ctx, row.ID); row.History.Status != "ok" {
		t.Fatalf("the check was not recorded: %+v", row.History)
	}
}
