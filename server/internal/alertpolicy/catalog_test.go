package alertpolicy

import (
	"slices"
	"testing"

	"picus/internal/catalog"
)

// The built-in entries load, pass their own samples, and the default policy sends everything to
// every enabled channel, as notifications did before policies existed.
func TestBuiltinCatalogs(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{policyDir, "inhibit-rules", "time-intervals"} {
		d, ok := catalog.Lookup(dir)
		if !ok {
			t.Fatalf("domain %s is not registered", dir)
		}
		if _, err := d.Build(root); err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
	}
	hits := Active().Route(map[string]string{"alertname": "DiskFull"})
	if len(hits) != 1 || !slices.Equal(hits[0].Channels, []string{"*"}) {
		t.Fatalf("default route: %+v", hits)
	}
}
