package gitfetch_test

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"picus/internal/gitfetch"
	"picus/internal/gitfetch/gitfetchtest"
)

func str(s string) *string { return &s }

func newFetcher(t *testing.T) (*gitfetch.Fetcher, *gitfetch.Cache, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "repo-cache")
	cache, err := gitfetch.OpenCache(root, gitfetch.DefaultPerSource, gitfetch.DefaultTotal)
	if err != nil {
		t.Fatal(err)
	}
	return gitfetch.New(cache, gitfetch.DefaultLimits), cache, root
}

// release builds three releases: 1.0.0 (annotated), 1.0.1 (two fixes, one touching a secret), and
// a commit on the branch after 1.0.1.
func release(t *testing.T, opts gitfetchtest.Options) (*gitfetchtest.Server, map[string]string) {
	s := gitfetchtest.New(t, opts)
	c := map[string]string{}
	c["base"] = s.Commit("first", map[string]*string{"pool/pool.go": str("package pool\n\nfunc Get() {}\n"), "README.md": str("# pool\n")})
	s.Tag("1.0.0", "release 1.0.0")
	c["fix"] = s.Commit("pool: return an error when exhausted\n\nFixes #12.\n\nSigned-off-by: Dev One <dev@example.com>\nReviewed-by: someone\n",
		map[string]*string{"pool/pool.go": str("package pool\n\nimport \"errors\"\n\nfunc Get() error { return errors.New(\"exhausted\") }\n")})
	c["secret"] = s.Commit("rotate the key", map[string]*string{"deploy/prod.env": str("KEY=hunter2\n"), "README.md": str("# pool\n\nkeys rotate\n")})
	s.Tag("1.0.1", "")
	c["after"] = s.Commit("unreleased", map[string]*string{"README.md": str("# pool v2\n")})
	return s, c
}

// An interval is what the newer release added: its commits only, newest first, with the
// relation to the older release confirmed. Asking again is answered from the cache.
func TestIntervalBetweenReleases(t *testing.T) {
	s, c := release(t, gitfetchtest.Options{})
	f, _, _ := newFetcher(t)
	src := gitfetch.Source{ID: 7, URL: s.URL + "/repo.git"}

	refs, caps, err := f.Refs(t.Context(), src)
	if err != nil || len(caps.Missing()) != 0 || len(refs) != 3 {
		t.Fatalf("refs %v caps %+v err %v", refs, caps, err)
	}
	got, err := f.Interval(t.Context(), src, "refs/tags/1.0.0", "refs/tags/1.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Commits) != 2 || got.Commits[0].Hash != c["secret"] || got.Commits[1].Hash != c["fix"] || !got.Linear || got.Truncated || got.Bytes == 0 {
		t.Fatalf("interval: %+v", got)
	}
	if msg := got.Commits[1].Message; strings.Contains(msg, "@") || !strings.Contains(msg, "Fixes #12.") || !strings.Contains(msg, "Reviewed-by: someone") {
		t.Fatalf("message: %q", msg)
	}
	requests := s.Requests
	again, err := f.Interval(t.Context(), src, "refs/tags/1.0.0", "refs/tags/1.0.1")
	if err != nil || len(again.Commits) != 2 || again.Bytes != 0 || s.Requests != requests {
		t.Fatalf("second time: %+v, %d requests more, %v", again, s.Requests-requests, err)
	}
}

// A commit's diff carries the files the caller allows; a secret is listed by path only and its
// content never fetched.
func TestDiffOmitsWhatIsNotIncluded(t *testing.T) {
	s, c := release(t, gitfetchtest.Options{})
	f, _, _ := newFetcher(t)
	src := gitfetch.Source{ID: 1, URL: s.URL + "/repo.git"}
	changes, err := f.Changes(t.Context(), src, []string{c["fix"], c["secret"]})
	if err != nil || len(changes[c["fix"]]) != 1 || changes[c["fix"]][0].Path != "pool/pool.go" || len(changes[c["secret"]]) != 2 {
		t.Fatalf("changes %+v %v", changes, err)
	}
	diff, err := f.Diff(t.Context(), src, c["secret"], func(path string) bool { return !strings.HasSuffix(path, ".env") })
	if err != nil {
		t.Fatal(err)
	}
	var readme, secret gitfetch.FileDiff
	for _, file := range diff.Files {
		switch file.Path {
		case "README.md":
			readme = file
		case "deploy/prod.env":
			secret = file
		}
	}
	if !secret.Omitted || secret.Patch != "" || strings.Contains(readme.Patch, "hunter2") || !strings.Contains(readme.Patch, "+keys rotate") || readme.Added != 2 {
		t.Fatalf("diff: %+v", diff.Files)
	}
}

