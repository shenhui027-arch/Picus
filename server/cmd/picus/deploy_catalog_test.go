package main

import (
	"os"
	"path/filepath"
	"testing"

	"picus/internal/catalog"
)

// The release package's catalog.d is what install.sh copies into the installation, and picus-config
// prepares a platform-writable ui/ only under the category directories found there. An editable
// domain without its directory makes every console save fail: the platform does not run as root.
func TestEveryEditableDomainShipsItsSiteDirectory(t *testing.T) {
	root := filepath.Join("..", "..", "..", "deploy", "catalog.d")
	domains := catalog.Domains()
	if len(domains) == 0 {
		t.Fatal("no catalog domain registered")
	}
	for _, d := range domains {
		if d.Key == nil {
			continue
		}
		info, err := os.Stat(filepath.Join(root, d.Dir))
		if err != nil || !info.IsDir() {
			t.Errorf("deploy/catalog.d/%s/ is missing: %s (%s) is editable in the console", d.Dir, d.Name, d.Dir)
		}
	}
	if err := catalog.Check(root); err != nil {
		t.Fatalf("deploy/catalog.d does not pass the catalog check: %v", err)
	}
}
