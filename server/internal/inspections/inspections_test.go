package inspections

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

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
	"picus/internal/pages"
	"picus/internal/store"
)

var (
	poolOnce  sync.Once
	testPool  *pgxpool.Pool
	poolError error
)

// openTestPool creates this package's own database once, so packages tested in parallel never share one.
func openTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	poolOnce.Do(func() {
		ctx := context.Background()
		conn, err := pgx.Connect(ctx, base)
		if err != nil {
			poolError = err
			return
		}
		defer conn.Close(ctx)
		for _, sql := range []string{`DROP DATABASE IF EXISTS picus_test_inspections WITH (FORCE)`, `CREATE DATABASE picus_test_inspections`} {
			if _, err := conn.Exec(ctx, sql); err != nil {
				poolError = err
				return
			}
		}
		u, err := url.Parse(base)
		if err != nil {
			poolError = err
			return
		}
		u.Path = "/picus_test_inspections"
		testPool, poolError = store.Open(ctx, u.String())
	})
	if poolError != nil {
		t.Fatal(poolError)
	}
	return testPool
}

// fakeDevices answers inspect.run from answer; a device not listed as online is never called.
type fakeDevices struct {
	mu     sync.Mutex
	list   []devices.Device
	answer func(deviceID int64) (any, error)
	asked  [][]string // the check ids of every call, in order
}

func (f *fakeDevices) Devices(context.Context) ([]devices.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]devices.Device(nil), f.list...), nil
}

func (f *fakeDevices) Call(_ context.Context, id int64, method string, params any) (json.RawMessage, error) {
	if method != edgeproto.MethodInspectRun {
		return nil, fmt.Errorf("unexpected method %q", method)
	}
	f.mu.Lock()
	var ids []string
	for _, c := range params.(edgeproto.InspectParams).Checks {
		ids = append(ids, c.ID)
	}
	f.asked = append(f.asked, ids)
	answer := f.answer
	f.mu.Unlock()
	res, err := answer(id)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func (f *fakeDevices) setAnswer(answer func(int64) (any, error)) {
	f.mu.Lock()
	f.answer = answer
	f.mu.Unlock()
}

// fakeIncidents keeps one incident per group key, like the real Open does while one is open.
type fakeIncidents struct {
	mu    sync.Mutex
	ids   map[string]int64
	calls []incidents.NewIncident
}

func (f *fakeIncidents) Open(_ context.Context, _ pgx.Tx, in incidents.NewIncident) (incidents.Incident, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	if f.ids == nil {
		f.ids = map[string]int64{}
	}
	if _, ok := f.ids[in.GroupKey]; !ok {
		f.ids[in.GroupKey] = int64(100 + len(f.ids))
	}
	return incidents.Incident{ID: f.ids[in.GroupKey]}, nil
}

type testEnv struct {
	t       *testing.T
	pool    *pgxpool.Pool
	queue   *jobs.Queue
	mod     *Module
	devs    *fakeDevices
	incs    *fakeIncidents
	handler http.Handler
	admin   map[string]string
}

func device(id int64, name, status string) devices.Device {
	return devices.Device{ID: id, Name: name, Status: status}
}

func newEnv(t *testing.T, devs ...devices.Device) *testEnv {
	t.Helper()
	pool := openTestPool(t)
	if _, err := pool.Exec(context.Background(), `TRUNCATE inspection_tasks, jobs, audit_log, sessions, users, devices RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	// A task's devices are checked against the table: the fake's devices exist there too.
	for _, d := range devs {
		if _, err := pool.Exec(context.Background(), `INSERT INTO devices (id, name) OVERRIDING SYSTEM VALUE VALUES ($1, $2)`, d.ID, d.Name); err != nil {
			t.Fatal(err)
		}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue := jobs.New(pool, log)
	fd := &fakeDevices{list: devs, answer: func(int64) (any, error) { return nil, errors.New("no answer set") }}
	fi := &fakeIncidents{}
	mod := New(pool, queue, fd, fi, log)
	authService := auth.NewService(pool)
	e := &testEnv{t: t, pool: pool, queue: queue, mod: mod, devs: fd, incs: fi,
		handler: httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, pool.Ping, mod)}
	e.admin = e.login("admin", "admin")
	return e
}

// run executes the planned device jobs synchronously for existing assertions.
func (e *testEnv) run(ctx context.Context, runID int64) error {
	if err := e.mod.plan(ctx, runID); err != nil {
		return err
	}
	rows, err := e.pool.Query(ctx,
		`SELECT args FROM jobs WHERE kind = 'inspection_device' AND (args->>'run_id')::bigint = $1 ORDER BY id`, runID)
	if err != nil {
		return err
	}
	args, err := pgx.CollectRows(rows, pgx.RowTo[deviceArgs])
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range args {
		errs = append(errs, e.mod.inspectOne(ctx, a))
	}
	return errors.Join(errs...)
}

func (e *testEnv) do(method, path string, body any, header map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			e.t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) login(username, role string) map[string]string {
	e.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("pw-"+username), bcrypt.MinCost)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO users (username, display_name, password_hash, role) VALUES ($1, $2, $3, $4)`, username, "显示-"+username, string(hash), role); err != nil {
		e.t.Fatal(err)
	}
	rec := e.do("POST", "/api/v1/auth/login", map[string]string{"username": username, "password": "pw-" + username}, map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		e.t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body)
	}
	return map[string]string{"Cookie": rec.Header().Get("Set-Cookie"), "Content-Type": "application/json"}
}

