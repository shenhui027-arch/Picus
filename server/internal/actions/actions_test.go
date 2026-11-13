package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/store"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_actions"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	testPool, err = store.Open(ctx, parsed.String())
	if err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

// fakeDevices has one device, 3, and answers every call with result or err.
type fakeDevices struct {
	mu     sync.Mutex
	calls  []edgeproto.ActionRunParams
	result edgeproto.ActionResult
	err    error
}

func (f *fakeDevices) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{{ID: 3, Name: "edge-demo-01", Status: "online"}}, nil
}

func (f *fakeDevices) Call(_ context.Context, deviceID int64, method string, params any) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if deviceID != 3 || method != edgeproto.MethodActionRun {
		return nil, fmt.Errorf("unexpected call %d %s", deviceID, method)
	}
	f.calls = append(f.calls, params.(edgeproto.ActionRunParams))
	if f.err != nil {
		return nil, f.err
	}
	return json.Marshal(f.result)
}

func (f *fakeDevices) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// fakeIncidents has one incident, 9.
type fakeIncidents struct{}

func (fakeIncidents) Incident(_ context.Context, id int64) (incidents.Incident, error) {
	if id != 9 {
		return incidents.Incident{}, incidents.ErrNotFound
	}
	return incidents.Incident{ID: 9}, nil
}

type testEnv struct {
	t       *testing.T
	module  *Module
	devs    *fakeDevices
	handler http.Handler
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(),
		`TRUNCATE action_requests, jobs, audit_log, sessions, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	devs := &fakeDevices{result: edgeproto.ActionResult{Output: "$ find /var/log/app\n/var/log/app/old.log\n"}}
	module := New(testPool, jobs.New(testPool, log), devs, fakeIncidents{}, log)
	authService := auth.NewService(testPool)
	handler := httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, testPool.Ping, module)
	return &testEnv{t: t, module: module, devs: devs, handler: handler}
}

// login creates a user with the role and returns the headers of its requests.
func (e *testEnv) login(username, role string) map[string]string {
	e.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("pw-"+username), bcrypt.MinCost)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := testPool.Exec(context.Background(),
		`INSERT INTO users (username, display_name, password_hash, role) VALUES ($1, $2, $3, $4)`,
		username, "显示-"+username, string(hash), role); err != nil {
		e.t.Fatal(err)
	}
	rec := e.do("POST", "/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":%q}`, username, "pw-"+username),
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		e.t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body)
	}
	return map[string]string{"Cookie": rec.Header().Get("Set-Cookie"), "Content-Type": "application/json"}
}

func (e *testEnv) do(method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

// expect makes the request, checks the status and decodes the body into a map.
func (e *testEnv) expect(status int, method, path, body string, header map[string]string) map[string]any {
	e.t.Helper()
	rec := e.do(method, path, body, header)
	if rec.Code != status {
		e.t.Fatalf("%s %s: want %d, got %d %s", method, path, status, rec.Code, rec.Body)
	}
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatal(err)
		}
	}
	return out
}

const cleanupBody = `{"action":"files.cleanup","params":{"dir":"/var/log/app","older_than_days":"7"},"device_id":3,"reason":"磁盘快满了"}`