// A server that cannot serve partial history is reported as such, naming what it lacks; nothing
// is fetched in full instead.
func TestServerWithoutFilterIsUnsupported(t *testing.T) {
	s, _ := release(t, gitfetchtest.Options{NoFilter: true})
	f, _, _ := newFetcher(t)
	src := gitfetch.Source{ID: 1, URL: s.URL + "/repo.git"}
	_, caps, err := f.Refs(t.Context(), src)
	if err != nil || strings.Join(caps.Missing(), ",") != "filter" {
		t.Fatalf("caps %+v %v", caps, err)
	}
	if _, err := f.Interval(t.Context(), src, "refs/tags/1.0.0", "refs/tags/1.0.1"); !errors.Is(err, gitfetch.ErrUnsupported) || s.Requests != 0 {
		t.Fatalf("interval: %v, %d requests", err, s.Requests)
	}
}

// A store over its own limit is emptied; together over the total, the least recently used stores
// go first. Prune keeps only the sources that exist, and Remove deletes one.
func TestCacheLimits(t *testing.T) {
	s, _ := release(t, gitfetchtest.Options{})
	root := filepath.Join(t.TempDir(), "repo-cache")
	fill := func(cache *gitfetch.Cache, ids ...int64) {
		f := gitfetch.New(cache, gitfetch.DefaultLimits)
		for _, id := range ids {
			if _, err := f.Interval(t.Context(), gitfetch.Source{ID: id, URL: s.URL + "/repo.git"}, "refs/tags/1.0.0", "refs/tags/1.0.1"); err != nil {
				t.Fatal(err)
			}
		}
	}
	exists := func(id int64) bool {
		_, err := os.Stat(filepath.Join(root, strconv.FormatInt(id, 10), "objects"))
		return err == nil
	}

	tiny, err := gitfetch.OpenCache(root, 1, gitfetch.DefaultTotal)
	if err != nil {
		t.Fatal(err)
	}
	fill(tiny, 1)
	if exists(1) {
		t.Fatal("a store over its own limit was kept")
	}

	big, err := gitfetch.OpenCache(root, gitfetch.DefaultPerSource, gitfetch.DefaultTotal)
	if err != nil {
		t.Fatal(err)
	}
	fill(big, 1, 2)
	var one int64
	_ = filepath.Walk(filepath.Join(root, "2"), func(_ string, info os.FileInfo, _ error) error {
		if info != nil && !info.IsDir() {
			one += info.Size()
		}
		return nil
	})
	// Room for two stores: filling a third removes the least recently used, store 1.
	two, err := gitfetch.OpenCache(root, gitfetch.DefaultPerSource, 2*one+one/2)
	if err != nil {
		t.Fatal(err)
	}
	fill(two, 3)
	if exists(1) || !exists(2) || !exists(3) {
		t.Fatalf("after the total: 1 %v, 2 %v, 3 %v", exists(1), exists(2), exists(3))
	}

	if err := os.WriteFile(filepath.Join(root, "stray"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := two.Prune([]int64{3}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 || entries[0].Name() != "3" {
		t.Fatalf("after prune: %v", entries)
	}
	if info, err := os.Stat(filepath.Join(root, "3")); err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("store permissions: %v %v", info.Mode(), err)
	}
	if err := two.Remove(3); err != nil || exists(3) {
		t.Fatalf("remove: %v", err)
	}
}

// Files reads only the matching files of the branch: the trees, then those contents.
func TestFilesReadsOnlyWhatMatches(t *testing.T) {
	s, c := release(t, gitfetchtest.Options{})
	f, _, _ := newFetcher(t)
	src := gitfetch.Source{ID: 1, URL: s.URL + "/repo.git"}
	commit, files, received, err := f.Files(t.Context(), src, "refs/heads/master", func(p string) bool { return p == "README.md" }, 1<<20)
	if err != nil || commit != c["after"] || len(files) != 1 || string(files[0].Data) != "# pool v2\n" || received == 0 {
		t.Fatalf("files: %s %+v %d %v", commit, files, received, err)
	}
}

// A release made by merging a development branch: deepen-not cuts at the merge (its first parent
// is the older release), so the branch's commits come from asking for the merge's other parent.
func TestIntervalThroughMerges(t *testing.T) {
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	base := s.Commit("first", map[string]*string{"pool/pool.go": str("package pool\n")})
	s.Tag("1.0.0", "")
	fix := s.CommitOn([]string{base}, "pool: fix the leak (#7)", map[string]*string{"pool/pool.go": str("package pool\n// fixed\n")})
	more := s.CommitOn([]string{fix}, "pool: test the fix", map[string]*string{"pool/pool_test.go": str("package pool\n")})
	main := s.CommitOn([]string{base}, "docs", map[string]*string{"README.md": str("# pool\n")})
	merge := s.CommitOn([]string{main, more}, "Merge branch dev", nil)
	s.Tag("1.0.1", "")
	f, _, _ := newFetcher(t)
	got, err := f.Interval(t.Context(), gitfetch.Source{ID: 1, URL: s.URL + "/repo.git"}, "refs/tags/1.0.0", "refs/tags/1.0.1")
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]bool{}
	for _, c := range got.Commits {
		hashes[c.Hash] = true
	}
	if len(got.Commits) != 4 || !hashes[merge] || !hashes[main] || !hashes[fix] || !hashes[more] || hashes[base] || got.Truncated {
		t.Fatalf("interval: %+v", got)
	}
}
