package main

import (
	"path/filepath"
	"testing"
)

func TestInvalidCAFileFailsWithExitUsage(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nonexistent-ca.pem")
	code := run([]string{"enroll", "--server", "https://picus.example.com", "--token", "tok", "--ca-file", missing})
	if code != exitUsage {
		t.Fatalf("run with missing --ca-file = %d, want %d", code, exitUsage)
	}
}
