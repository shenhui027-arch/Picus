package edge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

const (
	fixtureFile = "/etc/fixture/fixture.conf"
	fixtureRoot = "/etc/fixture"
)

func changeTestOp(n int) string { return fmt.Sprintf("op-%032x", n) }

func changeTestScope() actioncatalog.Scope {
	return actioncatalog.Scope{
		Actions: true, PackageDir: "/var/fixtures", Packages: []string{"fixture"},
		Units: []string{"fixture.service"}, BackupDir: "/var/fixture-backup", BackupMaxMB: 512,
		ConfigFiles: []actioncatalog.ConfigGrant{{Format: actioncatalog.FormatNginx, Path: fixtureFile, Fields: []string{"limit"}}},
	}
}

func changeTestParams(t *testing.T, action string, params map[string]string) edgeproto.ChangeRunParams {
	t.Helper()
	steps, err := actioncatalog.ChangeSteps(action, params)
	if err != nil {
		t.Fatal(err)
	}
	return edgeproto.ChangeRunParams{OpID: changeTestOp(1), Action: action, Params: params, Steps: steps, NotAfter: time.Now().Add(time.Minute)}
}

func changeTestRaw(p any) json.RawMessage {
	raw, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return raw
}

func changeTestPackage(t *testing.T) edgeproto.ChangeRunParams {
	t.Helper()
	p := changeTestParams(t, "package.switch_version", map[string]string{
		"package": "fixture", "from_version": "1", "to_version": "2", "artifact": strings.Repeat("a", 64),
	})
	p.Expect = edgeproto.ChangeExpect{Package: "fixture", FromVersion: "1"}
	return p
}

func changeTestConfig(t *testing.T, fields string) edgeproto.ChangeRunParams {
	t.Helper()
	return changeTestParams(t, "config.apply", map[string]string{
		"root": fixtureRoot, "file": "fixture.conf", "fields": fields,
		"baseline": strings.Repeat("a", 64), "backup_id": "bk-" + strings.Repeat("b", 32),
	})
}

// Serve one request per connection, as systemd's accepted socket would.
func changeTestHelper(t *testing.T, respond func(changeHelperRequest) changeHelperResponse) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "px-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "c")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var calls sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			calls.Add(1)
			go func() {
				defer calls.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				var req changeHelperRequest
				if json.NewDecoder(conn).Decode(&req) == nil {
					_ = json.NewEncoder(conn).Encode(respond(req))
				}
			}()
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); <-done; calls.Wait() })
	return socket
}

