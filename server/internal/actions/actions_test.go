package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/testdb"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	db := testdb.New("actions")
	defer db.Close()
	testPool = db.Open()
	m.Run()
}

// fakeDevices has one device, 3, which reports scope (nil when unreported), and answers every call with result or err.
type fakeDevices struct {
	mu     sync.Mutex
	calls  []edgeproto.ActionRunParams
	result edgeproto.ActionResult
	err    error
	scope  *actioncatalog.Scope
}

func (f *fakeDevices) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{{ID: 3, Name: "edge-demo-01", Status: "online", Facts: edgeproto.HostFacts{Scope: f.scope}}}, nil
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
type fakeIncidents struct{ onHost []incidents.Incident }

func (fakeIncidents) Incident(_ context.Context, id int64) (incidents.Incident, error) {
	if id != 9 {
		return incidents.Incident{}, incidents.ErrNotFound
	}
	return incidents.Incident{ID: 9}, nil
}

func (f fakeIncidents) OnHost(context.Context, string, time.Time) ([]incidents.Incident, error) {
	return f.onHost, nil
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
	return e.signIn(username, "pw-"+username)
}

// signIn returns the headers of requests made as an existing user.
func (e *testEnv) signIn(username, password string) map[string]string {
	e.t.Helper()
	rec := e.do("POST", "/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":%q}`, username, password),
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		e.t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body)
	}
	return map[string]string{"Cookie": rec.Header().Get("Set-Cookie"), "Content-Type": "application/json"}
}

func TestManagedApprovalRoleAndRequester(t *testing.T) {
	m := &Module{}
	requesterID := int64(1)
	request := Request{Source: SourceManaged, RequestedBy: "alice", RequestedByID: &requesterID}
	operator := auth.User{ID: 2, Username: "bob", Role: "operator"}
	admin := auth.User{ID: 3, Username: "carol", Role: "admin"}
	renamed := auth.User{ID: requesterID, Username: "new-alice", Role: "admin"}
	if m.MayDecide(request, operator) || !m.MayDecide(request, admin) || m.MayDecide(request, renamed) {
		t.Fatal("managed approvals require a different administrator")
	}
	m.AllowSelfApproval(true)
	if m.MayDecide(request, operator) || !m.MayDecide(request, renamed) {
		t.Fatal("allowing self-approval must not grant operators the managed approval role")
	}
}

func TestApprovalListFiltersManagedDeliveries(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	alice := e.login("approval-alice", "operator")
	bob := e.login("approval-bob", "operator")
	admin := e.login("approval-admin", "admin")
	action := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", `{"action":"diag.collect","device_id":3,"reason":"check"}`, alice)
	var deviceID, managedID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO devices (name) VALUES ('managed-approval-list') RETURNING id`).Scan(&deviceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), `DELETE FROM devices WHERE id = $1`, deviceID); err != nil {
			t.Error(err)
		}
	})
	if err := testPool.QueryRow(ctx, `WITH target AS (
		INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
		VALUES ('prometheus_rules', $1, 'approval-alice', 'approval-alice') RETURNING id)
		INSERT INTO managed_deliveries (target_id, sha256, size, status, "trigger", requested_by)
		SELECT id, 'digest', 10, 'pending', 'change', 'approval-alice' FROM target RETURNING approval_id`, deviceID).Scan(&managedID); err != nil {
		t.Fatal(err)
	}
	if action["id"] == float64(managedID) {
		t.Fatalf("action and managed delivery share approval ID %d", managedID)
	}
	for kind, id := range map[string]any{"action": action["id"], "managed": float64(managedID)} {
		list := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=todo&type="+kind, "", admin)
		items := list["items"].([]any)
		if list["total"] != 1.0 || list["todo_count"] != 1.0 || len(items) != 1 || items[0].(map[string]any)["id"] != id {
			t.Fatalf("filter %s: %+v", kind, list)
		}
	}
	if list := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=todo", "", bob); list["total"] != 1.0 || list["todo_count"] != 1.0 {
		t.Fatalf("operator's pending approvals include managed work: %+v", list)
	}
	path := fmt.Sprintf("/api/v1/approvals/%d", managedID)
	for canDecide, headers := range map[bool]map[string]string{true: admin, false: bob} {
		detail := e.expect(http.StatusOK, "GET", path, "", headers)
		if detail["source"] != SourceManaged || detail["can_decide"] != canDecide || detail["can_cancel"] != false || detail["expires_at"] != nil {
			t.Fatalf("managed approval detail: %+v", detail)
		}
	}
	for _, suffix := range []string{"approve", "reject"} {
		got := e.expect(http.StatusForbidden, "POST", path+"/"+suffix, `{"note":"test"}`, bob)
		if got["code"] != "actions.forbidden" {
			t.Fatalf("operator managed decision %s: %+v", suffix, got)
		}
	}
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