func (e *testEnv) request(id int64) Request {
	e.t.Helper()
	r, err := getRequest(context.Background(), testPool, id, false)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *testEnv) audit() []string {
	e.t.Helper()
	rows, err := testPool.Query(context.Background(), `SELECT actor || ' ' || action || ' ' || target FROM audit_log WHERE action LIKE 'action.%' ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestApproveAndRunOnce(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	viewer := e.login("vic", "viewer")

	e.expect(http.StatusForbidden, "POST", "/api/v1/actions/requests", cleanupBody, viewer)
	created := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	if created["status"] != "pending" || created["source"] != "manual" || created["requested_by"] != "alice" ||
		created["device_name"] != "edge-demo-01" || created["can_decide"] != false || created["can_cancel"] != true {
		t.Fatalf("created %v", created)
	}
	want := [][]string{{"find", "/var/log/app", "-xdev", "-type", "f", "-mtime", "+7", "-print", "-delete"}}
	if got := e.request(1).Commands; !reflect.DeepEqual(got, want) {
		t.Fatalf("commands %q", got)
	}

	todo := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=todo", "", carol)
	if todo["total"] != 1.0 || todo["todo_count"] != 1.0 || todo["items"].([]any)[0].(map[string]any)["can_decide"] != true {
		t.Fatalf("carol's todo %v", todo)
	}
	if mine := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=todo", "", alice); mine["total"] != 0.0 {
		t.Fatalf("alice's todo %v", mine)
	}

	refused := e.expect(http.StatusForbidden, "POST", "/api/v1/approvals/1/approve", `{}`, alice)
	if refused["code"] != "actions.self_approval" {
		t.Fatalf("self approval: %v", refused)
	}
	if got := e.expect(http.StatusBadRequest, "POST", "/api/v1/approvals/1/reject", `{"note":"  "}`, carol); got["code"] != "actions.note_required" {
		t.Fatalf("reject without note: %v", got)
	}
	approved := e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{"note":"同意"}`, carol)
	if approved["status"] != "approved" || approved["decided_by"] != "carol" || approved["decision_note"] != "同意" {
		t.Fatalf("approved %v", approved)
	}
	if got := e.expect(http.StatusConflict, "POST", "/api/v1/approvals/1/approve", `{}`, carol); got["code"] != "actions.not_pending" {
		t.Fatalf("second approval: %v", got)
	}
	var queued int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM jobs WHERE kind = 'action_execute'`).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("queued %d jobs (%v)", queued, err)
	}

	// The job runs twice, as a repeated job would: the Edge is called once.
	for range 2 {
		if err := e.module.execute(context.Background(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.devs.callCount(); n != 1 {
		t.Fatalf("edge called %d times", n)
	}
	if got := e.devs.calls[0]; got.Action != "files.cleanup" || got.Params["dir"] != "/var/log/app" {
		t.Fatalf("edge got %+v", got)
	}
	done := e.expect(http.StatusOK, "GET", "/api/v1/approvals/1", "", viewer)
	if done["status"] != "succeeded" || done["exit_code"] != 0.0 || !strings.Contains(done["output"].(string), "old.log") ||
		done["finished_at"] == nil || done["started_at"] == nil {
		t.Fatalf("after run %v", done)
	}
	wantAudit := []string{"alice action.request action_request:1", "carol action.approve action_request:1", "system action.succeed action_request:1"}
	if got := e.audit(); !reflect.DeepEqual(got, wantAudit) {
		t.Fatalf("audit %q", got)
	}
}

func TestRepeatOfDeadRunIsInterrupted(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
	// An earlier attempt claimed the request and died before writing the outcome.
	if _, err := testPool.Exec(context.Background(), `UPDATE action_requests SET status = 'running', started_at = now() WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := e.module.execute(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if n := e.devs.callCount(); n != 0 {
		t.Fatalf("edge called %d times", n)
	}
	if r := e.request(1); r.Status != StatusFailed || r.ErrorCode != "interrupted" || r.FinishedAt == nil {
		t.Fatalf("got %+v", r)
	}
	if got := e.audit(); got[len(got)-1] != "system action.fail action_request:1" {
		t.Fatalf("audit %q", got)
	}
}

func TestRunFailures(t *testing.T) {
	for _, tt := range []struct {
		name   string
		result edgeproto.ActionResult
		err    error
		code   string
	}{
		{name: "offline", err: devices.ErrNotConnected, code: "device_offline"},
		{name: "edge refuses", err: fmt.Errorf("unsupported method: action.run"), code: "edge_refused"},
		{name: "call times out", err: context.DeadlineExceeded, code: "timeout"},
		{name: "run times out", result: edgeproto.ActionResult{ExitCode: -1, TimedOut: true}, code: "timeout"},
		{name: "non-zero exit", result: edgeproto.ActionResult{ExitCode: 5, Output: "boom"}, code: "exit_nonzero"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			alice := e.login("alice", "operator")
			carol := e.login("carol", "operator")
			e.devs.result, e.devs.err = tt.result, tt.err
			e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
			e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
			if err := e.module.execute(context.Background(), 1); err != nil {
				t.Fatal(err)
			}
			r := e.request(1)
			if r.Status != StatusFailed || r.ErrorCode != tt.code || r.ErrorText == "" {
				t.Fatalf("got %+v", r)
			}
			if tt.code == "edge_refused" && r.ErrorText != tt.err.Error() {
				t.Fatalf("error text %q", r.ErrorText)
			}
			if got := e.audit(); got[len(got)-1] != "system action.fail action_request:1" {
				t.Fatalf("audit %q", got)
			}
		})
	}
}

func TestExpiry(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	if _, err := testPool.Exec(context.Background(), `UPDATE action_requests SET expires_at = now() - interval '1 minute' WHERE id IN (1, 2)`); err != nil {
		t.Fatal(err)
	}
	if got := e.expect(http.StatusConflict, "POST", "/api/v1/approvals/1/approve", `{}`, carol); got["code"] != "actions.expired" {
		t.Fatalf("approve expired: %v", got)
	}
	if err := e.module.expireDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{1: StatusExpired, 2: StatusExpired, 3: StatusPending} {
		if got := e.request(id).Status; got != want {
			t.Errorf("request %d: %s, want %s", id, got, want)
		}
	}
	got := e.audit()
	if !reflect.DeepEqual(got[3:], []string{"system action.expire action_request:1", "system action.expire action_request:2"}) {
		t.Fatalf("audit %q", got)
	}
}

