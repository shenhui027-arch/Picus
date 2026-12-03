package edge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

func TestRunActionOperation(t *testing.T) {
	const opID = "op-00000000000000000000000000000001"
	for _, tt := range []string{"replay", "conflict", "interrupted", "busy", "unavailable", "no state dir"} {
		t.Run(tt, func(t *testing.T) {
			dir := t.TempDir()
			root := filepath.Join(dir, "cleanup")
			old := filepath.Join(root, "old.log")
			oldFile(t, old, 30*24*time.Hour)
			scope, err := actioncatalog.ParseScope(true, "", root+","+filepath.Join(dir, "other"), "")
			if err != nil {
				t.Fatal(err)
			}
			ledger := &ActionLedger{Dir: filepath.Join(dir, "action-ledger")}
			e := &Executor{Scope: scope, ActionLedger: ledger}
			request := func(path string) edgeproto.ActionRunParams {
				params := map[string]string{"dir": path, "older_than_days": "1"}
				steps, err := actioncatalog.Steps("files.cleanup", params)
				if err != nil {
					t.Fatal(err)
				}
				return edgeproto.ActionRunParams{OpID: opID, Action: "files.cleanup", Params: params, Steps: steps}
			}
			p := request(root)
			runAction := func(raw json.RawMessage) (any, error) {
				return e.RunAction(t.Context(), raw)
			}
			call := func(p edgeproto.ActionRunParams) (any, error) {
				raw, err := json.Marshal(p)
				if err != nil {
					t.Fatal(err)
				}
				return runAction(raw)
			}
			run := func(p edgeproto.ActionRunParams) edgeproto.ActionResult {
				result, err := call(p)
				if err != nil {
					t.Fatal(err)
				}
				return result.(edgeproto.ActionResult)
			}
			checkOp := func(state string, result *edgeproto.ActionResult) {
				t.Helper()
				raw, _ := json.Marshal(edgeproto.ActionOpParams{OpID: opID})
				got, err := e.ActionOp(t.Context(), raw)
				if err != nil {
					t.Fatal(err)
				}
				r := got.(edgeproto.ActionOpResult)
				if r.State != state || (r.Result == nil) != (result == nil) || result != nil && *r.Result != *result {
					t.Fatalf("action.op = %+v, want %s / %+v", r, state, result)
				}
			}
			switch tt {
			case "replay", "conflict":
				checkOp(edgeproto.ActionOpNotSeen, nil)
				first := run(p)
				if first.ExitCode != 0 || first.Replayed || exists(old) {
					t.Fatalf("first execution = %+v, old file still present = %t", first, exists(old))
				}
				// Restart the executor and restore the input. A second execution would delete it.
				e = &Executor{Scope: scope, ActionLedger: &ActionLedger{Dir: ledger.Dir}}
				oldFile(t, old, 30*24*time.Hour)
				checkOp(edgeproto.ActionOpFinished, &first)
				if tt == "replay" {
					second := run(p)
					first.Replayed = true
					if second != first || !exists(old) {
						t.Fatalf("replay = %+v, want %+v and an untouched file", second, first)
					}
				} else {
					other := filepath.Join(dir, "other", "old.log")
					oldFile(t, other, 30*24*time.Hour)
					if got := run(request(filepath.Dir(other))); got.Reason != edgeproto.ActionReasonOpConflict || got.ExitCode == 0 || !exists(other) {
						t.Fatalf("conflicting execution = %+v", got)
					}
				}
				for path, want := range map[string]os.FileMode{ledger.Dir: 0700, ledger.path(opID): 0600} {
					info, err := os.Stat(path)
					if err != nil || info.Mode().Perm() != want {
						t.Fatalf("%s: mode %v, error %v, want %o", path, info, err, want)
					}
				}
			case "interrupted":
				if entry, err := ledger.Begin(opID, actionFingerprint(p)); err != nil || entry != nil {
					t.Fatalf("begin = %+v, %v", entry, err)
				}
				e.ActionLedger = &ActionLedger{Dir: ledger.Dir}
				checkOp(edgeproto.ActionOpRunning, nil)
				if got := run(p); got.Reason != edgeproto.ActionReasonOpInterrupted || got.ExitCode == 0 || !exists(old) {
					t.Fatalf("interrupted execution = %+v", got)
				}
			case "busy":
				e.running.Store(true)
				if _, err := call(p); err == nil || err.Error() != "busy" || !exists(old) {
					t.Fatalf("busy refusal = %v, old file present = %t", err, exists(old))
				}
				checkOp(edgeproto.ActionOpNotSeen, nil)
				e.running.Store(false)
				if got := run(p); got.ExitCode != 0 || got.Replayed || exists(old) {
					t.Fatalf("retry after busy = %+v", got)
				}
			case "unavailable", "no state dir":
				if tt == "unavailable" {
					// A file in place of the directory cannot be written to, including as root.
					if err := os.WriteFile(ledger.Dir, nil, 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					a := &Agent{Scope: scope}
					a.defaults()
					if features := helloFeatures(a.methods); slices.Contains(features, edgeproto.FeatureActionOp) || !slices.Contains(features, edgeproto.FeatureAction) {
						t.Fatalf("features without state directory: %v", features)
					}
					runAction = func(raw json.RawMessage) (any, error) {
						return a.methods[edgeproto.MethodActionRun](t.Context(), raw)
					}
				}
				if got := run(p); got.Reason != edgeproto.ActionReasonOpLedgerUnavailable || got.ExitCode == 0 || !exists(old) {
					t.Fatalf("execution without ledger = %+v", got)
				}
				p.OpID = ""
				if got := run(p); got.ExitCode != 0 || exists(old) {
					t.Fatalf("legacy execution without ledger = %+v", got)
				}
			}
		})
	}
}