func (e *testEnv) userID(username string) int64 {
	e.t.Helper()
	var id int64
	if err := testPool.QueryRow(context.Background(), `SELECT id FROM users WHERE username = $1`, username).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// auditDetailOf returns the detail of the last audit row with the action.
func (e *testEnv) auditDetailOf(action string) map[string]any {
	e.t.Helper()
	var detail map[string]any
	if err := testPool.QueryRow(context.Background(),
		`SELECT detail FROM audit_log WHERE action = $1 ORDER BY id DESC LIMIT 1`, action).Scan(&detail); err != nil {
		e.t.Fatal(err)
	}
	return detail
}

var cleanupSteps = []actioncatalog.Step{{Builtin: actioncatalog.BuiltinCleanup, Args: map[string]string{
	"dir": "/var/log/app", "older_than_days": "7",
	"recursive": "true", "follow_links": "false", "cross_filesystems": "false", "removes": "files",
}}}

func TestApproveAndRunOnce(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	viewer := e.login("vic", "viewer")

	e.expect(http.StatusForbidden, "POST", "/api/v1/actions/requests", cleanupBody, viewer)
	created := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	if created["status"] != "pending" || created["source"] != "manual" || created["requested_by"] != "alice" ||
		created["device_name"] != "edge-demo-01" || created["can_decide"] != false || created["can_cancel"] != true ||
		created["origin_kind"] != "" || created["execute_by"] != nil {
		t.Fatalf("created %v", created)
	}
	if got := e.request(1).Steps; !reflect.DeepEqual(got, cleanupSteps) {
		t.Fatalf("steps %+v", got)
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
	if approved["status"] != "approved" || approved["decided_by"] != "carol" || approved["decision_note"] != "同意" || approved["execute_by"] == nil {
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
	if got := e.devs.calls[0]; got.Action != "files.cleanup" || got.Params["dir"] != "/var/log/app" || !reflect.DeepEqual(got.Steps, cleanupSteps) {
		t.Fatalf("edge got %+v", got)
	}
	done := e.expect(http.StatusOK, "GET", "/api/v1/approvals/1", "", carol)
	if done["status"] != "succeeded" || done["exit_code"] != 0.0 || !strings.Contains(done["output"].(string), "old.log") ||
		done["output_hidden"] != false || done["finished_at"] == nil || done["started_at"] == nil {
		t.Fatalf("after run %v", done)
	}
	// A viewer sees the outcome but not what the commands printed.
	if hidden := e.expect(http.StatusOK, "GET", "/api/v1/approvals/1", "", viewer); hidden["status"] != "succeeded" ||
		hidden["output"] != "" || hidden["output_hidden"] != true {
		t.Fatalf("viewer's view %v", hidden)
	}
	wantAudit := []string{"alice action.request action_request:1", "carol action.approve action_request:1",
		"system action.dispatch action_request:1", "system action.result action_request:1"}
	if got := e.audit(); !reflect.DeepEqual(got, wantAudit) {
		t.Fatalf("audit %q", got)
	}
	params := map[string]any{"dir": "/var/log/app", "older_than_days": "7"}
	if got := e.auditDetailOf("action.approve"); got["device"] != "edge-demo-01" || got["device_id"] != 3.0 ||
		got["action"] != "files.cleanup" || !reflect.DeepEqual(got["params"], params) || got["requested_by"] != "alice" {
		t.Fatalf("approve detail %v", got)
	}
	if got := e.auditDetailOf("action.result"); got["device_id"] != 3.0 || !reflect.DeepEqual(got["params"], params) ||
		got["status"] != "succeeded" || got["exit_code"] != 0.0 || got["requested_by"] != "alice" || got["approved_by"] != "carol" {
		t.Fatalf("result detail %v", got)
	}
}

func TestRunOutcomes(t *testing.T) {
	for _, tt := range []struct {
		name    string
		result  edgeproto.ActionResult
		err     error
		running bool // an earlier attempt claimed the request and died
		status  string
		code    string
		text    string
	}{
		{name: "offline", err: devices.ErrNotConnected, status: StatusFailed, code: "device_offline"},
		{name: "edge refuses", err: &devices.EdgeError{Message: "unit_not_allowed"}, status: StatusFailed, code: "edge_refused", text: "unit_not_allowed"},
		{name: "edge outdated", err: fmt.Errorf("%w: unsupported method: action.run", devices.ErrEdgeOutdated), status: StatusFailed, code: "edge_outdated", text: "Edge 版本过旧，不支持这个动作"},
		{name: "run times out", result: edgeproto.ActionResult{ExitCode: -1, TimedOut: true}, status: StatusFailed, code: "timeout"},
		{name: "non-zero exit", result: edgeproto.ActionResult{ExitCode: 5, Output: "boom"}, status: StatusFailed, code: "exit_nonzero"},
		{name: "not authorized", result: edgeproto.ActionResult{ExitCode: 1, Reason: edgeproto.ActionReasonUnitNotAuthorized}, status: StatusFailed, code: "unit_not_authorized"},
		// The request may have reached the Edge: these must not read as failed.
		{name: "tunnel closes before the answer", err: devices.ErrDisconnected, status: StatusUnknown, code: "no_answer"},
		{name: "call times out", err: context.DeadlineExceeded, status: StatusUnknown, code: "no_answer"},
		{name: "repeat of a dead run", running: true, status: StatusUnknown, code: "interrupted"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			alice := e.login("alice", "operator")
			carol := e.login("carol", "operator")
			e.devs.result, e.devs.err = tt.result, tt.err
			e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
			e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
			if tt.running {
				if _, err := testPool.Exec(context.Background(), `UPDATE action_requests SET status = 'running', started_at = now() WHERE id = 1`); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.module.execute(context.Background(), 1); err != nil {
				t.Fatal(err)
			}
			if n, want := e.devs.callCount(), map[bool]int{false: 1, true: 0}[tt.running]; n != want {
				t.Fatalf("edge called %d times", n)
			}
			r := e.request(1)
			if r.Status != tt.status || r.ErrorCode != tt.code || r.ErrorText != tt.text || r.FinishedAt == nil {
				t.Fatalf("got %+v", r)
			}
			if got := e.audit(); got[len(got)-1] != "system action.result action_request:1" {
				t.Fatalf("audit %q", got)
			}
		})
	}
}

func TestApprovalPastItsWindowDoesNotRun(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
	// The queue was down for longer than the window.
	if _, err := testPool.Exec(context.Background(), `UPDATE action_requests SET execute_by = now() - interval '1 second' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := e.module.execute(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if n := e.devs.callCount(); n != 0 {
		t.Fatalf("edge called %d times", n)
	}
	if r := e.request(1); r.Status != StatusExpired || r.ErrorCode != "execute_deadline" || r.StartedAt != nil || r.FinishedAt == nil {
		t.Fatalf("got %+v", r)
	}
	if got := e.audit(); got[len(got)-1] != "system action.expire action_request:1" {
		t.Fatalf("audit %q", got)
	}
}

func TestWithdrawingAnApprovedRequest(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/approve", `{}`, carol)

	// Withdrawn by the approver before the worker gets to it: the Edge is never called.
	approved := e.request(1)
	if approved.FinishedAt != nil || approved.DecidedAt == nil {
		t.Fatalf("approval closed the request: %+v", approved)
	}
	if got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/cancel", ``, carol); got["status"] != "cancelled" || got["can_cancel"] != false || got["finished_at"] == nil {
		t.Fatalf("cancel approved: %v", got)
	}
	if r := e.request(1); r.DecidedAt == nil || !r.DecidedAt.Equal(*approved.DecidedAt) || r.FinishedAt == nil || r.FinishedAt.Before(*r.DecidedAt) {
		t.Fatalf("lost original decision or withdrawal: %+v", r)
	}
	if err := e.module.execute(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	if n := e.devs.callCount(); n != 0 || e.request(1).Status != StatusCancelled {
		t.Fatalf("edge called %d times, request %+v", n, e.request(1))
	}
	// Once the worker has claimed it, it is too late.
	if err := e.module.execute(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if got := e.expect(http.StatusConflict, "POST", "/api/v1/approvals/2/cancel", ``, alice); got["code"] != "actions.not_pending" {
		t.Fatalf("cancel after the run: %v", got)
	}
	if n := e.devs.callCount(); n != 1 || e.request(2).Status != StatusSucceeded {
		t.Fatalf("edge called %d times, request %+v", n, e.request(2))
	}
	if got := e.auditDetailOf("action.cancel"); got["previous_status"] != "approved" || got["requested_by"] != "alice" {
		t.Fatalf("cancel detail %v", got)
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
		if got := e.request(id); got.Status != want || (got.FinishedAt != nil) != (want == StatusExpired) {
			t.Errorf("request %d: %s, finished %v, want %s", id, got.Status, got.FinishedAt, want)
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
	if rejected["status"] != "rejected" || rejected["decision_note"] != "先看日志" ||
		rejected["finished_at"] == nil || rejected["finished_at"] != rejected["decided_at"] {
		t.Fatalf("rejected %v", rejected)
	}
	if got := e.expect(http.StatusForbidden, "POST", "/api/v1/approvals/2/cancel", ``, carol); got["code"] != "actions.cannot_cancel" {
		t.Fatalf("cancel by another operator: %v", got)
	}
	if got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/cancel", ``, admin); got["status"] != "cancelled" || got["finished_at"] == nil {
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
	// A device that reports what its owner allows refuses up front; one that reports nothing is left to the Edge.
	e.devs.scope = &actioncatalog.Scope{Actions: true, CleanDirs: []string{"/tmp/app-cache"}}
	if got := e.expect(http.StatusBadRequest, "POST", "/api/v1/actions/requests", cleanupBody, alice); got["code"] != "actions.not_allowed_on_device" ||
		got["params"].(map[string]any)["reason"] != "dir_not_allowed" {
		t.Fatalf("outside the scope: %v", got)
	}
	e.devs.scope = nil
	linked := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests",
		`{"action":"diag.collect","params":{},"device_id":3,"reason":"x","incident_id":9}`, alice)
	if linked["source"] != "incident" || linked["incident_id"] != 9.0 {
		t.Fatalf("linked %v", linked)
	}
	preview := e.expect(http.StatusOK, "POST", "/api/v1/actions/preview", `{"action":"service.restart","params":{"unit":"nginx"}}`, alice)
	if steps := preview["steps"].([]any); len(steps) != 2 || fmt.Sprint(steps[0].(map[string]any)["exec"]) != "[systemctl restart -- nginx.service]" ||
		steps[1].(map[string]any)["builtin"] != actioncatalog.BuiltinWaitActive {
		t.Fatalf("preview %v", preview)
	}
	catalog := e.expect(http.StatusOK, "GET", "/api/v1/actions/catalog", "", alice)
	if first := catalog["items"].([]any)[0].(map[string]any); first["id"] != "service.restart" || first["timeout_seconds"] != 45.0 {
		t.Fatalf("catalog %v", catalog)
	}
}

func TestAIProposals(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	carol := e.login("carol", "operator")
	aliceID := e.userID("alice")
	ctx := context.Background()
	diag := Proposal{Action: "diag.collect", DeviceID: 3, Reason: "AI 建议采集"}

	// For a person, known by id; the name on the request is not what decides.
	first, existing, err := e.module.ProposeFromAI(ctx, diag, Origin{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice-old-name", OnBehalfOfID: aliceID})
	if err != nil || existing || first.Source != "ai" || first.RequestedBy != "alice-old-name" || first.RequestedByName != "" ||
		first.OriginKind != OriginConversation || first.OriginID == nil || *first.OriginID != 41 || first.Status != StatusPending {
		t.Fatalf("first %+v %v %v", first, existing, err)
	}
	// The same proposal again from the same conversation gives back the one still waiting.
	again, existing, err := e.module.ProposeFromAI(ctx, diag, Origin{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice-old-name", OnBehalfOfID: aliceID})
	if err != nil || !existing || again.ID != first.ID {
		t.Fatalf("again %+v %v %v", again, existing, err)
	}
	// From anywhere else it is a request of its own, which tells that place what became of it.
	elsewhere, existing, err := e.module.ProposeFromAI(ctx, diag, Origin{Kind: OriginInvestigation, ID: 7})
	if err != nil || existing || elsewhere.ID == first.ID || elsewhere.OriginKind != OriginInvestigation {
		t.Fatalf("elsewhere %+v %v %v", elsewhere, existing, err)
	}
	// Different parameters are a different request; nobody behind it makes the requester "ai".
	other, existing, err := e.module.ProposeFromAI(ctx, Proposal{Action: "files.cleanup", DeviceID: 3, Reason: "磁盘",
		Params: map[string]string{"dir": "/var/log/app", "older_than_days": "7"}}, Origin{Kind: OriginInvestigation, ID: 7})
	if err != nil || existing || other.ID == first.ID || other.RequestedBy != "ai" || other.RequestedByID != nil {
		t.Fatalf("other %+v %v %v", other, existing, err)
	}
	if _, _, err := e.module.ProposeFromAI(ctx, diag, Origin{Kind: "chat"}); err == nil {
		t.Fatal("unknown origin accepted")
	}
	if got := e.audit(); len(got) != 3 {
		t.Fatalf("audit %q", got)
	}
	if got := e.auditDetailOf("action.request"); got["origin_kind"] != OriginInvestigation || got["origin_id"] != 7.0 || got["source"] != "ai" {
		t.Fatalf("request detail %v", got)
	}

	// alice may not approve what the AI filed for her, although the name on it is not hers.
	if _, err := testPool.Exec(ctx, `UPDATE users SET username = 'alice-new' WHERE id = $1`, aliceID); err != nil {
		t.Fatal(err)
	}
	aliceNew := e.signIn("alice-new", "pw-alice")
	if got := e.expect(http.StatusForbidden, "POST", "/api/v1/approvals/1/approve", `{}`, aliceNew); got["code"] != "actions.self_approval" {
		t.Fatalf("self approval by id: %v", got)
	}
	shown := e.expect(http.StatusOK, "GET", "/api/v1/approvals/1", "", carol)
	if shown["origin_kind"] != "conversation" || shown["origin_id"] != 41.0 || shown["requested_by_name"] != "" || shown["can_decide"] != true {
		t.Fatalf("shown %v", shown)
	}

	// Legacy manual reports only had a username. Bind the live ID on the request.
	var reportID int64
	if err := testPool.QueryRow(ctx, `WITH i AS (INSERT INTO incidents (group_key,title,severity,status,started_at,last_seen_at)
		VALUES ('manual-' || nextval('incidents_id_seq'), 'manual', 'P2', 'firing', now(), now()) RETURNING id)
		INSERT INTO investigation_reports (incident_id, trigger, requested_by, status)
		SELECT id, 'manual', 'carol', 'investigating' FROM i RETURNING id`).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	started, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "service.restart", DeviceID: 3, Reason: "调查建议",
		Params: map[string]string{"unit": "nginx"}}, Origin{Kind: OriginInvestigation, ID: reportID, OnBehalfOf: "carol"})
	if err != nil || started.RequestedBy != "carol" || started.RequestedByID == nil || *started.RequestedByID != e.userID("carol") {
		t.Fatalf("started %+v %v", started, err)
	}
	if got := e.expect(http.StatusForbidden, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", started.ID), `{}`, carol); got["code"] != "actions.self_approval" {
		t.Fatalf("self approval by name: %v", got)
	}

	// Simulate the previous schema: a named manual investigation without a
	// requester ID, an already restricted owner and an unrelated system request.
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET requested_by_id=NULL WHERE id=$1`, started.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE users SET role='viewer', delegation_epoch=-1 WHERE username='carol'`); err != nil {
		t.Fatal(err)
	}
	service := auth.NewService(testPool)
	service.OnDelegationRevoked(WithdrawRequestsOf(nil))
	for range 2 {
		if err := service.ReconcileDelegations(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.request(started.ID).Status != StatusCancelled || e.request(elsewhere.ID).Status != StatusPending {
		t.Fatal("manual investigation remained live or a system proposal was withdrawn")
	}
	if _, err := testPool.Exec(ctx, `UPDATE users SET role='operator' WHERE username='carol'`); err != nil {
		t.Fatal(err)
	}
	manual := Origin{Kind: OriginInvestigation, ID: reportID, OnBehalfOf: "carol"}
	if _, _, err := e.module.ProposeFromAI(ctx, diag, manual); !errors.Is(err, errForbidden) {
		t.Fatalf("manual report reused a revoked grant: %v", err)
	}
	if _, _, err := e.module.ProposeMCPCall(ctx, MCPProposal{Call: MCPCall{ServerID: 1, Tool: "write"},
		RawArguments: json.RawMessage(`{}`)}, manual); !errors.Is(err, errForbidden) {
		t.Fatalf("manual report reused the grant for an external action: %v", err)
	}
}

func TestRevocationWithdrawsUnclaimedRequestsAndPreservesDecisions(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.login("root", "admin")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice) // 1: approved before alice goes
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice) // 2: still pending
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, carol) // 3: someone else's
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, carol) // 4: approved by alice
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice) // 5: already dispatched
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/4/approve", `{}`, alice)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/5/approve", `{}`, carol)
	if _, _, claimed, _, _, err := e.module.claim(ctx, 5); err != nil || !claimed {
		t.Fatalf("claim: %v, %v", claimed, err)
	}
	service := auth.NewService(testPool)
	service.OnDelegationRevoked(WithdrawRequestsOf(nil))
	root := auth.User{ID: e.userID("root"), Username: "root", Role: "admin"}
	for _, disabled := range []bool{true, false} {
		if _, err := service.UpdateUser(ctx, root, e.userID("alice"), auth.UserChange{Disabled: &disabled}); err != nil {
			t.Fatal(err)
		}
	}
	for id, approver := range map[int64]string{1: "carol", 4: "alice"} {
		if err := e.module.execute(ctx, id); err != nil {
			t.Fatal(err)
		}
		if got := e.request(id); got.Status != StatusCancelled || got.DecidedBy != approver || got.ExecuteBy == nil || got.FinishedAt == nil {
			t.Fatalf("cancelled approval %d: %+v", id, got)
		}
	}
	if e.devs.callCount() != 0 || e.request(5).Status != StatusRunning {
		t.Fatal("revoked work dispatched or an in-flight request was rewritten")
	}
	var audits int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor = 'root'
		AND action = 'action.cancel' AND detail->>'revoked_user' = 'alice'
		AND detail->>'previous_status' = 'approved' AND detail->>'approved_by' IN ('alice', 'carol')`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 2 {
		t.Fatalf("approved cancellations audited %d times", audits)
	}
	if got := e.request(2); got.Status != StatusCancelled || got.DecidedBy != "root" || got.ErrorCode != "requester_disabled" {
		t.Fatalf("pending request of the disabled account: %+v", got)
	}
	if got := e.request(3); got.Status != StatusPending {
		t.Fatalf("another person's request: %+v", got)
	}
}

func TestWorkflowFilingRechecksGrantAfterPreflight(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.login("alice", "operator")
	e.login("root", "admin")
	service := auth.NewService(testPool)
	root := auth.User{ID: e.userID("root"), Username: "root", Role: "admin"}
	origin := Origin{Kind: OriginWorkflow, ID: 7, StepID: "write", OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}
	if err := origin.CheckWorkflowDelegate(ctx, testPool); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"viewer", "operator"} {
		if _, err := service.UpdateUser(ctx, root, origin.OnBehalfOfID, auth.UserChange{Role: &role}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.module.ProposeFromWorkflow(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "check"}, origin); !errors.Is(err, ErrWorkflowDelegate) {
		t.Fatalf("ordinary action: %v", err)
	}
	if _, _, err := e.module.ProposeMCPCall(ctx, MCPProposal{Call: MCPCall{ServerID: 1, Tool: "write"},
		RawArguments: json.RawMessage(`{}`)}, origin); !errors.Is(err, ErrWorkflowDelegate) {
		t.Fatalf("external action: %v", err)
	}
	origin.Kind = OriginConversation
	if _, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "late turn"}, origin); !errors.Is(err, errForbidden) {
		t.Fatalf("late conversation proposal: %v", err)
	}
	if _, _, err := e.module.ProposeMCPCall(ctx, MCPProposal{Call: MCPCall{ServerID: 1, Tool: "write"},
		RawArguments: json.RawMessage(`{}`)}, origin); !errors.Is(err, errForbidden) {
		t.Fatalf("late conversation external action: %v", err)
	}
	if reqs, err := e.module.Pending(ctx); err != nil || len(reqs) != 0 {
		t.Fatalf("unexpected requests: %+v %v", reqs, err)
	}
}

func TestOneActionAtATimePerDevice(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/approve", `{}`, carol)
	// Request 1 is on the device right now.
	if _, err := testPool.Exec(context.Background(), `UPDATE action_requests SET status = 'running', started_at = now() WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	// Request 2 waits: it is left approved for a later attempt and nothing is sent.
	if err := e.module.execute(context.Background(), 2); !errors.Is(err, errDeviceBusy) {
		t.Fatalf("while the device is busy: %v", err)
	}
	if n := e.devs.callCount(); n != 0 || e.request(2).Status != StatusApproved {
		t.Fatalf("edge called %d times, request %+v", n, e.request(2))
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE action_requests SET status = 'succeeded' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := e.module.execute(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if n := e.devs.callCount(); n != 1 || e.request(2).Status != StatusSucceeded {
		t.Fatalf("once the device is free: edge called %d times, request %+v", n, e.request(2))
	}
}

// terminalRequest files a terminal request as username (an existing operator).
func (e *testEnv) terminalRequest(username string) Request {
	e.t.Helper()
	req, err := e.module.RequestTerminal(context.Background(),
		auth.User{ID: e.userID(username), Username: username, DisplayName: "显示-" + username, Role: "operator"},
		TerminalProposal{DeviceID: 3, DeviceName: "edge-demo-01", Minutes: 30, Reason: "排查磁盘", Download: true})
	if err != nil {
		e.t.Fatal(err)
	}
	return req
}

// windows records what the terminal hook was called with.
type windows struct {
	mu    sync.Mutex
	calls []Request
	terms []TerminalTerms
	fail  error
}

func (w *windows) hook(_ context.Context, _ pgx.Tx, req Request, terms TerminalTerms) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fail != nil {
		return w.fail
	}
	w.calls, w.terms = append(w.calls, req), append(w.terms, terms)
	return nil
}

func TestApprovingATerminalStartsItsWindow(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	var hooked windows
	e.module.OnTerminalApproved(hooked.hook)
	ctx := context.Background()
	aliceUser := auth.User{ID: e.userID("alice"), Username: "alice", Role: "operator"}

	if _, err := e.module.RequestTerminal(ctx, aliceUser, TerminalProposal{DeviceID: 3, Minutes: 45, Reason: "x"}); err == nil {
		t.Fatal("a length that is not offered was accepted")
	}
	req := e.terminalRequest("alice")
	if req.Action != ActionTerminal || req.Status != StatusPending || TerminalMinutes(req) != 30 || req.Params["download"] != "true" ||
		req.Params["upload"] != "" || len(req.Steps) != 0 || req.Record != nil {
		t.Fatalf("request %+v", req)
	}
	// The same gate as any request: the requester cannot approve. Recording is no choice at all.
	e.expect(http.StatusForbidden, "POST", "/api/v1/approvals/1/approve", `{}`, alice)
	e.expect(http.StatusBadRequest, "POST", "/api/v1/approvals/1/approve", `{"record":false}`, carol)
	// The approver may only take away: a longer window, a direction or root not asked for are refused.
	for _, body := range []string{`{"minutes":60}`, `{"minutes":45}`} {
		got := e.expect(http.StatusBadRequest, "POST", "/api/v1/approvals/1/approve", body, carol)
		params, _ := got["params"].(map[string]any)
		if got["code"] != "actions.minutes_invalid" || params["param"] != "minutes" || params["choices"] != "15/30" {
			t.Fatalf("%s: %v", body, got)
		}
	}
	for _, body := range []string{`{"upload":true}`, `{"root":true}`} {
		if got := e.expect(http.StatusBadRequest, "POST", "/api/v1/approvals/1/approve", body, carol); got["code"] != "actions.invalid_params" {
			t.Fatalf("%s: %v", body, got)
		}
	}
	// A failing hook fails the approval.
	hooked.fail = errors.New("no window")
	if rec := e.do("POST", "/api/v1/approvals/1/approve", `{}`, carol); rec.Code != http.StatusInternalServerError || e.request(1).Status != StatusPending {
		t.Fatalf("approval despite the hook: %d %+v", rec.Code, e.request(1))
	}
	hooked.fail = nil
	// Shorter, and without the download asked for.
	got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{"minutes":15,"download":false,"max_transfers":5}`, carol)
	if got["record"] != true || got["status"] != "approved" || got["granted_download"] != false || got["granted_upload"] != false || got["granted_root"] != false {
		t.Fatalf("approved %v", got)
	}
	approved := e.request(1)
	if length := approved.ExecuteBy.Sub(*approved.DecidedAt); length != 15*time.Minute {
		t.Fatalf("window of %v", length)
	}
	// No file transfer left, so no cap on it either.
	if len(hooked.calls) != 1 || hooked.calls[0].ID != 1 || !hooked.terms[0].Record || hooked.terms[0].Minutes != 15 || hooked.terms[0].Download ||
		hooked.terms[0].MaxTransfers != nil || hooked.calls[0].DecidedBy != "carol" {
		t.Fatalf("hook %+v %+v", hooked.calls, hooked.terms)
	}
	if detail := e.auditDetailOf("action.approve"); detail["minutes"] != float64(15) || detail["download"] != false || detail["root"] != false || detail["max_transfers"] != nil {
		t.Fatalf("approve audit %v", detail)
	}
	var queued int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'action_execute'`).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("queued %d jobs (%v)", queued, err)
	}
	if got := e.expect(http.StatusOK, "GET", "/api/v1/approvals/1", "", alice); got["can_open"] != true || got["can_cancel"] != false {
		t.Fatalf("requester's view %v", got)
	}
	if got := e.expect(http.StatusOK, "GET", "/api/v1/approvals/1", "", carol); got["can_open"] != false {
		t.Fatalf("approver's view %v", got)
	}
	// An open window is ended through the terminal module, not withdrawn here.
	e.expect(http.StatusConflict, "POST", "/api/v1/approvals/1/cancel", `{}`, alice)

	var refusal *Error
	if _, err := e.module.TerminalWindow(ctx, 1, auth.User{ID: e.userID("carol"), Username: "carol"}); !errors.As(err, &refusal) || refusal.Code != "terminal_not_requester" {
		t.Fatalf("approver uses the window: %v", err)
	}
	if _, err := e.module.TerminalWindow(ctx, 1, aliceUser); err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.TerminalWindow(ctx, 99, aliceUser); !errors.As(err, &refusal) || refusal.Code != "not_found" {
		t.Fatalf("unknown request: %v", err)
	}
	// Without choices the window is what was asked for, recorded.
	e.terminalRequest("alice")
	if got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/approve", `{}`, carol); got["record"] != true || got["granted_download"] != true ||
		!hooked.terms[1].Record || hooked.terms[1].Minutes != 30 || !hooked.terms[1].Download {
		t.Fatalf("as asked %v %+v", got, hooked.terms)
	}
	if n := e.devs.callCount(); n != 0 {
		t.Fatalf("the Edge was asked to run %d actions", n)
	}
}

func TestTerminalWindowEnds(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	carol := e.login("carol", "operator")
	var hooked windows
	e.module.OnTerminalApproved(hooked.hook)
	ctx := context.Background()
	aliceUser := auth.User{ID: e.userID("alice"), Username: "alice", Role: "operator"}
	for range 2 {
		e.terminalRequest("alice")
	}
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/approve", `{}`, carol)

	// Ended early: closed with the reason, once.
	for range 2 {
		if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error { return EndTerminalWindow(ctx, tx, 1, "terminated", "root") }); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.request(1); got.Status != StatusCancelled || got.ErrorCode != "terminated" || got.FinishedAt == nil {
		t.Fatalf("ended %+v", got)
	}
	var refusal *Error
	if _, err := e.module.TerminalWindow(ctx, 1, aliceUser); !errors.As(err, &refusal) || refusal.Code != "window_not_active" {
		t.Fatalf("ended window used: %v", err)
	}
	// Its time up: the window was had in full.
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET execute_by = now() - interval '1 minute' WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.module.TerminalWindow(ctx, 2, aliceUser); !errors.As(err, &refusal) || refusal.Code != "window_not_active" {
		t.Fatalf("elapsed window used: %v", err)
	}
	if err := e.module.expireDue(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.request(2); got.Status != StatusSucceeded || got.ErrorCode != reasonWindowElapsed || got.FinishedAt == nil {
		t.Fatalf("after sweep %+v", got)
	}
	audit := e.audit()
	if audit[len(audit)-1] != "system action.result action_request:2" || audit[len(audit)-2] != "root action.cancel action_request:1" {
		t.Fatalf("audit %q", audit)
	}
	// Disabling the requester leaves the window to the terminal module.
	e.terminalRequest("alice")
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/3/approve", `{}`, carol)
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error { return WithdrawRequestsOf(nil)(ctx, tx, "root", "alice") }); err != nil {
		t.Fatal(err)
	}
	if got := e.request(3); got.Status != StatusApproved {
		t.Fatalf("withdrawn window %+v", got)
	}
}

func TestOpenTerminalDoesNotBlockOtherActions(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	var hooked windows
	e.module.OnTerminalApproved(hooked.hook)
	e.terminalRequest("alice")
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)

	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/approve", `{}`, carol)
	if err := e.module.execute(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if got := e.request(2); got.Status != StatusSucceeded {
		t.Fatalf("the cleanup was held back by the terminal: %+v", got)
	}
	if got := e.request(1); got.Status != StatusApproved {
		t.Fatalf("terminal %+v", got)
	}
}

func TestApproverLimitsTransfers(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	var hooked windows
	e.module.OnTerminalApproved(hooked.hook)
	e.terminalRequest("alice") // 1, asks for download

	// Only whole numbers 0..TerminalMaxTransfers; the request stays pending.
	for _, bad := range []string{`-1`, `10001`, `1.5`, `"3"`, `true`} {
		got := e.expect(http.StatusBadRequest, "POST", "/api/v1/approvals/1/approve", `{"max_transfers":`+bad+`}`, carol)
		if got["code"] != "actions.invalid_params" || got["params"].(map[string]any)["param"] != "max_transfers" {
			t.Fatalf("%s: %v", bad, got)
		}
	}
	// The requester cannot set it: they cannot approve at all.
	e.expect(http.StatusForbidden, "POST", "/api/v1/approvals/1/approve", `{"max_transfers":1}`, alice)
	if e.request(1).Status != StatusPending || len(hooked.calls) != 0 {
		t.Fatalf("decided anyway: %+v", e.request(1))
	}
	got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{"max_transfers":3}`, carol)
	if got["max_transfers"] != float64(3) || hooked.terms[0].MaxTransfers == nil || *hooked.terms[0].MaxTransfers != 3 {
		t.Fatalf("approved %v %+v", got, hooked.terms)
	}
	if detail := e.auditDetailOf("action.approve"); detail["max_transfers"] != float64(3) {
		t.Fatalf("approve audit %v", detail)
	}
	// 0 and null mean unlimited, and so does anything on a window without file transfer.
	e.terminalRequest("alice")
	if got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/2/approve", `{"max_transfers":0}`, carol); got["max_transfers"] != nil || hooked.terms[1].MaxTransfers != nil {
		t.Fatalf("zero %v", got)
	}
	if _, err := e.module.RequestTerminal(context.Background(), auth.User{ID: e.userID("alice"), Username: "alice", Role: "operator"},
		TerminalProposal{DeviceID: 3, Minutes: 30, Reason: "x"}); err != nil {
		t.Fatal(err)
	}
	if got := e.expect(http.StatusOK, "POST", "/api/v1/approvals/3/approve", `{"max_transfers":2}`, carol); got["max_transfers"] != nil {
		t.Fatalf("no transfers asked %v", got)
	}
	// The other way to decide (the IM bot) refuses terminals itself: they are decided at the console.
	e.terminalRequest("alice")
	var refusal *Error
	for _, approve := range []bool{true, false} {
		if _, err := e.module.Decide(context.Background(), 4, auth.User{ID: e.userID("carol"), Username: "carol", Role: "operator"}, approve, "no"); !errors.As(err, &refusal) || refusal.Code != "terminal_console_only" {
			t.Fatalf("IM decision: %v", err)
		}
	}
	if e.request(4).Status != StatusPending || len(hooked.calls) != 3 {
		t.Fatalf("decided from IM: %+v", e.request(4))
	}
}

