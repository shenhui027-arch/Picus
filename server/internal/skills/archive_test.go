package skills

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// zipFile is one entry of a test archive; mode 0 is a regular file.
type zipFile struct {
	name    string
	content string
	mode    fs.FileMode
}

func zipOf(t *testing.T, files ...zipFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range files {
		header := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		mode := f.mode
		if mode == 0 {
			mode = 0o755 // an archive may mark anything executable; it must not land that way
		}
		header.SetMode(mode)
		out, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// everything lists what is under dir, to see that nothing was left behind or written elsewhere.
func everything(t *testing.T, dir string) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && path != dir {
			rel, _ := filepath.Rel(dir, path)
			paths = append(paths, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func TestUnpack(t *testing.T) {
	md := skillMD("demo")
	// The two layouts people make: the files at the root, or the skill's directory zipped whole.
	for name, files := range map[string][]zipFile{
		"at the root": {{name: "SKILL.md", content: md}, {name: "scripts/check.sh", content: "#!/bin/sh\necho ok\n"},
			{name: "assets/logo.png", content: "\x89PNG\x00\x01"}, {name: "references/", mode: fs.ModeDir | 0o755}, {name: "references/errno.md", content: "表"}},
		"made on Windows": {{name: `demo\SKILL.md`, content: md}, {name: `demo\scripts\check.sh`, content: "#!/bin/sh\necho ok\n"},
			{name: `demo\assets\logo.png`, content: "\x89PNG\x00\x01"}, {name: `demo\references\errno.md`, content: "表"}},
		"in one directory": {{name: "demo/SKILL.md", content: md}, {name: "demo/scripts/check.sh", content: "#!/bin/sh\necho ok\n"},
			{name: "demo/assets/logo.png", content: "\x89PNG\x00\x01"}, {name: "demo/references/errno.md", content: "表"},
			{name: "__MACOSX/demo/._SKILL.md", content: "\x00"}, {name: "demo/.DS_Store", content: "\x00"}},
	} {
		dest := t.TempDir()
		got, findings, err := unpack(zipOf(t, files...), dest)
		if err != nil || len(findings) != 0 {
			t.Fatalf("%s: %v %+v", name, err, findings)
		}
		if want := []string{"SKILL.md", "assets/logo.png", "references/errno.md", "scripts/check.sh"}; !slices.Equal(got, want) {
			t.Errorf("%s: files %v, want %v", name, got, want)
		}
		if runtimeKeepsModes() {
			info, err := os.Stat(filepath.Join(dest, "scripts", "check.sh"))
			if err != nil || info.Mode().Perm()&0o111 != 0 {
				t.Errorf("%s: the script landed executable: %v %v", name, info.Mode(), err)
			}
		}
	}

	big := strings.Repeat("a", maxFileBytes+1)
	many := []zipFile{{name: "SKILL.md", content: md}}
	for i := 0; i <= maxPackageFiles; i++ {
		many = append(many, zipFile{name: "references/" + strings.Repeat("x", i%7+1) + string(rune('a'+i%26)) + "-" + itoa(i) + ".md", content: "x"})
	}
	var heavy []zipFile
	heavy = append(heavy, zipFile{name: "SKILL.md", content: md})
	for i := 0; i*(maxFileBytes-1) <= maxPackageBytes; i++ {
		heavy = append(heavy, zipFile{name: "references/" + itoa(i) + ".txt", content: big[:maxFileBytes-1]})
	}
	for name, tc := range map[string]struct {
		data []byte
		rule string
	}{
		"not a zip":        {[]byte("PK no"), "zip-invalid"},
		"parent directory": {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "../evil.md", content: "x"}), "zip-unsafe-path"},
		"deep parent":      {zipOf(t, zipFile{name: "demo/SKILL.md", content: md}, zipFile{name: "demo/a/../../../evil.md", content: "x"}), "zip-unsafe-path"},
		"absolute":         {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "/etc/cron.d/evil", content: "x"}), "zip-unsafe-path"},
		"backslash":        {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "..\\evil.md", content: "x"}), "zip-unsafe-path"},
		"drive":            {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "C:/evil.md", content: "x"}), "zip-unsafe-path"},
		"hidden file":      {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: ".ssh/authorized_keys", content: "x"}), "zip-unsafe-path"},
		"symlink":          {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "references/passwd", content: "/etc/passwd", mode: fs.ModeSymlink | 0o777}), "zip-symlink"},
		"duplicate":        {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "references/A.md", content: "x"}, zipFile{name: "references/a.md", content: "y"}), "zip-duplicate"},
		"no SKILL.md":      {zipOf(t, zipFile{name: "readme.md", content: "x"}), "zip-layout"},
		"two skills":       {zipOf(t, zipFile{name: "a/SKILL.md", content: md}, zipFile{name: "b/SKILL.md", content: md}), "zip-layout"},
		"nested too deep":  {zipOf(t, zipFile{name: "a/b/SKILL.md", content: md}), "zip-layout"},
		"beside a skill":   {zipOf(t, zipFile{name: "demo/SKILL.md", content: md}, zipFile{name: "other.md", content: "x"}), "zip-layout"},
		"binary":           {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "scripts/tool", content: "\x7fELF\x00\x01\x02"}), "zip-binary"},
		"binary as asset":  {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "assets/tool.exe", content: "MZ\x00\x01"}), "zip-binary"},
		"one file too big": {zipOf(t, zipFile{name: "SKILL.md", content: md}, zipFile{name: "references/big.txt", content: big}), "zip-file-too-large"},
		"too many files":   {zipOf(t, many...), "zip-too-many-files"},
		"too big unpacked": {zipOf(t, heavy...), "zip-too-large"},
	} {
		parent := t.TempDir()
		dest := filepath.Join(parent, "incoming")
		if err := os.Mkdir(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		_, findings, err := unpack(tc.data, dest)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !slices.Contains(rulesOf(findings, LevelError), tc.rule) {
			t.Errorf("%s: findings %+v, want %s", name, findings, tc.rule)
		}
		if left := everything(t, parent); !slices.Equal(left, []string{"incoming"}) && !allUnder(left, "incoming") {
			t.Errorf("%s: wrote outside the destination: %v", name, left)
		}
	}
}