// call performs a request as admin and decodes a JSON answer into out (when not nil).
func (e *testEnv) call(method, path string, body any, wantStatus int, out any) {
	e.t.Helper()
	rec := e.do(method, path, body, e.admin)
	if rec.Code != wantStatus {
		e.t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, wantStatus)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, rec.Body)
		}
	}
}

func (e *testEnv) errorCode(method, path string, body any, wantStatus int) string {
	e.t.Helper()
	var out struct {
		Code string `json:"code"`
	}
	e.call(method, path, body, wantStatus, &out)
	return out.Code
}

func (e *testEnv) createTask(in map[string]any) Task {
	e.t.Helper()
	var task Task
	e.call("POST", "/api/v1/inspections/tasks", in, http.StatusCreated, &task)
	return task
}

func (e *testEnv) detail(runID int64) RunDetail {
	e.t.Helper()
	var d RunDetail
	e.call("GET", fmt.Sprintf("/api/v1/inspections/runs/%d", runID), nil, http.StatusOK, &d)
	return d
}

func (e *testEnv) auditCount(action string) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *testEnv) waitDone(runID int64) RunDetail {
	e.t.Helper()
	var d RunDetail
	eventually(e.t, "run to finish", func() bool {
		d = e.detail(runID)
		return d.Run.Status == StatusDone
	})
	return d
}

const StatusDone = "done"

// edgeAnswer is an Edge answering every check with a healthy reading, except for the disk.
func edgeAnswer(disk float64) any {
	return edgeproto.InspectResult{At: time.Now(), Checks: []edgeproto.CheckReadings{
		{ID: "disk", Readings: []edgeproto.Reading{{Target: "/", Value: &disk}}},
		{ID: "memory", Readings: []edgeproto.Reading{{Value: ptr(40)}}},
		{ID: "service", Readings: []edgeproto.Reading{{Target: "nginx.service", Value: ptr(1), Text: "active"}}},
		{ID: "time"},
	}}
}

func byDeviceAndCheck(d RunDetail) map[string]Result {
	out := map[string]Result{}
	for _, r := range d.Results {
		out[fmt.Sprintf("%s/%s", r.DeviceName, r.CheckID)] = r
	}
	return out
}

