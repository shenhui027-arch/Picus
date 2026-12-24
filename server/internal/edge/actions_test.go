package edge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

func execSteps(argvs ...[]string) []actioncatalog.Step {
	steps := make([]actioncatalog.Step, len(argvs))
	for i, argv := range argvs {
		steps[i] = actioncatalog.Step{Exec: argv}
	}
	return steps
}

func TestRunStepsStopsAtFirstFailure(t *testing.T) {
	res := (&Executor{}).runSteps(context.Background(), execSteps(
		[]string{"sh", "-c", "echo first; echo oops >&2; exit 3"},
		[]string{"echo", "never"},
	), 10*time.Second)
	if res.ExitCode != 3 || res.TimedOut || res.Truncated {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(res.Output, "$ sh -c echo first") || !strings.Contains(res.Output, "first\n") ||
		!strings.Contains(res.Output, "oops\n") || strings.Contains(res.Output, "never") {
		t.Fatalf("output %q", res.Output)
	}
}

func TestRunStepsAllSucceed(t *testing.T) {
	res := (&Executor{}).runSteps(context.Background(), execSteps([]string{"echo", "a"}, []string{"sh", "-c", "echo $PATH"}), 10*time.Second)
	if res.ExitCode != 0 || !strings.Contains(res.Output, "a\n") || !strings.Contains(res.Output, actionPath+"\n") {
		t.Fatalf("got %+v", res)
	}
}

func TestRunStepsTruncatesOutput(t *testing.T) {
	// 3-byte characters, so the cap falls inside one.
	res := (&Executor{}).runSteps(context.Background(), execSteps([]string{"sh", "-c", "i=0; while [ $i -lt 30000 ]; do printf '中'; i=$((i+1)); done"}), 20*time.Second)
	if res.ExitCode != 0 || !res.Truncated || len(res.Output) > maxActionOutput || !utf8.ValidString(res.Output) {
		t.Fatalf("exit %d truncated %v len %d", res.ExitCode, res.Truncated, len(res.Output))
	}
}

func TestRunStepsMissingProgram(t *testing.T) {
	res := (&Executor{}).runSteps(context.Background(), execSteps([]string{"picus-no-such-program"}, []string{"echo", "never"}), 10*time.Second)
	if res.ExitCode != exitNotFound || !strings.Contains(res.Output, "picus-no-such-program") || strings.Contains(res.Output, "never") {
		t.Fatalf("got %+v", res)
	}
}

// The Edge rebuilds the steps itself and checks them against its owner's scope before doing anything.
func TestRunActionRefusals(t *testing.T) {
	scope, err := actioncatalog.ParseScope(true, "nginx", "/srv/cache", "")
	if err != nil {
		t.Fatal(err)
	}
	restart, _ := actioncatalog.Steps("service.restart", map[string]string{"unit": "nginx"})
	request := func(action string, params map[string]string, steps []actioncatalog.Step) string {
		raw, _ := json.Marshal(edgeproto.ActionRunParams{Action: action, Params: params, Steps: steps})
		return string(raw)
	}
	for _, tc := range []struct {
		name  string
		scope actioncatalog.Scope
		raw   string
		want  string
	}{
		{"not json", scope, `not json`, "invalid_request"},
		{"actions off", actioncatalog.Scope{}, request("service.restart", map[string]string{"unit": "nginx"}, restart), "actions_disabled"},
		{"unknown action", scope, `{"action":"shell.exec","params":{"cmd":"id"}}`, "unknown_action"},
		// Change actions only run through change.run, with an operation id and expectations.
		{"change-only action", scope, `{"action":"package.switch_version","params":{"package":"nginx"}}`, "change_only"},
		{"bad parameter", scope, `{"action":"service.restart","params":{"unit":"a;reboot"}}`, "invalid_params:unit"},
		{"unit outside the scope", scope, request("service.restart", map[string]string{"unit": "redis"}, nil), "unit_not_allowed"},
		{"container outside the scope", scope, request("docker.restart", map[string]string{"container": "redis"}, nil), "container_not_allowed"},
		{"bad container name", scope, `{"action":"docker.restart","params":{"container":"--force"}}`, "invalid_params:container"},
		{"denied picus container", scope, `{"action":"docker.restart","params":{"container":"picus-server"}}`, "invalid_params:container"},
		{"dir outside the scope", scope, request("files.cleanup", map[string]string{"dir": "/etc", "older_than_days": "1"}, nil), "dir_not_allowed"},
		// Valid for this catalog and scope, but not the steps the approver saw.
		{"different steps", scope, request("service.restart", map[string]string{"unit": "nginx"}, restart[:1]), "catalog_mismatch"},
		{"no steps", scope, request("diag.collect", map[string]string{}, nil), "catalog_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := (&Executor{Scope: tc.scope}).RunAction(context.Background(), json.RawMessage(tc.raw))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v (result %+v), want %s", err, res, tc.want)
			}
		})
	}
}

func TestWaitActive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		states []string
		want   int
		output string
	}{
		{"settles", []string{"activating", "activating", "active"}, 0, "app.service is active"},
		{"fails while starting", []string{"activating", "failed"}, 1, "app.service is failed"},
		{"never settles", []string{"activating"}, 1, "app.service is still activating after 1s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			e := &Executor{pollEvery: 10 * time.Millisecond, unitState: func(_ context.Context, unit string) (string, error) {
				if unit != "app.service" {
					return "", errors.New("wrong unit " + unit)
				}
				state := tc.states[min(calls, len(tc.states)-1)]
				calls++
				return state, nil
			}}
			var out strings.Builder
			got := e.waitActive(context.Background(), map[string]string{"unit": "app.service", "timeout_seconds": "1"}, &out)
			if got != tc.want || !strings.Contains(out.String(), tc.output) {
				t.Fatalf("exit %d, output %q", got, out.String())
			}
		})
	}
}
