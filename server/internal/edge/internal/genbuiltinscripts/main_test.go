package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBuiltinScriptAllowlistInSync(t *testing.T) {
	want, err := generate("../../../../skills")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join("../..", outputFile))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("Edge builtin script allowlist is missing or out of date. Run go generate ./internal/edge from server/.")
	}
}