// fakeMCPExecutor records the calls it is asked to make and answers each with outcome.
type fakeMCPExecutor struct {
	calls   []string // the raw arguments of each call
	outcome MCPOutcome
}

func (f *fakeMCPExecutor) ExecuteApproved(_ context.Context, _ MCPCall, raw json.RawMessage) MCPOutcome {
	f.calls = append(f.calls, string(raw))
	return f.outcome
}

func TestExternalWriteCallRunsOnceAfterSomeoneElseApproves(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	viewer := e.login("vic", "viewer")
	exec := &fakeMCPExecutor{outcome: MCPOutcome{Status: StatusSucceeded, Output: "已创建工单 TKT-1"}}
	e.module.UseMCP(exec)
	var told []Request
	e.module.OnResult(func(_ context.Context, r Request) { told = append(told, r) })

	p := MCPProposal{
		Call: MCPCall{ServerID: 4, Server: "工单系统", Tool: "create_ticket", Description: "建工单",
			Arguments: json.RawMessage(`{"api_token":"tok-shown","title":"磁盘告警"}`), DefinitionHash: "h", Connection: "conn-a"},
		RawArguments: json.RawMessage(`{"api_token":"tok-real","title":"磁盘告警"}`), Context: "帮我建个工单",
	}
	origin := Origin{Kind: OriginConversation, ID: 12, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}
	req, existing, err := e.module.ProposeMCPCall(context.Background(), p, origin)
	if err != nil || existing || req.Status != StatusPending || req.Action != ActionMCPCall || req.RequestedBy != "alice" || !ConsoleOnly(req) {
		t.Fatalf("proposed %+v existing=%v err=%v", req, existing, err)
	}
	if again, existing, err := e.module.ProposeMCPCall(context.Background(), p, origin); err != nil || !existing || again.ID != req.ID {
		t.Fatalf("the same call was filed twice: %+v existing=%v err=%v", again, existing, err)
	}
	// The server moved since: the same call for the new place is a new request, not the one bound to the old place.
	moved := p
	moved.Call.Connection = "elsewhere"
	if other, existing, err := e.module.ProposeMCPCall(context.Background(), moved, origin); err != nil || existing || other.ID == req.ID {
		t.Fatalf("a call for the moved server reused the old one: %+v existing=%v err=%v", other, existing, err)
	}
	// The same call from another conversation of the same person is that conversation's own request.
	otherChat := Origin{Kind: OriginConversation, ID: 13, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}
	if other, existing, err := e.module.ProposeMCPCall(context.Background(), p, otherChat); err != nil || existing || other.ID == req.ID ||
		other.OriginID == nil || *other.OriginID != 13 {
		t.Fatalf("another conversation reused the call: %+v existing=%v err=%v", other, existing, err)
	}
	if len(exec.calls) != 0 {
		t.Fatal("proposing made the call")
	}

	// The approver sees the arguments filed for display; the stored ones never leave through the API.
	shown := e.do("GET", "/api/v1/approvals/1", "", carol).Body.String()
	if !strings.Contains(shown, `"server":"工单系统"`) || !strings.Contains(shown, `"api_token":"tok-shown"`) || strings.Contains(shown, "tok-real") {
		t.Fatalf("approver's view %s", shown)
	}
	if hidden := e.do("GET", "/api/v1/approvals/1", "", viewer).Body.String(); strings.Contains(hidden, "磁盘告警") || strings.Contains(hidden, "帮我建个工单") || strings.Contains(hidden, "conn-a") {
		t.Fatalf("viewer sees the arguments: %s", hidden)
	}
	if got := e.expect(http.StatusForbidden, "POST", "/api/v1/approvals/1/approve", `{}`, alice); got["code"] != "actions.self_approval" {
		t.Fatalf("self approval: %v", got)
	}
	if _, err := e.module.Decide(context.Background(), 1, auth.User{ID: e.userID("carol"), Username: "carol", Role: "operator"}, true, ""); err == nil {
		t.Fatal("an external call was decided outside the console")
	}
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)

	// The job runs twice, as a repeated job would: one call, with the arguments stored at proposal.
	for range 2 {
		if err := e.module.execute(context.Background(), 1); err != nil {
			t.Fatal(err)
		}
	}
	if len(exec.calls) != 1 || exec.calls[0] != `{"title": "磁盘告警", "api_token": "tok-real"}` && exec.calls[0] != `{"api_token": "tok-real", "title": "磁盘告警"}` {
		t.Fatalf("calls %q", exec.calls)
	}
	done := e.request(1)
	if done.Status != StatusSucceeded || done.Output != "已创建工单 TKT-1" {
		t.Fatalf("after run %+v", done)
	}
	if len(told) != 1 || told[0].Status != StatusSucceeded || told[0].OriginID == nil || *told[0].OriginID != 12 {
		t.Fatalf("the conversation was told %+v", told)
	}
	if got := e.auditDetailOf("action.result"); got["server"] != "工单系统" || got["tool"] != "create_ticket" ||
		got["approved_by"] != "carol" || strings.Contains(fmt.Sprint(got), "tok-") {
		t.Fatalf("result detail %v", got)
	}
}

