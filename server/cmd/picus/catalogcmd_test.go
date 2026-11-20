package main

import (
	"bytes"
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
