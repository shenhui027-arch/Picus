package terminal

import "testing"

// A refused path says why: a parent segment, a relative path, or anything else.
func TestValidPathReasons(t *testing.T) {
	for p, want := range map[string]string{
		"/home/ops/a.txt": "", "/": "", "/a/../b": "parent", "/a/..": "parent", "../a": "parent", "a/b": "relative",
		"/a//b": "invalid", "/a/./b": "invalid", "/a\x00b": "invalid",
	} {
		if got := validPath(p, false); got != want {
			t.Errorf("%q: %q, want %q", p, got, want)
		}
	}
	if validPath("", true) != "" || validPath("", false) == "" {
		t.Error("an empty path is the home directory only where allowed")
	}
}
