package knowledge

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/gitfetch"
	"picus/internal/gitfetch/gitfetchtest"
)

// A source's history is read through the three routes: where the version in use stands, what the
// release added, and one commit, whose secret file is listed by path only and whose trailer
// e-mails are gone.
func TestVersionHistoryRoutes(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	// The real start: history comes up with the sync loop, from the data directory.
	if env.module.history == nil || env.module.historyCache == nil {
		t.Fatal("version history did not start with the repository sync")
	}
	root := filepath.Join(env.module.dataDir, historyCacheDir)
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	s.Commit("first", map[string]*string{"pool/pool.go": str("package pool\n\nfunc Get() {}\n")})
	s.Tag("1.0.0", "1.0.0")
	fix := s.Commit("pool: fail when exhausted\n\nSigned-off-by: Dev <dev@example.com>\n",
		map[string]*string{"pool/pool.go": str("package pool\n\nfunc Get() error { return nil }\n"), "deploy/prod.env": str("KEY=hunter2\n")})
	s.Tag("1.0.1", "")
	s.Commit("later", map[string]*string{"pool/pool.go": str("package pool\n\nfunc Get() error { return errBusy }\n")})
	s.Tag("1.1.0", "")
	tip := s.Commit("notes", map[string]*string{"CHANGELOG.md": str("# 1.1.0\n\nGet returns an error.\n")})

	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.1"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	// The release notes come by path through the history cache (only gitfetch writes it): the
	// branch's trees, then the one file.
	if synced := env.waitSynced(); synced.Status != "ok" || synced.NotesCommit != tip || synced.Stats.NotesFiles != 1 {
		t.Fatalf("sync: %+v", synced)
	}
	if _, err := os.Stat(filepath.Join(root, "1", "objects")); err != nil {
		t.Fatalf("the notes did not come through the history cache: %v", err)
	}

	var versions struct {
		InUse      string        `json:"in_use"`
		Line       string        `json:"line"`
		Previous   []string      `json:"previous"`
		NewerLines []lineRelease `json:"newer_lines"`
		History    History       `json:"history"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/versions", nil, ""), &versions)
	if versions.InUse != "1.0.1" || versions.Line != "1.0" || !slices.Equal(versions.Previous, []string{"1.0.0"}) ||
		len(versions.NewerLines) != 1 || versions.NewerLines[0].Latest != "1.1.0" || versions.History.Status != "ok" {
		t.Fatalf("versions: %+v", versions)
	}

	var commits struct {
		From   string `json:"from"`
		Items  []struct{ Hash, Title string }
		Linear bool `json:"linear"`
	}
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/versions/commits?to=1.0.1", nil, ""), &commits)
	if commits.From != "1.0.0" || len(commits.Items) != 1 || commits.Items[0].Hash != fix || commits.Items[0].Title != "pool: fail when exhausted" || !commits.Linear {
		t.Fatalf("commits: %+v", commits)
	}
	// Across release lines the higher number may be the older side: not refused as reversed.
	if rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/versions/commits?from=1.1.0&to=1.0.1", nil, ""); strings.Contains(rec.Body.String(), "history_range_reversed") {
		t.Fatalf("across lines: %d %s", rec.Code, rec.Body.String())
	}
	for query, code := range map[string]string{
		"to=1.0.0":            "knowledge.history_from_required", // the first release of a line: from must be given
		"from=1.0.1&to=1.0.0": "knowledge.history_range_reversed",
	} {
		if rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/versions/commits?"+query, nil, ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), code) {
			t.Errorf("%s: %d %s", query, rec.Code, rec.Body.String())
		}
	}

	rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/commits/"+fix, nil, "")
	var detail struct {
		Message string `json:"message"`
		Files   []struct {
			Path    string `json:"path"`
			Omitted bool   `json:"omitted"`
			Diff    string `json:"diff"`
		} `json:"files"`
	}
	decode(t, rec, &detail)
	if strings.Contains(rec.Body.String(), "hunter2") || strings.Contains(detail.Message, "@") || len(detail.Files) != 2 ||
		detail.Files[0].Path != "deploy/prod.env" || !detail.Files[0].Omitted || !strings.Contains(detail.Files[1].Diff, "+func Get() error") {
		t.Fatalf("detail: %s", rec.Body.String())
	}
}

// The connection check estimates from the trees alone how many files the rules would index, so the
// dialog can say before saving that they will not all fit.
func TestCheckEstimatesFiles(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	defer func(files int) { repoFilesMax = files }(repoFilesMax)
	repoFilesMax = 2
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	s.Commit("first", map[string]*string{
		"a.go": str("package a\n"), "b/x.go": str("package b\n"), "c/y.go": str("package c\n"), "docs/x.md": str("# x\n"),
		"node_modules/z.js": str("z\n"), "logo.png": str("png\n"),
	})
	var check struct {
		OK       bool           `json:"ok"`
		Estimate map[string]int `json:"estimate"`
	}
	body, _ := json.Marshal(map[string]any{"url": s.URL + "/repo.git", "branch": "master", "extensions": defaultRepoExtensions, "exclude_paths": defaultRepoExcludes})
	decode(t, env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/check", strings.NewReader(string(body)), "application/json"), &check)
	if !check.OK || check.Estimate["files"] != 4 || check.Estimate["limit"] != 2 {
		t.Fatalf("check: %+v", check)
	}
	body, _ = json.Marshal(map[string]any{"url": s.URL + "/repo.git", "branch": "master", "extensions": defaultRepoExtensions, "include_paths": []string{"b"}})
	decode(t, env.do("admin", http.MethodPost, "/api/v1/knowledge/repos/check", strings.NewReader(string(body)), "application/json"), &check)
	if check.Estimate["files"] != 1 {
		t.Fatalf("with an include path: %+v", check)
	}
}

// Release notes that reading by path cannot fetch within one step come through the whole branch
// fetch instead, as before.
func TestNotesFallBackWhenByPathIsTooLarge(t *testing.T) {
	env := newTestEnv(t)
	defer func(limits gitfetch.Limits) { historyLimits = limits }(historyLimits)
	historyLimits.StepBytes = 20 << 10
	env.startRepoSync()
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	s.Commit("first", map[string]*string{"a.go": str("package a\n")})
	s.Tag("1.0.0", "")
	random := rand.New(rand.NewPCG(1, 2))
	var notes strings.Builder
	for notes.Len() < 80<<10 {
		fmt.Fprintf(&notes, "- fix %016x\n", random.Uint64())
	}
	s.Commit("notes", map[string]*string{"CHANGELOG.md": str(notes.String())})
	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.0"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if synced := env.waitSynced(); synced.Status != "ok" || synced.Stats.NotesFiles != 1 || synced.Stats.NotesError != "" {
		t.Fatalf("sync: %+v", synced.Stats)
	}
}

// Release notes read by path: files that are left out (empty ones here) do not use up the notes'
// file limit, the files after them are still read, and reaching the limit is said.
func TestNotesByPathPastSkippedFiles(t *testing.T) {
	env := newTestEnv(t)
	defer func(n int) { repoNotesFilesMax = n }(repoNotesFilesMax)
	repoNotesFilesMax = 3
	env.startRepoSync()
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	s.Commit("first", map[string]*string{"a.go": str("package a\n")})
	s.Tag("1.0.0", "")
	s.Commit("notes", map[string]*string{
		"releases/1.md": str(""), "releases/2.md": str("# two\n"), "releases/3.md": str(""), "releases/4.md": str("# four\n"),
		"releases/5.md": str("# five\n"), "releases/6.md": str("# six\n"),
	})
	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.0"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	synced := env.waitSynced()
	if synced.Stats.NotesFiles != 3 || !slices.Contains(synced.Stats.LimitsHit, "notes_files") || synced.Status != "partial" {
		t.Fatalf("sync: %s %+v", synced.Status, synced.Stats)
	}
	var paths []string
	rows, err := env.pool.Query(t.Context(), `SELECT repo_path FROM knowledge_documents WHERE repo_path LIKE 'releases/%' ORDER BY repo_path`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		_ = rows.Scan(&p)
		paths = append(paths, p)
	}
	if !slices.Equal(paths, []string{"releases/2.md", "releases/4.md", "releases/5.md"}) {
		t.Fatalf("indexed notes: %v", paths)
	}
}
