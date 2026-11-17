package edgeproto

import (
	"encoding/json"
	"testing"
	"unicode/utf8"
)

func TestFileFlow(t *testing.T) {
	for _, c := range []struct{ named, chunk, window int }{
		{0, FileLegacyChunk, FileLegacyWindow},       // a peer from before chunks were named
		{FileMaxChunk, FileMaxChunk, FileWindow},     // a peer of this version
		{4 * FileMaxChunk, FileMaxChunk, FileWindow}, // a newer peer: never more than this side's
		{64 << 10, 64 << 10, FileLegacyWindow},       // a smaller one keeps at least the old window
		{128 << 10, 128 << 10, 8 * (128 << 10)},
	} {
		if chunk, window := FileFlow(c.named); chunk != c.chunk || window != c.window {
			t.Errorf("FileFlow(%d) = %d, %d; want %d, %d", c.named, chunk, window, c.chunk, c.window)
		}
	}
}

func TestPathsAreBytes(t *testing.T) {
	for in, want := range map[string]string{
		"/srv/中文/a.txt":      "/srv/中文/a.txt",
		"/data/\xd6\xd0.txt": `/data/\xD6\xD0.txt`,
		"/x/\xe4\xb8":        `/x/\xE4\xB8`, // a character cut short
		`/a\b/\xff`:          `/a\b/\xff`,   // valid UTF-8: left alone, backslashes and all
		"/mixed/中\x80":       `/mixed/中\x80`,
	} {
		if got := DisplayPath(in); got != want || !utf8.ValidString(got) {
			t.Errorf("DisplayPath(%q) = %q, want %q", in, got, want)
		}
		p, raw := WirePath(in)
		if utf8.ValidString(in) != (raw == nil) || RawPath(p, raw) != in {
			t.Errorf("WirePath(%q) = %q, %q", in, p, raw)
		}
		// Through JSON and back, byte for byte.
		data, _ := json.Marshal(FileOpen{Path: p, PathRaw: raw})
		var back FileOpen
		if err := json.Unmarshal(data, &back); err != nil || RawPath(back.Path, back.PathRaw) != in {
			t.Errorf("%q came back as %q (%v)", in, RawPath(back.Path, back.PathRaw), err)
		}
	}
}
