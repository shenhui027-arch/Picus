package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"picus/internal/investeval"
)

func TestEvalRunPendingRecordingNeedsNoModel(t *testing.T) {
	const name = "h13-host-cpu-busy-no-container-metrics"
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := evalRun(t.Context(), []string{"drills", "--only", name, "--out", dir, "--repeat", "1",
		"--model", "unconfigured-evaluation-model", "--judge", "unconfigured-judge"}, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "待录制（已跳过）") {
		t.Fatalf("exit %d, stdout %s, stderr %s", code, &stdout, &stderr)
	}
	outcome, err := investeval.ReadOutcome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcome.Results) != 1 || outcome.Results[0].Name != name || outcome.Results[0].SkipReason == "" ||
		outcome.Summary.Skipped != 1 || outcome.Summary.Pass.Trials != 0 {
		t.Fatalf("outcome: %+v", outcome)
	}
	md, err := os.ReadFile(filepath.Join(dir, investeval.SummaryFile))
	if err != nil || !strings.Contains(string(md), outcome.Results[0].SkipReason) {
		t.Fatalf("missing skip reason in summary: %v\n%s", err, md)
	}
}