func TestExternalWriteCallFromInvestigationAndWorkflow(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	exec := &fakeMCPExecutor{outcome: MCPOutcome{Status: StatusSucceeded, Output: "ok"}}
	e.module.UseMCP(exec)

	p := MCPProposal{
		Call: MCPCall{ServerID: 4, Server: "工单系统", Tool: "create_ticket", Description: "建工单",
			Arguments: json.RawMessage(`{"title":"Pod OOM"}`), DefinitionHash: "h1", Connection: "conn-1"},
		RawArguments: json.RawMessage(`{"title":"Pod OOM","secret":"keep"}`), Context: "事件 #9 自动调查建议创建工单",
	}

	// Investigation origin: files pending ConsoleOnly request linked to the incident; never auto-executes.
	invOrigin := Origin{Kind: OriginInvestigation, ID: 77, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice"), IncidentID: 9}
	invReq, existing, err := e.module.ProposeMCPCall(context.Background(), p, invOrigin)
	if err != nil || existing || invReq.Status != StatusPending || invReq.OriginKind != OriginInvestigation ||
		invReq.OriginID == nil || *invReq.OriginID != 77 || invReq.IncidentID == nil || *invReq.IncidentID != 9 || !ConsoleOnly(invReq) {
		t.Fatalf("investigation mcp proposal: %+v existing=%v err=%v", invReq, existing, err)
	}
	// Same investigation report reuses its pending proposal; another report gets a separate request.
	if again, existing, err := e.module.ProposeMCPCall(context.Background(), p, invOrigin); err != nil || !existing || again.ID != invReq.ID {
		t.Fatalf("duplicate investigation mcp proposal: %+v existing=%v err=%v", again, existing, err)
	}
	otherReport := invOrigin
	otherReport.ID = 78
	if other, existing, err := e.module.ProposeMCPCall(context.Background(), p, otherReport); err != nil || existing || other.ID == invReq.ID {
		t.Fatalf("different report reused pending mcp proposal: %+v existing=%v err=%v", other, existing, err)
	}
	if len(exec.calls) != 0 {
		t.Fatal("investigation mcp proposal executed before approval")
	}

	// Workflow origin: preserves RawArguments in external_arguments (never clobbered by workflow_step_id),
	// enforces step deadline, bars author/requester self-approval, and executes once after console approval.
	deadline := time.Now().Add(2 * time.Hour)
	wfOrigin := Origin{Kind: OriginWorkflow, ID: 301, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice"),
		Author: "alice", AuthorID: e.userID("alice"), StepID: "p", Deadline: &deadline, IncidentID: 9}
	wfReq, existing, err := e.module.ProposeMCPCall(context.Background(), p, wfOrigin)
	if err != nil || existing || wfReq.Status != StatusPending || wfReq.Source != "workflow" ||
		wfReq.OriginKind != OriginWorkflow || wfReq.OriginAuthor != "alice" || wfReq.IncidentID == nil || *wfReq.IncidentID != 9 {
		t.Fatalf("workflow mcp proposal: %+v existing=%v err=%v", wfReq, existing, err)
	}
	if got := e.expect(http.StatusForbidden, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", wfReq.ID), `{}`, alice); got["code"] != "actions.self_approval" {
		t.Fatalf("workflow mcp self approval: %v", got)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", wfReq.ID), `{}`, carol)
	if err := e.module.execute(context.Background(), wfReq.ID); err != nil {
		t.Fatalf("execute approved workflow mcp call: %v", err)
	}
	if len(exec.calls) != 1 || !strings.Contains(exec.calls[0], `"secret"`) || !strings.Contains(exec.calls[0], `"Pod OOM"`) {
		t.Fatalf("workflow mcp raw arguments lost or not executed: %q", exec.calls)
	}
}

// Every action that comes to an end is told to the result hook, not only external calls: an action
// an Edge ran, with a status, reason, exit code and output a conversation can be given. Rejection and
// a terminal window are told and not told, as they end and do not.
func TestLocalActionResultsReachTheHook(t *testing.T) {
	for _, tt := range []struct {
		name   string
		result edgeproto.ActionResult
		err    error
		status string
		says   []string
		lacks  []string
	}{
		{name: "succeeded", result: edgeproto.ActionResult{Output: "removed 3 files"}, status: StatusSucceeded,
			says: []string{NoticePrefix, "执行成功", "退出码 0", "removed 3 files", "核实效果"}, lacks: []string{"结果未知"}},
		{name: "failed", result: edgeproto.ActionResult{ExitCode: 5, Output: "boom"}, status: StatusFailed, says: []string{"执行失败（命令以非零退出码结束）", "退出码 5", "boom"}},
		{name: "timed out", result: edgeproto.ActionResult{ExitCode: -1, TimedOut: true}, status: StatusFailed, says: []string{"执行超时"}},
		{name: "device offline", err: devices.ErrNotConnected, status: StatusFailed, says: []string{"设备离线，没有执行"}, lacks: []string{"核实效果"}},
		// No answer: it may or may not have run, and the note says neither.
		{name: "no answer", err: errors.New("connection reset"), status: StatusUnknown,
			says:  []string{NoticePrefix, "结果未知", "没有收到 Edge 的回答", "不能当作成功，也不能当作失败", "是否执行过、有没有生效"},
			lacks: []string{"执行结束不等于问题解决", "执行成功"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			e.login("alice", "operator")
			carol := e.login("carol", "operator")
			e.devs.result, e.devs.err = tt.result, tt.err
			var told []Request
			e.module.OnResult(func(_ context.Context, r Request) { told = append(told, r) })
			origin := Origin{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}
			req, _, err := e.module.ProposeFromAI(context.Background(), Proposal{Action: "diag.collect", DeviceID: 3, Reason: "AI 建议采集"}, origin)
			if err != nil {
				t.Fatal(err)
			}
			e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", req.ID), `{}`, carol)
			if len(told) != 0 {
				t.Fatalf("told before it ran: %+v", told)
			}
			if err := e.module.execute(context.Background(), req.ID); err != nil {
				t.Fatal(err)
			}
			if len(told) != 1 || told[0].ID != req.ID || told[0].Status != tt.status || told[0].OriginID == nil || *told[0].OriginID != 41 {
				t.Fatalf("told %+v", told)
			}
			note := ResultNote(told[0])
			if !strings.HasPrefix(note, NoticePrefix) {
				t.Errorf("note %q does not open with the platform's prefix", note)
			}
			for _, want := range tt.says {
				if !strings.Contains(note, want) {
					t.Errorf("note %q lacks %q", note, want)
				}
			}
			for _, unwanted := range tt.lacks {
				if strings.Contains(note, unwanted) {
					t.Errorf("note %q says %q", note, unwanted)
				}
			}
			listed, err := e.module.ForOrigin(context.Background(), OriginConversation, 41, 5)
			if err != nil || len(listed) != 1 || listed[0].ID != req.ID || listed[0].Status != tt.status {
				t.Fatalf("for origin: %+v %v", listed, err)
			}
		})
	}
	// A rejection is an end too: nothing ran, and the reason goes along.
	e := newEnv(t)
	e.login("alice", "operator")
	carol := e.login("carol", "operator")
	var told []Request
	e.module.OnResult(func(_ context.Context, r Request) { told = append(told, r) })
	req, _, err := e.module.ProposeFromAI(context.Background(), Proposal{Action: "diag.collect", DeviceID: 3, Reason: "AI 建议采集"},
		Origin{Kind: OriginInvestigation, ID: 7})
	if err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/reject", req.ID), `{"note":"先别动"}`, carol)
	if len(told) != 1 || told[0].Status != StatusRejected || !strings.Contains(StatusText(told[0]), "拒绝理由：先别动") || e.devs.callCount() != 0 {
		t.Fatalf("rejection told %+v", told)
	}
}

// Where a proposal comes from is where its result goes: the same action proposed in two
// conversations, or in an investigation and a conversation of the same incident, is a request for
// each, found from its own place and told to its own. Asked again from the same place, the one still
// waiting comes back.
func TestProposalsAreReusedOnlyWhereTheyWereFiled(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	carol := e.login("carol", "operator")
	aliceID := e.userID("alice")
	ctx := context.Background()
	var told []Request
	e.module.OnResult(func(_ context.Context, r Request) { told = append(told, r) })
	diag := Proposal{Action: "diag.collect", DeviceID: 3, Reason: "AI 建议采集", IncidentID: 9}
	origins := []Origin{
		{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice", OnBehalfOfID: aliceID},
		{Kind: OriginConversation, ID: 42, OnBehalfOf: "alice", OnBehalfOfID: aliceID},
		{Kind: OriginInvestigation, ID: 7},
	}
	filed := map[int64]int64{} // request by origin id
	for _, o := range origins {
		req, existing, err := e.module.ProposeFromAI(ctx, diag, o)
		if err != nil || existing {
			t.Fatalf("%s %d: %+v existing=%v %v", o.Kind, o.ID, req, existing, err)
		}
		for id := range filed {
			if filed[id] == req.ID {
				t.Fatalf("%s %d reused the request of %d", o.Kind, o.ID, id)
			}
		}
		filed[o.ID] = req.ID
		if again, existing, err := e.module.ProposeFromAI(ctx, diag, o); err != nil || !existing || again.ID != req.ID {
			t.Fatalf("%s %d again: %+v existing=%v %v", o.Kind, o.ID, again, existing, err)
		}
	}
	for _, o := range origins {
		e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", filed[o.ID]), `{}`, carol)
		if err := e.module.execute(ctx, filed[o.ID]); err != nil {
			t.Fatal(err)
		}
	}
	if len(told) != len(origins) {
		t.Fatalf("told %+v", told)
	}
	for i, o := range origins {
		if r := told[i]; r.ID != filed[o.ID] || r.OriginKind != o.Kind || r.OriginID == nil || *r.OriginID != o.ID || r.Status != StatusSucceeded {
			t.Errorf("%s %d was told %+v", o.Kind, o.ID, r)
		}
		listed, err := e.module.ForOrigin(ctx, o.Kind, o.ID, 5)
		if err != nil || len(listed) != 1 || listed[0].ID != filed[o.ID] {
			t.Errorf("%s %d lists %+v %v", o.Kind, o.ID, listed, err)
		}
	}
	// The incident's latest requests come newest first, without output.
	recent, err := e.module.RecentForIncident(ctx, 9, 2)
	if err != nil || len(recent) != 2 || recent[0].ID != filed[7] || recent[1].ID != filed[42] || recent[0].Output != "" {
		t.Fatalf("recent for incident %+v %v", recent, err)
	}
}

// A withdrawn and an expired request are ends too: each is told once, and the note says nothing ran.
func TestWithdrawnAndExpiredRequestsAreTold(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	ctx := context.Background()
	var told []Request
	e.module.OnResult(func(_ context.Context, r Request) { told = append(told, r) })
	origin := Origin{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}
	withdrawn, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "采集"}, origin)
	if err != nil {
		t.Fatal(err)
	}
	expiring, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "service.restart", DeviceID: 3, Reason: "重启",
		Params: map[string]string{"unit": "nginx"}}, origin)
	if err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/cancel", withdrawn.ID), ``, alice)
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET expires_at = now() - interval '1 minute' WHERE id = $1`, expiring.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.module.expireDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(told) != 2 || told[0].ID != withdrawn.ID || told[0].Status != StatusCancelled || told[1].ID != expiring.ID || told[1].Status != StatusExpired {
		t.Fatalf("told %+v", told)
	}
	for i, want := range []string{"已撤回，没有执行", "已过期，没有执行"} {
		if note := ResultNote(told[i]); !strings.HasPrefix(note, NoticePrefix) || !strings.Contains(note, want) || strings.Contains(note, "核实效果") {
			t.Errorf("note %q", note)
		}
	}
}

// A result is told once: a job that runs again finds the request ended, and a request a crashed
// process left running is ended as unknown, and told, by the first attempt that finds it only.
func TestAResultIsToldOnce(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	carol := e.login("carol", "operator")
	ctx := context.Background()
	var told []Request
	e.module.OnResult(func(_ context.Context, r Request) { told = append(told, r) })
	origin := Origin{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}

	ran, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "采集"}, origin)
	if err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", ran.ID), `{}`, carol)
	for range 2 {
		if err := e.module.execute(ctx, ran.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(told) != 1 || told[0].ID != ran.ID || told[0].Status != StatusSucceeded {
		t.Fatalf("told %+v", told)
	}

	stuck, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "service.restart", DeviceID: 3, Reason: "重启",
		Params: map[string]string{"unit": "nginx"}}, origin)
	if err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", stuck.ID), `{}`, carol)
	// The process that claimed it died mid-run.
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET status = 'running', started_at = now() WHERE id = $1`, stuck.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.module.execute(ctx, stuck.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(told) != 2 || told[1].ID != stuck.ID || told[1].Status != StatusUnknown || told[1].ErrorCode != reasonInterrupted || e.devs.callCount() != 1 {
		t.Fatalf("told %+v, edge called %d times", told, e.devs.callCount())
	}
	note := ResultNote(told[1])
	for _, want := range []string{NoticePrefix, "执行中平台中断", "不能当作成功，也不能当作失败", "是否执行过、有没有生效"} {
		if !strings.Contains(note, want) {
			t.Errorf("note %q lacks %q", note, want)
		}
	}
	if strings.Contains(note, "执行结束不等于问题解决") {
		t.Errorf("an unknown outcome is worded as a run: %q", note)
	}
}