func TestTaskValidationAndAudit(t *testing.T) {
	e := newEnv(t, device(1, "web-01", "online"))
	valid := func() map[string]any {
		return map[string]any{"name": "晨检", "checks": []map[string]any{{"id": "disk"}}, "device_ids": []int64{}, "interval_minutes": 60, "enabled": true}
	}
	for _, tc := range []struct {
		name   string
		mutate func(m map[string]any)
		code   string
	}{
		{"empty name", func(m map[string]any) { m["name"] = "  " }, "inspections.invalid_name"},
		{"long name", func(m map[string]any) { m["name"] = strings.Repeat("长", 81) }, "inspections.invalid_name"},
		{"no checks", func(m map[string]any) { m["checks"] = []map[string]any{} }, "inspections.invalid_checks"},
		{"unknown check", func(m map[string]any) { m["checks"] = []map[string]any{{"id": "gpu"}} }, "inspections.invalid_checks"},
		{"duplicate check", func(m map[string]any) { m["checks"] = []map[string]any{{"id": "disk"}, {"id": "disk"}} }, "inspections.invalid_checks"},
		{"service without units", func(m map[string]any) { m["checks"] = []map[string]any{{"id": "service"}} }, "inspections.invalid_checks"},
		{"bad unit", func(m map[string]any) { m["checks"] = []map[string]any{{"id": "service", "targets": []string{"a b"}}} }, "inspections.invalid_checks"},
		{"bad endpoint", func(m map[string]any) {
			m["checks"] = []map[string]any{{"id": "cert", "targets": []string{"example.com"}}}
		}, "inspections.invalid_checks"},
		{"targets on a check that takes none", func(m map[string]any) { m["checks"] = []map[string]any{{"id": "disk", "targets": []string{"/"}}} }, "inspections.invalid_checks"},
		{"interval too short", func(m map[string]any) { m["interval_minutes"] = 4 }, "inspections.invalid_interval"},
		{"interval too long", func(m map[string]any) { m["interval_minutes"] = 43201 }, "inspections.invalid_interval"},
		{"unknown device", func(m map[string]any) { m["device_ids"] = []int64{1, 99} }, "inspections.device_not_found"},
	} {
		body := valid()
		tc.mutate(body)
		if code := e.errorCode("POST", "/api/v1/inspections/tasks", body, http.StatusBadRequest); code != tc.code {
			t.Errorf("%s: code %q, want %q", tc.name, code, tc.code)
		}
	}
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM inspection_tasks`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("invalid tasks were stored: %d %v", n, err)
	}

	body := valid()
	body["checks"] = []map[string]any{{"id": "disk"}, {"id": "service", "targets": []string{"nginx", "nginx.service", "redis@6379"}}, {"id": "cert", "targets": []string{"example.com:443"}}}
	body["device_ids"] = []int64{1, 1}
	task := e.createTask(body)
	if got := task.Checks[1].Targets; len(got) != 2 || got[0] != "nginx.service" || got[1] != "redis@6379.service" {
		t.Fatalf("units not normalized: %v", got)
	}
	if len(task.DeviceIDs) != 1 || task.NextRunAt == nil || task.CreatedBy != "admin" || task.LastRun != nil {
		t.Fatalf("task = %+v", task)
	}
	if e.auditCount("inspection.task.create") != 1 {
		t.Fatal("task creation was not audited")
	}

	// Replacing disables it; the audit row and the update commit together.
	body["enabled"] = false
	body["name"] = "改名"
	var updated Task
	e.call("PUT", fmt.Sprintf("/api/v1/inspections/tasks/%d", task.ID), body, http.StatusOK, &updated)
	if updated.Name != "改名" || updated.Enabled || e.auditCount("inspection.task.update") != 1 {
		t.Fatalf("updated = %+v", updated)
	}

	// An operator may use it, a viewer may only read it.
	viewer := e.login("viewer", "viewer")
	if rec := e.do("POST", "/api/v1/inspections/tasks", valid(), viewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create: %d", rec.Code)
	}
	if rec := e.do("GET", "/api/v1/inspections/tasks", nil, viewer); rec.Code != http.StatusOK {
		t.Fatalf("viewer list: %d", rec.Code)
	}

	e.call("DELETE", fmt.Sprintf("/api/v1/inspections/tasks/%d", task.ID), nil, http.StatusNoContent, nil)
	if e.errorCode("PUT", fmt.Sprintf("/api/v1/inspections/tasks/%d", task.ID), body, http.StatusNotFound) != "inspections.not_found" || e.auditCount("inspection.task.delete") != 1 {
		t.Fatal("deleted task still answers or the delete was not audited")
	}
}

func TestManualRunStoresResultsAndComparesWithThePreviousRun(t *testing.T) {
	e := newEnv(t,
		device(1, "a-online", "online"),
		device(2, "b-offline", "offline"),
		device(3, "c-dropped", "online"),
		device(4, "d-broken", "online"))
	e.mod.SetPages(pages.New(e.pool, e.mod.log, 180, 20))
	e.devs.setAnswer(func(id int64) (any, error) {
		switch id {
		case 1:
			return edgeAnswer(83.1), nil
		case 3:
			return nil, devices.ErrNotConnected
		}
		return nil, errors.New("edge exploded")
	})
	task := e.createTask(map[string]any{"name": "晨检", "interval_minutes": 60, "enabled": false, "device_ids": []int64{},
		"checks": []map[string]any{{"id": "disk"}, {"id": "memory"}, {"id": "service", "targets": []string{"nginx"}}, {"id": "time"}}})

	if err := e.queue.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := e.queue.Stop(ctx); err != nil {
			t.Error(err)
		}
	})

	var run Run
	e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
	if run.Trigger != "manual" || run.TriggeredBy != "admin" || e.auditCount("inspection.run") != 1 {
		t.Fatalf("run = %+v", run)
	}
	first := e.waitDone(run.ID)

	if first.TaskName != "晨检" || first.PreviousRunID != nil {
		t.Fatalf("first detail = %+v", first)
	}
	// a-online: disk warn, three passes. The other three devices: every check is missing data.
	if want := (Counts{Pass: 3, Warn: 1, NoData: 12}); first.Run.Counts != want {
		t.Fatalf("counts = %+v, want %+v", first.Run.Counts, want)
	}
	results := byDeviceAndCheck(first)
	if got := results["a-online/disk"]; got.Status != StatusWarn || got.PreviousStatus != "" || got.Unit != "percent" ||
		*got.Warn != 80 || len(got.Readings) != 1 || got.Readings[0].Status != StatusWarn || *got.Readings[0].Value != 83.1 {
		t.Fatalf("a-online/disk = %+v", got)
	}
	if got := results["a-online/time"]; got.Status != StatusPass {
		t.Fatalf("a-online/time = %+v", got)
	}
	for name, code := range map[string]string{"b-offline": "device_offline", "c-dropped": "device_offline", "d-broken": "edge_error"} {
		for _, check := range []string{"disk", "memory", "service", "time"} {
			got := results[name+"/"+check]
			if got.Status != StatusNoData || got.ErrorCode != code || len(got.Readings) != 0 {
				t.Fatalf("%s/%s = %+v, want nodata %s", name, check, got, code)
			}
		}
	}
	if results["d-broken/disk"].ErrorText != "edge exploded" {
		t.Fatalf("edge error text = %q", results["d-broken/disk"].ErrorText)
	}
	if first.Results[0].DeviceName != "a-online" || first.Results[0].CheckID != "disk" || first.Results[3].CheckID != "time" {
		t.Fatalf("results are not ordered by device then catalog: %+v", first.Results[:4])
	}

	// The disk is cleaned up; the next run says so, and says what it was before.
	e.devs.setAnswer(func(id int64) (any, error) {
		if id == 1 {
			return edgeAnswer(40), nil
		}
		return nil, devices.ErrNotConnected
	})
	e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
	second := e.waitDone(run.ID)
	if second.PreviousRunID == nil || *second.PreviousRunID != first.Run.ID {
		t.Fatalf("previous run = %v, want %d", second.PreviousRunID, first.Run.ID)
	}
	if got := byDeviceAndCheck(second)["a-online/disk"]; got.Status != StatusPass || got.PreviousStatus != StatusWarn {
		t.Fatalf("second a-online/disk = %+v", got)
	}
	ctx := context.Background()
	var recovered bool
	err := e.pool.QueryRow(ctx, `SELECT jsonb_path_exists(v.resolved::jsonb,
		'$.blocks[*] ? (@.key == "changes").data.rows[*] ? (@.device_name == "a-online" && @.check_id == "disk" && @.change == "recovered")')
		FROM pages p JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE p.source_type = 'inspection_run' AND p.source_id = $1 AND p.current_version = 1`, second.Run.ID).Scan(&recovered)
	if err != nil || !recovered {
		t.Fatalf("live inspection snapshot did not retain the recovery: %t, %v", recovered, err)
	}
	if _, err := e.pool.Exec(ctx, `DELETE FROM pages WHERE source_type = 'inspection_run' AND source_id = $1`, first.Run.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.mod.BackfillPages(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var version int
	err = e.pool.QueryRow(ctx, `SELECT current_version FROM pages
		WHERE source_type = 'inspection_run' AND source_id = $1`, first.Run.ID).Scan(&version)
	if err != nil || version != 1 {
		t.Fatalf("historical inspection was not backfilled once: %d, %v", version, err)
	}

	var tasks struct{ Items []Task }
	e.call("GET", "/api/v1/inspections/tasks", nil, http.StatusOK, &tasks)
	if len(tasks.Items) != 1 || tasks.Items[0].LastRun == nil || tasks.Items[0].LastRun.ID != second.Run.ID {
		t.Fatalf("task list = %+v", tasks.Items)
	}
	var runs struct {
		Items []Run
		Total int
	}
	e.call("GET", fmt.Sprintf("/api/v1/inspections/tasks/%d/runs?page_size=1", task.ID), nil, http.StatusOK, &runs)
	if runs.Total != 2 || len(runs.Items) != 1 || runs.Items[0].ID != second.Run.ID {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestSchedulerStartsDueTasksOnceAtATime(t *testing.T) {
	e := newEnv(t, device(1, "web-01", "online"))
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(10), nil })
	body := func(name string, enabled bool) map[string]any {
		return map[string]any{"name": name, "checks": []map[string]any{{"id": "disk"}}, "interval_minutes": 60, "enabled": enabled}
	}
	task := e.createTask(body("due", true))
	disabled := e.createTask(body("off", false))
	ctx := context.Background()
	makeDue := func() {
		if _, err := e.pool.Exec(ctx, `UPDATE inspection_tasks SET next_run_at = now() - interval '1 minute' WHERE id = ANY($1)`, []int64{task.ID, disabled.ID}); err != nil {
			t.Fatal(err)
		}
	}
	runCount := func(id int64) (n int) {
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM inspection_runs WHERE task_id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Not yet due: nothing happens.
	if err := e.mod.tick(ctx); err != nil || runCount(task.ID) != 0 {
		t.Fatalf("early tick: %v, %d runs", err, runCount(task.ID))
	}

	makeDue()
	if err := e.mod.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if runCount(task.ID) != 1 || runCount(disabled.ID) != 0 {
		t.Fatalf("runs: due %d, disabled %d", runCount(task.ID), runCount(disabled.ID))
	}
	var trigger, status string
	var next time.Time
	if err := e.pool.QueryRow(ctx, `SELECT r.trigger, r.status, t.next_run_at FROM inspection_runs r JOIN inspection_tasks t ON t.id = r.task_id WHERE t.id = $1`, task.ID).Scan(&trigger, &status, &next); err != nil {
		t.Fatal(err)
	}
	if trigger != "schedule" || status != "queued" || time.Until(next) < 59*time.Minute {
		t.Fatalf("run %s/%s, next run at %v", trigger, status, next)
	}
	var queued int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'inspection_run'`).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("queued run jobs = %d %v", queued, err)
	}

	// Due again while that run is unfinished: no second run, and a manual one is refused too.
	makeDue()
	if err := e.mod.tick(ctx); err != nil || runCount(task.ID) != 1 {
		t.Fatalf("tick with an unfinished run: %v, %d runs", err, runCount(task.ID))
	}
	if code := e.errorCode("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusConflict); code != "inspections.already_running" {
		t.Fatalf("code = %q", code)
	}

	// Once it ends the task, still due, runs again at the next tick.
	var runID int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM inspection_runs WHERE task_id = $1`, task.ID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if err := e.run(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if got := e.detail(runID); got.Run.Status != StatusDone || got.Run.Counts.Pass != 1 {
		t.Fatalf("run = %+v", got.Run)
	}
	if err := e.mod.tick(ctx); err != nil || runCount(task.ID) != 2 {
		t.Fatalf("tick after the run ended: %v, %d runs", err, runCount(task.ID))
	}

	// Executing a run that is already done changes nothing.
	if err := e.run(ctx, runID); err != nil {
		t.Fatal(err)
	}
}

func TestFailedResultBecomesOneIncident(t *testing.T) {
	e := newEnv(t, device(1, "web-01", "online"))
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(93), nil })
	task := e.createTask(map[string]any{"name": "晨检", "interval_minutes": 60, "enabled": false,
		"checks": []map[string]any{{"id": "disk"}, {"id": "memory"}}})
	ctx := context.Background()
	runOnce := func() RunDetail {
		var run Run
		e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
		if err := e.run(ctx, run.ID); err != nil {
			t.Fatal(err)
		}
		return e.detail(run.ID)
	}
	first := runOnce()
	results := byDeviceAndCheck(first)
	failed, passed := results["web-01/disk"], results["web-01/memory"]
	if failed.Status != StatusFail || passed.Status != StatusPass {
		t.Fatalf("results = %+v", first.Results)
	}

	var out struct {
		IncidentID int64 `json:"incident_id"`
	}
	path := func(id int64) string { return fmt.Sprintf("/api/v1/inspections/results/%d/incident", id) }
	e.call("POST", path(failed.ID), nil, http.StatusOK, &out)
	if len(e.incs.calls) != 1 {
		t.Fatalf("Open called %d times", len(e.incs.calls))
	}
	in := e.incs.calls[0]
	if in.GroupKey != fmt.Sprintf("inspection:%d:1:disk", task.ID) || in.Severity != "P2" || in.Title != "inspection: web-01 disk fail" ||
		in.Labels["source"] != "inspection" || in.Labels["inspection_task"] != "晨检" || in.Labels["inspection_device"] != "web-01" ||
		in.Labels["inspection_check"] != "disk" || in.Labels["inspection_status"] != "fail" ||
		in.Description != "/ value=93 status=fail" || in.TimelineCode != TimelineInspectionResult ||
		(incidents.TimelineEntry{Code: in.TimelineCode, Params: in.TimelineParams}).Line() != "inspection task \"晨检\": web-01 disk fail" {
		t.Fatalf("NewIncident = %+v", in)
	}
	if got := e.detail(first.Run.ID).Results[0]; got.IncidentID == nil || *got.IncidentID != out.IncidentID {
		t.Fatalf("incident_id not written back: %+v", got)
	}

	// Converting again is a no-op that returns the same incident.
	var again struct {
		IncidentID int64 `json:"incident_id"`
	}
	e.call("POST", path(failed.ID), nil, http.StatusOK, &again)
	if again.IncidentID != out.IncidentID || len(e.incs.calls) != 1 || e.auditCount("inspection.incident") != 1 {
		t.Fatalf("second conversion: %+v, %d Open calls, %d audits", again, len(e.incs.calls), e.auditCount("inspection.incident"))
	}

	if code := e.errorCode("POST", path(passed.ID), nil, http.StatusConflict); code != "inspections.not_convertible" {
		t.Fatalf("code = %q", code)
	}
	if code := e.errorCode("POST", path(999999), nil, http.StatusNotFound); code != "inspections.not_found" {
		t.Fatalf("code = %q", code)
	}

	// The same finding in the next run joins the incident that is still open.
	nextFailed := byDeviceAndCheck(runOnce())["web-01/disk"]
	e.call("POST", path(nextFailed.ID), nil, http.StatusOK, &again)
	if again.IncidentID != out.IncidentID || len(e.incs.calls) != 2 {
		t.Fatalf("next run: incident %d (want %d), %d Open calls", again.IncidentID, out.IncidentID, len(e.incs.calls))
	}
}

func TestOneDevicesFailureKeepsTheOthersResults(t *testing.T) {
	// A NUL byte in the name makes the database refuse that device's rows.
	e := newEnv(t, device(1, "good", "online"), device(2, "bad", "online"))
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(10), nil })
	task := e.createTask(map[string]any{"name": "晨检", "interval_minutes": 60, "enabled": false, "checks": []map[string]any{{"id": "disk"}, {"id": "memory"}}})
	var run Run
	e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
	if err := e.mod.plan(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.devs.list[1].Name = "bad\x00name"
	if err := e.run(context.Background(), run.ID); err == nil {
		t.Fatal("a device whose results could not be stored must fail the run")
	}
	d := e.detail(run.ID)
	if d.Run.Status == StatusDone || len(d.Results) != 2 || d.Results[0].DeviceName != "good" {
		t.Fatalf("status %s, results %+v", d.Run.Status, d.Results)
	}
}

func TestClockSkewIsMeasuredByACallOfItsOwn(t *testing.T) {
	e := newEnv(t, device(1, "web-01", "online"))
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(10), nil })
	task := e.createTask(map[string]any{"name": "晨检", "interval_minutes": 60, "enabled": false, "checks": []map[string]any{{"id": "disk"}, {"id": "time"}, {"id": "memory"}}})
	var run Run
	e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
	if err := e.run(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(e.devs.asked); got != "[[time] [disk memory]]" {
		t.Fatalf("calls = %s", got)
	}
	if d := e.detail(run.ID); d.Results[2].CheckID != "time" || d.Results[2].Status != StatusPass || len(d.Results) != 3 {
		t.Fatalf("results = %+v", d.Results)
	}
}

func TestTickDeletesOldFinishedRunsInBatches(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	task := e.createTask(map[string]any{"name": "晨检", "interval_minutes": 60, "enabled": false, "checks": []map[string]any{{"id": "disk"}}})
	for i := 0; i < deleteBatch+1; i++ {
		if _, err := e.pool.Exec(ctx, `INSERT INTO inspection_runs (task_id, trigger, status, finished_at) VALUES ($1, 'manual', 'done', now() - interval '91 days')`, task.ID); err != nil {
			t.Fatal(err)
		}
	}
	var keep int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO inspection_runs (task_id, trigger, status, finished_at) VALUES ($1, 'manual', 'done', now() - interval '89 days') RETURNING id`, task.ID).Scan(&keep); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO inspection_results (run_id, device_id, check_id, status) VALUES ($1, 1, 'disk', 'pass')`, keep-1); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM inspection_runs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := e.mod.tick(ctx); err != nil || count() != 2 { // one batch gone: one old run and the recent one stay
		t.Fatalf("after the first tick: %d runs, %v", count(), err)
	}
	if err := e.mod.tick(ctx); err != nil || count() != 1 {
		t.Fatalf("after the second tick: %d runs, %v", count(), err)
	}
	var results int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM inspection_results`).Scan(&results); err != nil || results != 0 {
		t.Fatalf("results of deleted runs remain: %d %v", results, err)
	}
}

