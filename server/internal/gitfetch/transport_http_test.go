package gitfetch

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/storage/filesystem"
)

func TestTruncatedPackLeavesNoTemporaryFiles(t *testing.T) {
	root := t.TempDir()
	store := filesystem.NewStorage(osfs.New(root), cache.NewObjectLRUDefault())
	defer store.Close()
	// A complete header announcing one object, followed by a clean EOF.
	if err := receivePack(store, strings.NewReader("PACK\x00\x00\x00\x02\x00\x00\x00\x01")); err == nil {
		t.Fatal("accepted a truncated pack")
	}
	if files, err := filepath.Glob(filepath.Join(root, "objects", "pack", "tmp_pack_*")); err != nil || len(files) != 0 {
		t.Fatalf("temporary pack after truncated response: %v (%v)", files, err)
	}
}
