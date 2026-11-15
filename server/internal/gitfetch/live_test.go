package gitfetch_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"picus/internal/gitfetch"
)

// TestLiveServers reads real public repositories on GitHub and gitlab.com: references and
// capabilities, one release interval, the files of its commits and one diff. It needs the internet,
// so it runs only with PICUS_GITFETCH_LIVE=1 (tools/gitfetch-live.sh); the gate runs the offline
// tests above. No token: the Git protocol has no API rate limit for public repositories.
func TestLiveServers(t *testing.T) {
	if os.Getenv("PICUS_GITFETCH_LIVE") != "1" {
		t.Skip("set PICUS_GITFETCH_LIVE=1 to read GitHub and gitlab.com")
	}
	for _, c := range []struct{ name, url, from, to, branch, notes string }{
		{"github", "https://github.com/google/uuid.git", "refs/tags/v1.5.0", "refs/tags/v1.6.0", "refs/heads/master", "CHANGELOG.md"},
		{"github-large", "https://github.com/StarRocks/starrocks.git", "refs/tags/3.5.15", "refs/tags/3.5.16", "refs/heads/main", "docs/en/release_notes/"},
		{"gitlab.com", "https://gitlab.com/gitlab-org/cli.git", "refs/tags/v1.129.0", "refs/tags/v1.130.0", "refs/heads/main", "README.md"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _, _ := newFetcher(t)
			src := gitfetch.Source{ID: 1, URL: c.url}
			start := time.Now()
			refs, caps, err := f.Refs(t.Context(), src)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("refs: %d, capabilities missing: %v (%s)", len(refs), caps.Missing(), time.Since(start).Round(time.Millisecond))
			if len(caps.Missing()) != 0 {
				t.Fatalf("history unavailable: %v", caps.Missing())
			}
			start = time.Now()
			interval, err := f.Interval(t.Context(), src, c.from, c.to)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("interval %s..%s: %d commits, linear %v, truncated %v, %d KB (%s)", c.from, c.to, len(interval.Commits),
				interval.Linear, interval.Truncated, interval.Bytes>>10, time.Since(start).Round(time.Millisecond))
			// Linear is reported, not required: StarRocks 3.5.15 is not an ancestor of 3.5.16 (GitHub
			// compares them as diverged, 109 ahead and 7 behind), which is what tracing must say.
			if len(interval.Commits) == 0 || interval.Truncated {
				t.Fatalf("interval: %+v", interval)
			}
			for _, commit := range interval.Commits {
				if strings.Contains(commit.Message, "@") && strings.Contains(commit.Message, "Signed-off-by") {
					t.Errorf("a trailer e-mail was kept in %s", commit.Hash)
				}
			}
			start = time.Now()
			head := interval.Commits[0].Hash
			changes, _, err := f.Changes(t.Context(), src, []string{head})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("changes of %s: %d files (%s)", head[:12], len(changes[head]), time.Since(start).Round(time.Millisecond))
			start = time.Now()
			diff, err := f.Diff(t.Context(), src, head, func(string) bool { return true })
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("diff of %s: %d files, truncated %v, %d KB (%s)", head[:12], len(diff.Files), diff.Truncated, diff.Bytes>>10, time.Since(start).Round(time.Millisecond))
			start = time.Now()
			files := 0
			_, _, received, err := f.Files(t.Context(), src, c.branch, func(p string) bool { return strings.HasPrefix(p, c.notes) }, 512<<10, 500, func(gitfetch.File) error { files++; return nil })
			if err != nil || files == 0 {
				t.Fatalf("release notes by path: %d files, %v", files, err)
			}
			t.Logf("release notes %s on %s: %d files, %d KB (%s)", c.notes, c.branch, files, received>>10, time.Since(start).Round(time.Millisecond))
			again, err := f.Interval(t.Context(), src, c.from, c.to)
			if err != nil || again.Bytes != 0 {
				t.Fatalf("second interval fetched %d bytes: %v", again.Bytes, err)
			}
		})
	}
}
