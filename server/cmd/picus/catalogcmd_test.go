package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogCommandChecksTheGivenDirectory(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := catalogCommand([]string{"check", "--dir", t.TempDir()}, &out, &errOut); code != 0 {
		t.Fatalf("code = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "有效") {
		t.Errorf("stdout = %q", out.String())
	}
	if code := catalogCommand([]string{"lint"}, &out, &errOut); code != 2 {
		t.Errorf("unknown subcommand code = %d", code)
	}
}

func TestCatalogCommandPrintsWarnings(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "host-checks")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "10-load.yaml"), []byte("- id: load_exceeds_cores\n  params: {ratio_min: 1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := catalogCommand([]string{"check", "--dir", root}, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "有效") || !strings.Contains(errOut.String(), "警告") || !strings.Contains(errOut.String(), "params.ratio_min") {
		t.Fatalf("退出码 %d，stdout %q，stderr %q", code, out.String(), errOut.String())
	}
}
