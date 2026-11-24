package edge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiskUsageRanksFilesWithoutCrossingMounts(t *testing.T) {
	base := t.TempDir()
	run := filepath.Join(base, "run")
	data := filepath.Join(base, "data")
	deep := base
	for range diskUsageDepth + 1 {
		deep = filepath.Join(deep, "nested")
	}
	for _, dir := range []string{run, data, deep} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	small := filepath.Join(base, "small")
	large := filepath.Join(data, "large")
	for path, size := range map[string]int{
		small: 4096, large: 64 << 10, filepath.Join(run, "virtual"): 128 << 10, filepath.Join(deep, "hidden"): 128 << 10,
	} {
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(run, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	root, err := os.Open(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	out, err := scanDiskUsage(t.Context(), root, map[string]string{run: "tmpfs"})
	if err != nil || !out.ScanLimited || out.Unreadable != 0 || len(out.Files) != 2 ||
		out.Files[0].Path != large || out.Files[1].Path != small || len(out.Directories) == 0 || out.Directories[0].Path != data {
		t.Fatalf("scan result %+v, %v", out, err)
	}
}