// For a reader who may not see output, the note keeps how it ended and drops what the run printed.
func TestResultNoteWithoutOutput(t *testing.T) {
	r := Request{ID: 5, Action: "diag.collect", DeviceName: "web-1", Status: StatusFailed, ErrorCode: reasonExitNonzero,
		ExitCode: ptrTo(5), Output: "printed-by-the-run", ErrorText: "error-of-the-run", OutputTruncated: true}
	if full := ResultNote(r); !strings.Contains(full, "printed-by-the-run") || !strings.Contains(full, "error-of-the-run") {
		t.Fatalf("full note %q", full)
	}
	bare := ResultNote(WithoutOutput(r))
	if strings.Contains(bare, "printed-by-the-run") || strings.Contains(bare, "error-of-the-run") || strings.Contains(bare, "完整输出") ||
		!strings.Contains(bare, "退出码 5") || !strings.Contains(bare, "命令以非零退出码结束") || !strings.HasSuffix(bare, OutputHint) {
		t.Fatalf("note without output %q", bare)
	}
}

func ptrTo[T any](v T) *T { return &v }

// A request nobody but its requester could decide says so wherever it is read, as it is filed and
// later, until someone who may decide it is there; self-approval stays refused all along. The
// approvals page lists what one asked for that waits for someone else.
func TestARequestNobodyCanApproveSaysSo(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "admin")
	e.login("vic", "viewer") // a viewer cannot decide
	ctx := context.Background()

	created := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	if created["no_approver"] != true || created["can_decide"] != false {
		t.Fatalf("created alone %v", created)
	}
	id := int64(created["id"].(float64))
	if got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/approvals/%d", id), "", alice); got["no_approver"] != true {
		t.Fatalf("detail alone %v", got)
	}
	// The default view (todo) is empty for her; her own wait in their own tab, counted on every page.
	todo := e.expect(http.StatusOK, "GET", "/api/v1/approvals", "", alice)
	if todo["total"] != 0.0 || todo["todo_count"] != 0.0 || todo["waiting_count"] != 1.0 {
		t.Fatalf("todo %v", todo)
	}
	waiting := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=waiting", "", alice)
	items := waiting["items"].([]any)
	if waiting["total"] != 1.0 || len(items) != 1 || items[0].(map[string]any)["no_approver"] != true {
		t.Fatalf("waiting %v", waiting)
	}
	if got := e.expect(http.StatusForbidden, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", id), `{}`, alice); got["code"] != "actions.self_approval" {
		t.Fatalf("self approval: %v", got)
	}
	// Proposed by the AI for her, the same.
	ai, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: "采集"},
		Origin{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")})
	if err != nil || !ai.NoApprover {
		t.Fatalf("ai alone %+v %v", ai, err)
	}

	// A second operator arrives: the requests can be decided now, and say nothing of the kind.
	carol := e.login("carol", "operator")
	if got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/approvals/%d", id), "", alice); got["no_approver"] != false {
		t.Fatalf("detail with carol %v", got)
	}
	if got := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=todo", "", carol); got["total"] != 2.0 ||
		got["items"].([]any)[0].(map[string]any)["no_approver"] != false {
		t.Fatalf("carol's todo %v", got)
	}
	// What she asked for herself has only alice to decide it.
	own := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", `{"action":"diag.collect","params":{},"device_id":3,"reason":"x"}`, carol)
	if own["no_approver"] != false {
		t.Fatalf("carol's own %v", own)
	}
	// Disabled, she counts no more; a decided request never says it.
	if _, err := testPool.Exec(ctx, `UPDATE users SET disabled = TRUE WHERE username = 'alice'`); err != nil {
		t.Fatal(err)
	}
	if got := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=mine", "", carol); got["items"].([]any)[0].(map[string]any)["no_approver"] != true {
		t.Fatalf("carol's own without alice %v", got)
	}
	if _, err := testPool.Exec(ctx, `UPDATE users SET disabled = FALSE WHERE username = 'alice'`); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/reject", id), `{"note":"不需要"}`, carol)
	if _, err := testPool.Exec(ctx, `UPDATE users SET disabled = TRUE WHERE username = 'carol'`); err != nil {
		t.Fatal(err)
	}
	if got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/approvals/%d", id), "", alice); got["no_approver"] != false {
		t.Fatalf("a rejected request %v", got)
	}
	if got := e.expect(http.StatusBadRequest, "GET", "/api/v1/approvals?scope=everything", "", alice); got["code"] != "actions.scope_invalid" {
		t.Fatalf("bad scope %v", got)
	}
}