func TestChangeRunRefusals(t *testing.T) {
	config := changeTestConfig(t, "{\"different\":\"value\"}")
	unit := changeTestParams(t, "service.reload", map[string]string{"unit": "another.service"})
	var calls atomic.Int32
	socket := changeTestHelper(t, func(req changeHelperRequest) changeHelperResponse {
		calls.Add(1)
		return changeHelperDenied("unexpected")
	})
	for _, tc := range []struct {
		reason string
		edit   func(*edgeproto.ChangeRunParams, *actioncatalog.Scope)
	}{
		{"actions_disabled", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { s.Actions = false }},
		{"op_invalid", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { p.OpID = "../bad" }},
		{"unknown_action", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { p.Action = "diag.collect" }},
		{"invalid_params:artifact", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { delete(p.Params, "artifact") }},
		{"invalid_params:extra", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { p.Params["extra"] = "--option" }},
		{"catalog_mismatch", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { p.Steps = nil }},
		{"package_not_allowed", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { s.Packages = nil }},
		{"field_not_allowed", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { *p = config }},
		{"unit_not_allowed", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) { *p = unit }},
		{"approval_expired", func(p *edgeproto.ChangeRunParams, s *actioncatalog.Scope) {
			p.NotAfter = time.Now().Add(-edgeproto.ChangeClockSkew - time.Minute)
		}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			p, scope := changeTestPackage(t), changeTestScope()
			tc.edit(&p, &scope)
			x := &ChangeExecutor{Executor: &Executor{Scope: scope}, Ledger: &ChangeLedger{Dir: t.TempDir()}, Helper: socket}
			result, err := x.Run(context.Background(), changeTestRaw(p))
			entry, exists, ledgerErr := x.Ledger.Get(changeTestOp(1))
			if ledgerErr != nil {
				t.Fatal(ledgerErr)
			}
			if tc.reason == "approval_expired" {
				receipt, ok := result.(edgeproto.ChangeReceipt)
				if err != nil || !ok || receipt.Status != edgeproto.ChangeRefused || receipt.Reason != tc.reason ||
					!exists || entry.Receipt == nil || entry.Receipt.Reason != tc.reason {
					t.Fatalf("result=%+v error=%v entry=%+v", result, err, entry)
				}
			} else if err == nil || err.Error() != tc.reason || exists {
				t.Fatalf("result=%+v error=%v entry=%+v", result, err, entry)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("helper calls=%d", calls.Load())
	}
}

func TestServiceRestartChangeReplayAndOrdinaryEntry(t *testing.T) {
	const unit = "fixture.service"
	dir, err := os.MkdirTemp("", "px-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "r")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var checks, restarts atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err == nil {
				switch line {
				case "check " + unit + "\n":
					checks.Add(1)
					fmt.Fprintln(conn, "ok")
				case "restart " + unit + "\n":
					restarts.Add(1)
					fmt.Fprintln(conn, "exit 0")
				default:
					fmt.Fprintln(conn, "denied")
				}
				if unix, ok := conn.(*net.UnixConn); ok {
					_ = unix.CloseWrite()
				}
			}
			conn.Close()
		}
	}()
	t.Cleanup(func() { listener.Close(); <-done })
	executor := &Executor{
		Scope: actioncatalog.Scope{Actions: true, Units: []string{unit}}, RestartHelper: socket,
		unitState: func(_ context.Context, name string) (string, error) {
			if name != unit {
				return "", fmt.Errorf("unexpected unit: %s", name)
			}
			return "active", nil
		},
	}
	x := &ChangeExecutor{Executor: executor, Ledger: &ChangeLedger{Dir: t.TempDir()}}
	p := changeTestParams(t, "service.restart", map[string]string{"unit": unit})
	p.Expect.Unit = unit
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	precheck, err := x.Precheck(ctx, changeTestRaw(edgeproto.ChangePrecheckParams{
		Actions: []edgeproto.ChangeActionCheck{{Key: "restart", Action: p.Action, Params: p.Params}},
	}))
	pre, ok := precheck.(edgeproto.ChangePrecheckResult)
	if err != nil || !ok || len(pre.Actions) != 1 || !pre.Actions[0].OK || checks.Load() != 1 || restarts.Load() != 0 {
		t.Fatalf("restart precheck: %+v, %v", precheck, err)
	}
	got, err := x.Run(ctx, changeTestRaw(p))
	first, ok := got.(edgeproto.ChangeReceipt)
	if err != nil || !ok || first.Status != edgeproto.ChangeSucceeded || first.OpID != p.OpID ||
		first.After == nil || first.After.UnitActive != "active" || restarts.Load() != 1 {
		t.Fatalf("restart receipt: %+v, %v, restarts=%d", got, err, restarts.Load())
	}
	got, err = x.Run(ctx, changeTestRaw(p))
	first.Replayed = true
	if err != nil || !reflect.DeepEqual(got, first) || restarts.Load() != 1 {
		t.Fatalf("replayed restart receipt: %+v, %v, restarts=%d", got, err, restarts.Load())
	}
	ordinary := edgeproto.ActionRunParams{Action: p.Action, Params: p.Params, Steps: p.Steps}
	got, err = executor.RunAction(ctx, changeTestRaw(ordinary))
	result, ok := got.(edgeproto.ActionResult)
	if err != nil || !ok || result.ExitCode != 0 || restarts.Load() != 2 {
		t.Fatalf("ordinary restart: %+v, %v, restarts=%d", got, err, restarts.Load())
	}
}

