package edge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRunCommandsStopsAtFirstFailure(t *testing.T) {
	res := runCommands(context.Background(), [][]string{
		{"sh", "-c", "echo first; echo oops >&2; exit 3"},
		{"echo", "never"},
	}, 10*time.Second)
	if res.ExitCode != 3 || res.TimedOut || res.Truncated {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(res.Output, "$ sh -c echo first") || !strings.Contains(res.Output, "first\n") ||
		!strings.Contains(res.Output, "oops\n") || strings.Contains(res.Output, "never") {
		t.Fatalf("output %q", res.Output)
	}
}

func TestRunCommandsAllSucceed(t *testing.T) {
	res := runCommands(context.Background(), [][]string{{"echo", "a"}, {"sh", "-c", "echo $PATH"}}, 10*time.Second)
	if res.ExitCode != 0 || !strings.Contains(res.Output, "a\n") || !strings.Contains(res.Output, actionPath+"\n") {
		t.Fatalf("got %+v", res)
	}
}

func TestRunCommandsTimeout(t *testing.T) {
	started := time.Now()
	res := runCommands(context.Background(), [][]string{{"sleep", "30"}, {"echo", "never"}}, 300*time.Millisecond)
	if !res.TimedOut || res.ExitCode == 0 || strings.Contains(res.Output, "never") {
		t.Fatalf("got %+v", res)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("took %s", elapsed)
	}
}

func TestRunCommandsTruncatesOutput(t *testing.T) {
	// 3-byte characters, so the cap falls inside one.
	res := runCommands(context.Background(), [][]string{{"sh", "-c", "i=0; while [ $i -lt 30000 ]; do printf '中'; i=$((i+1)); done"}}, 20*time.Second)
	if res.ExitCode != 0 || !res.Truncated || len(res.Output) > maxActionOutput || !utf8.ValidString(res.Output) {
		t.Fatalf("exit %d truncated %v len %d", res.ExitCode, res.Truncated, len(res.Output))
	}
}

func TestRunCommandsMissingProgram(t *testing.T) {
	res := runCommands(context.Background(), [][]string{{"picus-no-such-program"}, {"echo", "never"}}, 10*time.Second)
	if res.ExitCode != exitNotFound || !strings.Contains(res.Output, "picus-no-such-program") || strings.Contains(res.Output, "never") {
		t.Fatalf("got %+v", res)
	}
}

func TestRunActionRefusesBadRequests(t *testing.T) {
	for _, raw := range []string{
		`{"action":"shell.exec","params":{"cmd":"id"}}`,
		`{"action":"files.cleanup","params":{"dir":"/etc","older_than_days":"1"}}`,
		`{"action":"service.restart","params":{"unit":"a;reboot"}}`,
		`not json`,
		// Valid for this catalog, but not the commands the approver saw.
		`{"action":"diag.collect","params":{},"commands":[["uname","-a"]]}`,
		`{"action":"diag.collect","params":{}}`,
	} {
		if res, err := RunAction(context.Background(), json.RawMessage(raw)); err == nil {
			t.Errorf("%s: ran, got %+v", raw, res)
		}
	}
}