// A reason longer than a request shows is refused from a person, who sees the limit as they type,
// and shortened from the AI, whose proposal is filed with the whole reason kept for its details.
func TestALongAIReasonIsShortenedNotRefused(t *testing.T) {
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	ctx := context.Background()
	long := strings.Repeat("磁盘使用率持续上升，", 80) // 800 characters
	body, _ := json.Marshal(map[string]any{"action": "diag.collect", "params": map[string]string{}, "device_id": 3, "reason": long})
	if got := e.expect(http.StatusBadRequest, "POST", "/api/v1/actions/requests", string(body), alice); got["code"] != "actions.reason_too_long" {
		t.Fatalf("a person's long reason: %v", got)
	}
	req, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "diag.collect", DeviceID: 3, Reason: long},
		Origin{Kind: OriginConversation, ID: 41, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")})
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(req.Reason)); n != MaxReason || !strings.HasSuffix(req.Reason, "…") || !strings.HasPrefix(long, strings.TrimSuffix(req.Reason, "…")) ||
		req.ReasonFull != long {
		t.Fatalf("filed with a reason of %d characters, full %d", n, len([]rune(req.ReasonFull)))
	}
	shown := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/approvals/%d", req.ID), "", carol)
	if shown["reason_full"] != long || shown["reason"] != req.Reason {
		t.Fatalf("shown %v", shown)
	}
	// One that fits keeps no second copy.
	short, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "service.restart", DeviceID: 3, Reason: "内存泄漏", Params: map[string]string{"unit": "nginx"}},
		Origin{Kind: OriginConversation, ID: 41})
	if err != nil || short.Reason != "内存泄漏" || short.ReasonFull != "" {
		t.Fatalf("short %+v %v", short, err)
	}
	if got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/approvals/%d", short.ID), "", carol); got["reason_full"] != nil {
		t.Fatalf("short shown %v", got)
	}
	// Past even the whole reason's bound, the kept copy is cut too.
	huge, _, err := e.module.ProposeFromAI(ctx, Proposal{Action: "files.cleanup", DeviceID: 3, Reason: strings.Repeat("长", maxReasonFull+100),
		Params: map[string]string{"dir": "/var/log/app", "older_than_days": "7"}}, Origin{Kind: OriginConversation, ID: 41})
	if err != nil || len([]rune(huge.ReasonFull)) != maxReasonFull || !strings.HasSuffix(huge.ReasonFull, "…") {
		t.Fatalf("huge %d %v", len([]rune(huge.ReasonFull)), err)
	}
}

