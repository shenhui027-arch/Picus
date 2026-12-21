package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigSummaryExcludesConfidentialFields(t *testing.T) {
	t.Setenv("PICUS_NATIVE_HOME", "")
	file := filepath.Join(t.TempDir(), "application.yaml")
	if err := os.WriteFile(file, []byte("database:\n  password: avoid-printing-secret\nsecurity:\n  initial_admin_password: avoid-printing-secret\nlogging:\n  level: warn\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := configCommand([]string{"summary", "--config", file}, &out, &diag); code != 0 {
		t.Fatalf("configuration summary failed: %s", diag.String())
	}
	if strings.Contains(out.String()+diag.String(), "avoid-printing-secret") || !strings.Contains(out.String(), "logging.level=\"warn\"") {
		t.Fatalf("unexpected summary: %q", out.String())
	}
}