func TestChangeRunReplaySameOpIDOnce(t *testing.T) {
	var writes atomic.Int32
	started, stop := make(chan struct{}), make(chan struct{}, 1)
	defer close(stop)
	socket := changeTestHelper(t, func(req changeHelperRequest) changeHelperResponse {
		switch req.Op {
		case "config.digest":
			return changeHelperValue(configDigestResult{Config: map[string]string{fixtureFile: strings.Repeat("a", 64)}})
		case "config.backup":
			if writes.Add(1) == 1 {
				close(started)
				<-stop
			}
			return changeHelperValue(edgeproto.BackupReceipt{ID: "bk-" + strings.Repeat("b", 32)})
		default:
			return changeHelperDenied("unexpected")
		}
	})
	x := &ChangeExecutor{Executor: &Executor{Scope: changeTestScope()}, Ledger: &ChangeLedger{Dir: t.TempDir()}, Helper: socket}
	p := changeTestParams(t, "config.backup", map[string]string{"root": fixtureRoot})
	p.Expect.Config = map[string]string{fixtureFile: strings.Repeat("a", 64)}
	raw := changeTestRaw(p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type attempt struct {
		result any
		err    error
	}
	finished := make(chan attempt, 1)
	go func() {
		result, err := x.Run(ctx, raw)
		finished <- attempt{result, err}
	}()
	select {
	case <-started:
	case first := <-finished:
		t.Fatalf("first write did not reach helper: %+v", first)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := x.Run(ctx, raw); err == nil || err.Error() != "busy" {
		t.Fatalf("concurrent operation error=%v", err)
	}
	stop <- struct{}{}
	first := <-finished
	initial, ok := first.result.(edgeproto.ChangeReceipt)
	if first.err != nil || !ok || initial.Status != edgeproto.ChangeSucceeded {
		t.Fatalf("first receipt=%+v error=%v", first.result, first.err)
	}
	got, err := x.Run(ctx, raw)
	initial.Replayed = true
	if err != nil || !reflect.DeepEqual(initial, got) || writes.Load() != 1 {
		t.Fatalf("replay=%+v want=%+v writes=%d error=%v", got, initial, writes.Load(), err)
	}
	conflict := changeTestParams(t, "config.backup", map[string]string{"root": "/etc"})
	if _, err := x.Run(ctx, changeTestRaw(conflict)); err != ErrOpConflict {
		t.Fatalf("conflicting operation error=%v", err)
	}
}

func TestChangeRunPreconditions(t *testing.T) {
	var writes atomic.Int32
	socket := changeTestHelper(t, func(req changeHelperRequest) changeHelperResponse {
		switch req.Op {
		case "package.preview":
			r := changeHelperValue(edgeproto.ChangeActionFinding{InstalledVersion: "9"})
			r.Denied, r.Reason = true, "precondition:source_version"
			return r
		case "config.digest":
			digests := map[string]string{fixtureFile: strings.Repeat("e", 64)}
			if req.Args["action"] == "config.backup" {
				digests["/etc/fixture/new.conf"] = strings.Repeat("f", 64)
			}
			return changeHelperValue(configDigestResult{Config: digests})
		default:
			writes.Add(1)
			return changeHelperDenied("unexpected")
		}
	})
	config := changeTestConfig(t, "{\"limit\":\"6\"}")
	config.Expect.Config = map[string]string{fixtureFile: strings.Repeat("a", 64)}
	backup := changeTestParams(t, "config.backup", map[string]string{"root": fixtureRoot})
	backup.Expect.Config = map[string]string{fixtureFile: strings.Repeat("e", 64)}
	unit := changeTestParams(t, "service.reload", map[string]string{"unit": "fixture.service"})
	unit.Expect.Unit = "fixture.service"
	for _, tc := range []struct {
		params edgeproto.ChangeRunParams
		reason string
		term   bool
	}{
		{changeTestPackage(t), "source_version", false},
		{config, "config_baseline", false},
		{backup, "config_baseline", false},
		{unit, "unit", false},
		{changeTestPackage(t), "terminal_open", true},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			x := &ChangeExecutor{
				Executor: &Executor{Scope: changeTestScope(), unitState: func(context.Context, string) (string, error) { return "unknown", nil }},
				Ledger:   &ChangeLedger{Dir: t.TempDir()}, Helper: socket, terminalOpen: func() bool { return tc.term },
			}
			result, err := x.Run(context.Background(), changeTestRaw(tc.params))
			r, ok := result.(edgeproto.ChangeReceipt)
			if err != nil || !ok || r.Status != edgeproto.ChangeRefused || r.Reason != "precondition:"+tc.reason || !tc.term && r.Before == nil {
				t.Fatalf("receipt=%+v error=%v", result, err)
			}
		})
	}
	if writes.Load() != 0 {
		t.Fatalf("writes=%d", writes.Load())
	}
}