func TestSelfApprovalWhenAllowedIsMarked(t *testing.T) {
	e := newEnv(t)
	e.module.AllowSelfApproval(true)
	alice := e.login("alice", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	if todo := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=todo", "", alice); todo["total"] != 1.0 ||
		todo["items"].([]any)[0].(map[string]any)["can_decide"] != true || todo["items"].([]any)[0].(map[string]any)["no_approver"] != false {
		t.Fatalf("alice's todo %v", todo)
	}
	approved := e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, alice)
	if approved["status"] != "approved" || approved["self_approval"] != true {
		t.Fatalf("approved %v", approved)
	}
	if detail := e.auditDetailOf("action.approve"); detail["self_approval"] != true {
		t.Fatalf("audit %v", detail)
	}
}

// A workflow's request belongs to its run and step: two steps (or two runs) proposing the same
// action get a request each, a step's deadline bounds its request, and withdrawing one at its
// step's timeout leaves the other pending.
func TestWorkflowRequestsBelongToTheirStep(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.login("alice", "operator")
	p := Proposal{Action: "files.cleanup", Params: map[string]string{"dir": "/var/log/app", "older_than_days": "7"}, DeviceID: 3, Reason: "磁盘快满了"}
	deadline := time.Now().Add(5 * time.Minute)
	origin := Origin{Kind: OriginWorkflow, ID: 9, StepID: "a", Deadline: &deadline, OnBehalfOf: "alice", OnBehalfOfID: e.userID("alice")}
	first, _, err := e.module.ProposeFromWorkflow(ctx, p, origin)
	if err != nil {
		t.Fatal(err)
	}
	origin.StepID, origin.Deadline = "b", nil
	second, reused, err := e.module.ProposeFromWorkflow(ctx, p, origin)
	if err != nil || reused || second.ID == first.ID {
		t.Fatalf("two steps share request %d (reused %v, %v)", second.ID, reused, err)
	}
	if first.ExpiresAt.After(deadline.Add(time.Second)) {
		t.Fatalf("request expires %v, after its step's deadline %v", first.ExpiresAt, deadline)
	}
	var withdrawn bool
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		var err error
		withdrawn, err = WithdrawOne(ctx, tx, "system", OriginWorkflow, 9, first.ID, "workflow_step_timeout")
		return err
	}); err != nil || !withdrawn {
		t.Fatalf("withdraw: %v %v", withdrawn, err)
	}
	ended := e.request(first.ID)
	if ended.Status != StatusCancelled || ended.FinishedAt == nil {
		t.Fatalf("timed-out step's request: %+v", ended)
	}
	if got := e.request(second.ID).Status; got != StatusPending {
		t.Fatalf("the other step's request is %s", got)
	}
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		return WithdrawByOrigin(ctx, tx, "system", OriginWorkflow, 9, "workflow_run_interrupted")
	}); err != nil {
		t.Fatal(err)
	}
	if got := e.request(second.ID); got.Status != StatusCancelled || got.FinishedAt == nil {
		t.Fatalf("run ended without closing the other request: %+v", got)
	}
	if got := e.request(first.ID); got.FinishedAt == nil || !got.FinishedAt.Equal(*ended.FinishedAt) || got.ErrorCode != "workflow_step_timeout" {
		t.Fatalf("already withdrawn request changed: %+v", got)
	}
}