// Every device is its own job, so a run that takes longer than one queue attempt still reaches the
// last device: here each attempt has room for a few slow devices, not for all of them.
func TestSlowDevicesEachGetTheirOwnAttempt(t *testing.T) {
	const count, slow, attempt = 12, 40 * time.Millisecond, 250 * time.Millisecond
	var devs []devices.Device
	for i := 1; i <= count; i++ {
		devs = append(devs, device(int64(i), fmt.Sprintf("host-%02d", i), "online"))
	}
	e := newEnv(t, devs...)
	e.devs.setAnswer(func(int64) (any, error) { time.Sleep(slow); return edgeAnswer(10), nil })
	task := e.createTask(map[string]any{"name": "晨检", "interval_minutes": 60, "enabled": false, "checks": []map[string]any{{"id": "disk"}}})
	var run Run
	e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
	ctx := context.Background()
	if err := e.mod.plan(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := e.pool.Query(ctx, `SELECT args FROM jobs WHERE kind = 'inspection_device' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	jobArgs, err := pgx.CollectRows(rows, pgx.RowTo[deviceArgs])
	if err != nil || len(jobArgs) != count {
		t.Fatalf("%d device jobs, err %v", len(jobArgs), err)
	}
	for _, a := range jobArgs {
		attemptCtx, cancel := context.WithTimeout(ctx, attempt)
		err := e.mod.inspectOne(attemptCtx, a)
		cancel()
		if err != nil {
			t.Fatalf("device %d: %v", a.DeviceID, err)
		}
	}
	d := e.detail(run.ID)
	if d.Run.Status != StatusDone || d.Run.Counts.Pass != count || len(d.Results) != count || d.Results[count-1].DeviceName != "host-12" {
		t.Fatalf("run %+v with %d results", d.Run, len(d.Results))
	}
}

// A task edited while its run is going does not change what the rest of that run measures.
func TestARunMeasuresEveryDeviceWithTheChecksItWasPlannedWith(t *testing.T) {
	e := newEnv(t, device(1, "first", "online"), device(2, "second", "online"))
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(10), nil })
	body := map[string]any{"name": "晨检", "interval_minutes": 60, "enabled": false, "checks": []map[string]any{{"id": "disk"}, {"id": "memory"}}}
	task := e.createTask(body)
	var run Run
	e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
	ctx := context.Background()
	if err := e.mod.plan(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	body["checks"] = []map[string]any{{"id": "disk"}}
	e.call("PUT", fmt.Sprintf("/api/v1/inspections/tasks/%d", task.ID), body, http.StatusOK, &task)
	if err := e.run(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	d := e.detail(run.ID)
	results := byDeviceAndCheck(d)
	if d.Run.Status != StatusDone || len(d.Results) != 4 || results["second/memory"].Status != StatusPass {
		t.Fatalf("status %s, results %+v", d.Run.Status, d.Results)
	}
}