func TestChangeRunAlreadyAtUpstreamTarget(t *testing.T) {
	const installed = "1:2-1.el7"
	socket := changeTestHelper(t, func(req changeHelperRequest) changeHelperResponse {
		if req.Op != "package.preview" {
			t.Errorf("unexpected op %q", req.Op)
			return changeHelperDenied("unexpected")
		}
		return changeHelperValue(edgeproto.ChangeActionFinding{InstalledVersion: installed, AlreadyAt: true})
	})
	x := &ChangeExecutor{Executor: &Executor{Scope: changeTestScope()}, Ledger: &ChangeLedger{Dir: t.TempDir()}, Helper: socket}
	result, err := x.Run(context.Background(), changeTestRaw(changeTestPackage(t)))
	r, ok := result.(edgeproto.ChangeReceipt)
	if err != nil || !ok || r.Status != edgeproto.ChangeSucceeded || !r.AlreadyAt ||
		r.Before == nil || r.Before.InstalledVersion != installed || r.After == nil || r.After.InstalledVersion != installed {
		t.Fatalf("receipt=%+v error=%v", result, err)
	}
}

func TestChangeOpAfterCrash(t *testing.T) {
	ledger := &ChangeLedger{Dir: t.TempDir()}
	id := changeTestOp(1)
	if _, _, err := ledger.Begin(id, "expected", "service.reload", map[string]string{"unit": "fixture.service"}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.SetBefore(id, edgeproto.ChangeState{UnitActive: "inactive"}); err != nil {
		t.Fatal(err)
	}
	x := &ChangeExecutor{
		Executor: &Executor{unitState: func(context.Context, string) (string, error) { return "active", nil }},
		Ledger:   &ChangeLedger{Dir: ledger.Dir},
	}
	check := func(id, want string) edgeproto.ChangeReceipt {
		t.Helper()
		result, err := x.Op(context.Background(), changeTestRaw(edgeproto.ChangeOpParams{OpID: id}))
		r, ok := result.(edgeproto.ChangeReceipt)
		if err != nil || !ok || r.Status != want {
			t.Fatalf("op(%s)=%+v error=%v, want %s", id, result, err, want)
		}
		return r
	}
	unknown := check(id, edgeproto.ChangeUnknown)
	if unknown.Before == nil || unknown.Before.UnitActive != "inactive" || unknown.After == nil || unknown.After.UnitActive != "active" {
		t.Fatalf("receipt lacks live state: %+v", unknown)
	}
	check(changeTestOp(2), edgeproto.ChangeNotSeen)
	x.activeOp = id
	check(id, edgeproto.ChangeInProgress)
	x.activeOp = ""
	if err := ledger.Finish(id, edgeproto.ChangeReceipt{OpID: id, Status: edgeproto.ChangeSucceeded}); err != nil {
		t.Fatal(err)
	}
	if !check(id, edgeproto.ChangeSucceeded).Replayed {
		t.Fatal("finished ledger entry was not replayed")
	}
	var helperBusy atomic.Bool
	x.Helper = changeTestHelper(t, func(req changeHelperRequest) changeHelperResponse {
		if req.Op == "check" && req.Args["action"] == "config.backup" {
			return changeHelperValue(helperBusy.Load())
		}
		if req.Op == "config.digest" {
			return changeHelperValue(configDigestResult{Config: map[string]string{}})
		}
		return changeHelperDenied("unexpected")
	})
	id = changeTestOp(3)
	if _, _, err := ledger.Begin(id, "expected", "config.backup", map[string]string{"root": fixtureRoot}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.SetBefore(id, edgeproto.ChangeState{}); err != nil {
		t.Fatal(err)
	}
	helperBusy.Store(true)
	check(id, edgeproto.ChangeInProgress)
	helperBusy.Store(false)
	check(id, edgeproto.ChangeUnknown)
}

func TestChangeHelperRefusesUnknownOrUnauthorizedRequests(t *testing.T) {
	scope := changeTestScope()
	for _, tc := range []struct {
		line, reason string
	}{
		{`{"op":"check","args":{},"program":"/bin/sh"}`, "invalid_request"},
		{`{"op":"run","args":{"program":"/bin/sh"}}`, "invalid_request"},
		{`{"op":"package.preview","args":{"package":"other","from_version":"1","to_version":"2"}}`, "package_not_allowed"},
		{`{"op":"config.digest","args":{"action":"config.apply","root":"/etc/fixture","file":"fixture.conf","fields":"{\"limit\":\"2\"}","format":"properties"}}`, "config_not_allowed"},
		{`{"op":"probe.binary","args":{"path":"/bin/false","args":"[\"-t\"]"}}`, "unsupported"},
		{`{"op":"probe.binary","args":{"path":"/usr/sbin/nginx","args":"[\"-t\",\"-q\"]"}}`, "unsupported"},
		{`{"op":"probe.binary","args":{"path":"/usr/sbin/nginx","args":"[\"-t\"]","pattern":".*"}}`, "invalid_request"},
	} {
		var out bytes.Buffer
		if code := RunChangeHelper(strings.NewReader(tc.line+"\n"), &out, scope); code != 0 {
			t.Fatalf("request %s code=%d", tc.line, code)
		}
		var response changeHelperResponse
		if err := json.Unmarshal(out.Bytes(), &response); err != nil || !response.Denied || response.Reason != tc.reason {
			t.Fatalf("request=%s response=%s error=%v", tc.line, out.String(), err)
		}
	}
}

func TestChangeBinaryProbeWithHelper(t *testing.T) {
	wantOutput := "nginx: configuration file test is successful\n"
	socket := changeTestHelper(t, func(req changeHelperRequest) changeHelperResponse {
		want := changeHelperRequest{Op: changeHelperBinaryProbe, Args: map[string]string{"path": "/usr/sbin/nginx", "args": `["-t"]`}}
		if !reflect.DeepEqual(req, want) {
			t.Errorf("request=%+v want=%+v", req, want)
		}
		return changeHelperResponse{Output: wantOutput}
	})
	x := &ChangeExecutor{Helper: socket}
	got := x.runChangeProbe(context.Background(), edgeproto.ChangeProbe{Key: "config_test", Kind: "binary", Path: "/usr/sbin/nginx", Args: []string{"-t"}})
	if !got.OK || got.Output != wantOutput || got.Key != "config_test" || got.Reason != "" {
		t.Fatalf("probe result=%+v", got)
	}
}

func TestChangeBinaryProbeWithoutHelper(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Use this test executable to exercise the local subprocess without a system nginx.
	allowed := &binaryProbes[0]
	original := *allowed
	t.Cleanup(func() { *allowed = original })
	allowed.Path, allowed.Args = executable, []string{"-test.list=^TestChangeBinaryProbeWithoutHelper$"}
	x := &ChangeExecutor{}
	got := x.runChangeProbe(context.Background(), edgeproto.ChangeProbe{Kind: "binary", Path: allowed.Path, Args: allowed.Args})
	if !got.OK || strings.TrimSpace(got.Output) != "TestChangeBinaryProbeWithoutHelper" {
		t.Fatalf("local probe result=%+v", got)
	}
}

func TestChangeLedger(t *testing.T) {
	now := time.Now().UTC()
	ledger := &ChangeLedger{Dir: t.TempDir(), now: func() time.Time { return now }}
	id, unfinished := changeTestOp(1), changeTestOp(2)
	var newOperations atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, known, err := ledger.Begin(id, "fp", "config.apply", map[string]string{"fields": "{\"limit\":\"private-fixture-value\"}"})
			if err != nil {
				t.Error(err)
			} else if !known {
				newOperations.Add(1)
			}
		}()
	}
	wg.Wait()
	if newOperations.Load() != 1 {
		t.Fatalf("new operations=%d", newOperations.Load())
	}
	raw, err := os.ReadFile(ledger.path(id))
	if err != nil || strings.Contains(string(raw), "private-fixture-value") || !strings.Contains(string(raw), "limit") {
		t.Fatalf("incorrect persisted fields: %s error=%v", raw, err)
	}
	if err := ledger.Forget(id); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := ledger.Get(id); err != nil || exists {
		t.Fatalf("forgotten op exists=%v error=%v", exists, err)
	}
	for _, opID := range []string{id, unfinished} {
		if _, _, err = ledger.Begin(opID, "fp", "service.reload", nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := ledger.SetBefore(id, edgeproto.ChangeState{}); err != nil {
		t.Fatal(err)
	}
	if ledger.Forget(id) == nil {
		t.Fatal("forgot an entry with Before state")
	}
	receipt := edgeproto.ChangeReceipt{OpID: id, Status: edgeproto.ChangeFailed, FinishedAt: &now}
	if err := ledger.Finish(id, receipt); err != nil {
		t.Fatal(err)
	}
	if ledger.Finish(id, edgeproto.ChangeReceipt{OpID: id, Status: edgeproto.ChangeSucceeded}) == nil || ledger.Forget(id) == nil {
		t.Fatal("finished entry was changed")
	}
	corrupt := changeTestOp(3)
	if err := os.WriteFile(ledger.path(corrupt), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ledger.Get(corrupt); err == nil {
		t.Fatal("corrupt ledger did not error")
	}
	if err := os.Remove(ledger.path(corrupt)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(LedgerRetention + time.Hour)
	if err := ledger.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ledger.Get(id); err != nil || ok {
		t.Fatalf("expired operation exists=%v error=%v", ok, err)
	}
	for i := 4; i <= LedgerMax+4; i++ {
		start := now.Add(time.Duration(i-LedgerMax-5) * time.Second)
		entry := LedgerEntry{OpID: changeTestOp(i), Fingerprint: "fp", Action: "service.reload", StartedAt: start,
			Receipt: &edgeproto.ChangeReceipt{OpID: changeTestOp(i), Status: edgeproto.ChangeSucceeded, FinishedAt: &start}}
		if err := os.WriteFile(ledger.path(entry.OpID), changeTestRaw(entry), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ledger.Sweep(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(ledger.Dir)
	if err != nil || len(entries) != LedgerMax {
		t.Fatalf("retained=%d error=%v", len(entries), err)
	}
	for _, opID := range []string{unfinished, changeTestOp(LedgerMax + 4)} {
		if _, ok, err := ledger.Get(opID); err != nil || !ok {
			t.Fatalf("entry %s trimmed: %v %v", opID, ok, err)
		}
	}
	if _, ok, err := ledger.Get(changeTestOp(4)); err != nil || ok {
		t.Fatalf("oldest completed entry retained: %v %v", ok, err)
	}
}

func TestApplyFieldsEditors(t *testing.T) {
	for _, tc := range []struct {
		name, format, input string
		fields              map[string]string
		want, reason        string
	}{
		{"properties_last", "properties", "# title\r\n\r\nkey=1\r\nkey: 2\r\nother=9\r\n", map[string]string{"key": "4", "new": "8"}, "# title\r\n\r\nkey=1\r\nkey: 4\r\nother=9\r\nnew=8\r\n", ""},
		{"redis_replace", "redis", "# title\n\nLimit  1\nother 9\n", map[string]string{"limit": "4"}, "# title\n\nLimit  4\nother 9\n", ""},
		{"redis_append", "redis", "# title\n", map[string]string{"limit": "4"}, "# title\nlimit 4\n", ""},
		{"redis_repeated", "redis", "limit 1\nLIMIT 2\n", map[string]string{"limit": "4"}, "", "field_multi"},
		{"nginx_main", "nginx", "# title\n\nlimit  1; # tail\nblock {\n  other 2;\n}\n", map[string]string{"limit": "4"}, "# title\n\nlimit  4; # tail\nblock {\n  other 2;\n}\n", ""},
		{"nginx_block", "nginx", "block {\n limit 1;\n}\n", map[string]string{"limit": "4"}, "", "field_unsupported"},
		{"nginx_multiline", "nginx", "limit\n  1;\n", map[string]string{"limit": "4"}, "", "field_unsupported"},
		{"nginx_absent", "nginx", "# limit 1;\n", map[string]string{"limit": "4"}, "", "field_absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, reason := applyFields(tc.format, []byte(tc.input), tc.fields)
			if reason != tc.reason || string(out) != tc.want {
				t.Fatalf("output=%q reason=%q, want output=%q reason=%q", out, reason, tc.want, tc.reason)
			}
		})
	}
}

func TestBinaryProbesOnlyFromTable(t *testing.T) {
	x := &ChangeExecutor{Executor: &Executor{}}
	for _, p := range []edgeproto.ChangeProbe{
		{Key: "custom", Kind: "binary", Path: "/bin/echo", Args: []string{"unexpected"}},
		{Key: "wrong_args", Kind: "binary", Path: "/usr/sbin/nginx", Args: []string{"--version"}},
	} {
		res := x.runChangeProbe(context.Background(), p)
		if res.OK || res.Reason != "unsupported" || res.Output != "" || res.Key != p.Key {
			t.Fatalf("executed an unregistered binary probe: %+v", res)
		}
	}
}