// A request for root always needs another person, even where people may approve their own; the
// approver may grant it or turn it into an ordinary window.
func TestRootTerminalNeedsAnotherPerson(t *testing.T) {
	e := newEnv(t)
	e.module.AllowSelfApproval(true)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	var hooked windows
	e.module.OnTerminalApproved(hooked.hook)
	ctx := context.Background()
	aliceUser := auth.User{ID: e.userID("alice"), Username: "alice", Role: "operator"}
	ask := func() Request {
		req, err := e.module.RequestTerminal(ctx, aliceUser, TerminalProposal{DeviceID: 3, DeviceName: "edge-demo-01", Minutes: 60, Reason: "改内核参数", Root: true})
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	root := ask()
	if root.Params["root"] != "true" || !TerminalRootAsked(root) {
		t.Fatalf("request %+v", root)
	}
	plain := e.terminalRequest("alice")

	// Her own ordinary request she may decide here; her root request she may not, nor see it to do.
	if got := e.expect(http.StatusOK, "GET", fmt.Sprintf("/api/v1/approvals/%d", root.ID), "", alice); got["can_decide"] != false {
		t.Fatalf("root request as its requester %v", got)
	}
	todo := e.expect(http.StatusOK, "GET", "/api/v1/approvals?scope=todo", "", alice)
	if items := todo["items"].([]any); todo["total"] != 1.0 || int64(items[0].(map[string]any)["id"].(float64)) != plain.ID {
		t.Fatalf("todo %v", todo)
	}
	if got := e.expect(http.StatusForbidden, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", root.ID), `{"root":false}`, alice); got["code"] != "actions.self_approval" {
		t.Fatalf("self approval %v", got)
	}
	e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", plain.ID), `{}`, alice)

	// Someone else grants it as asked, or as an ordinary user.
	if got := e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", root.ID), `{}`, carol); got["granted_root"] != true {
		t.Fatalf("granted %v", got)
	}
	downgraded := ask()
	if got := e.expect(http.StatusOK, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", downgraded.ID), `{"root":false,"minutes":15}`, carol); got["granted_root"] != false {
		t.Fatalf("downgraded %v", got)
	}
	if len(hooked.terms) != 3 || !hooked.terms[1].Root || hooked.terms[1].Minutes != 60 || hooked.terms[2].Root || hooked.terms[2].Minutes != 15 {
		t.Fatalf("terms %+v", hooked.terms)
	}
	if detail := e.auditDetailOf("action.approve"); detail["root"] != false || detail["minutes"] != float64(15) {
		t.Fatalf("approve audit %v", detail)
	}
	// The window's keeper may refuse root (the host no longer allows it): the approval does not happen.
	refused := ask()
	hooked.fail = &Error{Status: http.StatusConflict, Code: "root_unavailable", Message: "这台主机没有开放 root 会话"}
	if got := e.expect(http.StatusConflict, "POST", fmt.Sprintf("/api/v1/approvals/%d/approve", refused.ID), `{}`, carol); got["code"] != "actions.root_unavailable" ||
		e.request(refused.ID).Status != StatusPending {
		t.Fatalf("approved without root: %v", got)
	}
}