func TestRejectAndCancel(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	admin := e.login("root", "admin")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	rejected := e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/reject", `{"note":"先看日志"}`, carol)
	if rejected["status"] != "rejected" || rejected["decision_note"] != "先看日志" {
		t.Fatalf("rejected %v", rejected)
	}
	if got := e.expect(http.StatusForbidden, "POST", "/api/v1/approvals/2/cancel", ``, carol); got["code"] != "actions.cannot_cancel" {
		t.Fatalf("cancel by another operator: %v", got)
	}
	if got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/cancel", ``, admin); got["status"] != "cancelled" {
		t.Fatalf("cancel by admin: %v", got)
	}
	if got := e.audit(); got[2] != "carol action.reject action_request:1" || got[3] != "root action.cancel action_request:2" {
		t.Fatalf("audit %q", got)
	}
}

func TestProposalValidation(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	for _, tt := range []struct{ body, code, param string }{
		{`{"action":"shell.exec","params":{},"device_id":3,"reason":"x"}`, "actions.unknown_action", ""},
		{`{"action":"files.cleanup","params":{"dir":"/var/log/../../etc","older_than_days":"7"},"device_id":3,"reason":"x"}`, "actions.invalid_params", "dir"},
		{`{"action":"service.restart","params":{"unit":"a;b"},"device_id":3,"reason":"x"}`, "actions.invalid_params", "unit"},
		{`{"action":"diag.collect","params":{},"device_id":4,"reason":"x"}`, "actions.device_not_found", ""},
		{`{"action":"diag.collect","params":{},"device_id":3,"reason":"  "}`, "actions.reason_required", ""},
		{`{"action":"diag.collect","params":{},"device_id":3,"reason":"x","incident_id":8}`, "actions.incident_not_found", ""},
	} {
		got := e.expect(http.StatusBadRequest, "POST", "/api/v1/actions/requests", tt.body, alice)
		if got["code"] != tt.code || (tt.param != "" && got["params"].(map[string]any)["param"] != tt.param) {
			t.Errorf("%s: %v", tt.body, got)
		}
	}
	linked := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests",
		`{"action":"diag.collect","params":{},"device_id":3,"reason":"x","incident_id":9}`, alice)
	if linked["source"] != "incident" || linked["incident_id"] != 9.0 {
		t.Fatalf("linked %v", linked)
	}
	ai, err := e.module.ProposeFromAI(context.Background(), Proposal{Action: "diag.collect", DeviceID: 3, Reason: "AI 建议采集"})
	if err != nil || ai.Source != "ai" || ai.RequestedBy != "ai" || ai.Status != StatusPending {
		t.Fatalf("ai proposal %+v %v", ai, err)
	}
	preview := e.expect(http.StatusOK, "POST", "/api/v1/actions/preview", `{"action":"service.restart","params":{"unit":"nginx"}}`, alice)
	if fmt.Sprint(preview["commands"]) != "[[systemctl restart -- nginx.service] [systemctl is-active -- nginx.service]]" {
		t.Fatalf("preview %v", preview)
	}
	catalog := e.expect(http.StatusOK, "GET", "/api/v1/actions/catalog", "", alice)
	if first := catalog["items"].([]any)[0].(map[string]any); first["id"] != "service.restart" || first["timeout_seconds"] != 45.0 {
		t.Fatalf("catalog %v", catalog)
	}
}

func TestDisablingTheRequesterWithdrawsOnlyWhatIsStillPending(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice) // 1: approved before alice goes
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice) // 2: still pending
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, carol) // 3: someone else's
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)

	err := pgx.BeginFunc(context.Background(), testPool, func(tx pgx.Tx) error {
		return WithdrawRequestsOf(context.Background(), tx, "root", "alice")
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.request(1); got.Status != StatusApproved {
		t.Fatalf("approved request: %+v", got)
	}
	if got := e.request(2); got.Status != StatusCancelled || got.DecidedBy != "root" || got.ErrorCode != "requester_disabled" {
		t.Fatalf("pending request of the disabled account: %+v", got)
	}
	if got := e.request(3); got.Status != StatusPending {
		t.Fatalf("another person's request: %+v", got)
	}
	audit := e.audit()
	if last := audit[len(audit)-1]; last != "root action.cancel action_request:2" {
		t.Fatalf("audit %q", audit)
	}
}