// An archive whose directory understates a file's size is caught by what is actually read.
func TestUnpackDoesNotTrustDeclaredSizes(t *testing.T) {
	data := zipOf(t, zipFile{name: "SKILL.md", content: skillMD("demo")}, zipFile{name: "references/bomb.txt", content: strings.Repeat("a", maxFileBytes+1)})
	// Rewrite the uncompressed size of the last entry, in its local header and in the central directory.
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	real := reader.File[1].UncompressedSize64
	patched := bytes.ReplaceAll(data, le32(uint32(real)), le32(10))
	if bytes.Equal(patched, data) {
		t.Fatal("the size was not found in the archive")
	}
	_, findings, err := unpack(patched, t.TempDir())
	if err != nil || !hasErrors(findings) {
		t.Fatalf("a lying archive was unpacked: %v %+v", err, findings)
	}
}

func TestPackRoundTrip(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "SKILL.md", skillMD("demo"))
	put(t, dir, "references/errno.md", "表")
	put(t, dir, ".incoming-1", "half written")
	var buf bytes.Buffer
	if err := pack(&buf, dir, "demo"); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range reader.File {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"demo/SKILL.md", "demo/references/errno.md"}) {
		t.Fatalf("entries = %v", names)
	}
	// What is downloaded can be uploaded again.
	if files, findings, err := unpack(buf.Bytes(), t.TempDir()); err != nil || len(findings) != 0 || len(files) != 2 {
		t.Fatalf("round trip: %v %+v %v", files, findings, err)
	}
}

// put writes one file under dir, making its directories.
func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func allUnder(paths []string, dir string) bool {
	for _, p := range paths {
		if p != dir && !strings.HasPrefix(p, dir+"/") {
			return false
		}
	}
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for ; n > 0; n /= 10 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
	}
	return string(digits)
}

func le32(v uint32) []byte { return []byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)} }

// runtimeKeepsModes is false where the file system has no execute bit to check.
func runtimeKeepsModes() bool { return os.PathSeparator == '/' }
