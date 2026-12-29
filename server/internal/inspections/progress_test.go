package inspections

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/devices"
	"picus/internal/jobs"
	"picus/internal/pages"
)

// Keep the existing in-memory Edge fixtures on the same narrow interface as
// production. Large inventory tests below use the actual PostgreSQL reader.
func testTargets(list []devices.Device, ids []int64) []devices.InspectionTarget {
	var targets []devices.InspectionTarget
	for _, d := range list {
		if len(ids) == 0 || slices.Contains(ids, d.ID) {
			targets = append(targets, devices.InspectionTarget{ID: d.ID, Name: d.Name, Status: d.Status})
		}
	}
	return targets
}

func (f *fakeDevices) InspectionTargets(ctx context.Context, ids []int64) ([]devices.InspectionTarget, error) {
	list, err := f.Devices(ctx)
	return testTargets(list, ids), err
}

func (f *fakeDevices) InspectionDevice(_ context.Context, id int64) (devices.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.list {
		if d.ID == id {
			return d, nil
		}
	}
	return devices.Device{}, devices.ErrNotFound
}

func (d lockCheckingDevices) InspectionTargets(ctx context.Context, ids []int64) ([]devices.InspectionTarget, error) {
	list, err := d.Devices(ctx)
	return testTargets(list, ids), err
}

func (d lockCheckingDevices) InspectionDevice(ctx context.Context, id int64) (devices.Device, error) {
	return (&fakeDevices{list: d.list}).InspectionDevice(ctx, id)
}

func (e *testEnv) planTargets(ids ...int64) (int64, []deviceArgs) {
	e.t.Helper()
	task := e.createTask(map[string]any{"name": "巡检目标", "interval_minutes": 60, "enabled": false, "device_ids": ids,
		"checks": []map[string]any{{"id": "disk"}}})
	var run Run
	e.call("POST", fmt.Sprintf("/api/v1/inspections/tasks/%d/run", task.ID), nil, http.StatusAccepted, &run)
	if run.Progress != nil {
		e.t.Fatalf("unplanned run has progress: %+v", run.Progress)
	}
	ctx := e.t.Context()
	for range 2 {
		if err := e.mod.plan(ctx, run.ID); err != nil {
			e.t.Fatal(err)
		}
	}
	rows, err := e.pool.Query(ctx, `SELECT args FROM jobs WHERE kind = 'inspection_device'
		AND (args->>'run_id')::bigint = $1 ORDER BY id`, run.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	args, err := pgx.CollectRows(rows, pgx.RowTo[deviceArgs])
	if err != nil {
		e.t.Fatal(err)
	}
	return run.ID, args
}

// Only the device reader uses this pool. Count real returned rows, independently
// of the SQL spelling, the queue's writes and the test's own assertions.
type inventoryReads struct{ queries, rows int64 }

func (tr *inventoryReads) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (tr *inventoryReads) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.CommandTag.Select() {
		tr.queries++
		tr.rows += data.CommandTag.RowsAffected()
	}
}

func TestInspectionTargetScaleAndLastDevice(t *testing.T) {
	for _, n := range []int{2500, 4999, 5000, 5001} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			e := newEnv(t)
			ctx := t.Context()
			if _, err := e.pool.Exec(ctx, `INSERT INTO devices (name)
				SELECT 'host-' || lpad(i::text, 5, '0') FROM generate_series(1, $1::int) i`, n); err != nil {
				t.Fatal(err)
			}
			trace := &inventoryReads{}
			cfg := e.pool.Config()
			cfg.ConnConfig.Tracer = trace
			reader, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			e.mod.devs = devices.New(reader, jobs.New(reader, e.mod.log), nil, "", "", "", e.mod.log, "test")
			runID, args := e.planTargets()
			if len(args) != n || trace.rows != int64(n) || trace.queries < 2 || trace.queries > int64(n/100+1) {
				t.Fatalf("all %d: %d jobs, reads %+v", n, len(args), trace)
			}
			for i, a := range args {
				if a.RunID != runID || a.DeviceID != int64(i+1) || a.DeviceName != fmt.Sprintf("host-%05d", i+1) {
					t.Fatalf("job %d: %+v", i, a)
				}
			}
			// Run a full doubled workload, and exercise the tail job at both sides of 5000.
			work := args
			if n == 4999 || n == 5001 {
				work = args[n-1:]
			}
			for _, a := range work {
				if err := e.mod.inspectOne(ctx, a); err != nil {
					t.Fatal(err)
				}
			}
			if trace.rows != int64(n+len(work)) {
				t.Fatalf("expected one extra inventory row per job, got %+v", trace)
			}
			t.Logf("devices=%d jobs_executed=%d inventory_queries=%d inventory_rows_returned=%d", n, len(work), trace.queries, trace.rows)
			d := e.detail(runID)
			want := DeviceProgress{Requested: n, Completed: len(work), Skipped: len(work)}
			if d.Run.Progress == nil || *d.Run.Progress != want || len(d.Results) != len(work) ||
				d.Results[len(work)-1].DeviceID != int64(n) || (d.Run.Status == StatusDone) != (len(work) == n) {
				t.Fatalf("all: status=%s progress=%+v results=%d", d.Run.Status, d.Run.Progress, len(d.Results))
			}
			*trace = inventoryReads{}
			selectedID, selected := e.planTargets(int64(n))
			if len(selected) != 1 || selected[0].DeviceID != int64(n) || selected[0].DeviceName != args[n-1].DeviceName {
				t.Fatalf("last device jobs: %+v", selected)
			}
			if err := e.mod.inspectOne(ctx, selected[0]); err != nil {
				t.Fatal(err)
			}
			last := e.detail(selectedID)
			if trace.rows != 2 || trace.queries != 2 || last.Run.Status != StatusDone ||
				len(last.Results) != 1 || last.Results[0].DeviceID != int64(n) {
				t.Fatalf("last device: reads=%+v run=%+v results=%+v", trace, last.Run, last.Results)
			}
		})
	}
}

func TestInspectionDeviceProgressSurvivesRedelivery(t *testing.T) {
	e := newEnv(t, device(1, "critical", "online"), device(2, "removed", "online"),
		device(3, "offline", "offline"), device(4, "error", "online"), device(5, "gone", "online"))
	e.devs.setAnswer(func(id int64) (any, error) {
		if id == 1 {
			return edgeAnswer(96), nil
		}
		return nil, errors.New("read failed")
	})
	// Device 5 disappeared before planning, device 2 after its job was queued.
	e.devs.list = e.devs.list[:4]
	runID, args := e.planTargets(1, 2, 3, 4, 5)
	if len(args) != 4 {
		t.Fatalf("planned devices: %+v", args)
	}
	e.devs.list = slices.Delete(e.devs.list, 1, 2)
	ctx := t.Context()
	for range 2 {
		if err := e.mod.inspectOne(ctx, args[0]); err != nil {
			t.Fatal(err)
		}
	}
	// A delivery that was already measuring when the winner committed cannot
	// overwrite its result. An unplanned device cannot advance the run either.
	if err := e.mod.recordDevice(ctx, args[0], "failed", nil); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.inspectOne(ctx, deviceArgs{RunID: runID, DeviceID: 99}); err != nil {
		t.Fatal(err)
	}
	d := e.detail(runID)
	want := DeviceProgress{Requested: 5, Completed: 2, Covered: 1, Skipped: 1}
	if d.Run.Progress == nil || *d.Run.Progress != want || len(e.devs.asked) != 1 || len(d.Results) != 1 || d.Results[0].Status != StatusFail {
		t.Fatalf("after duplicate: progress=%+v calls=%d results=%+v", d.Run.Progress, len(e.devs.asked), d.Results)
	}
	for _, a := range args[1:] {
		if err := e.mod.inspectOne(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	d = e.detail(runID)
	want = DeviceProgress{Requested: 5, Completed: 5, Covered: 1, Skipped: 3, Failed: 1}
	if d.Run.Status != StatusDone || d.Run.Progress == nil || *d.Run.Progress != want ||
		d.Run.Counts != (Counts{Fail: 1, NoData: 2}) || len(d.Results) != 3 {
		t.Fatalf("finished: run=%+v progress=%+v results=%+v", d.Run, d.Run.Progress, d.Results)
	}
}

func TestInspectionExhaustionDoesNotCancelOtherTargets(t *testing.T) {
	e := newEnv(t, device(1, "broken", "online"), device(2, "good", "online"))
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(10), nil })
	runID, args := e.planTargets()
	e.devs.list[0].Name = "bad\x00name"
	job := &jobs.Job[deviceArgs]{Args: args[0], Attempt: runAttempts, MaxAttempts: runAttempts}
	if err := (deviceWorker{e.mod}).Work(t.Context(), job); err == nil {
		t.Fatal("expected a write failure")
	}
	if err := e.mod.inspectOne(t.Context(), args[1]); err != nil {
		t.Fatal(err)
	}
	d := e.detail(runID)
	want := DeviceProgress{Requested: 2, Completed: 2, Covered: 1, Failed: 1}
	if d.Run.Status != "failed" || d.Run.Progress == nil || *d.Run.Progress != want ||
		len(d.Results) != 1 || d.Results[0].DeviceName != "good" {
		t.Fatalf("run=%+v progress=%+v results=%+v", d.Run, d.Run.Progress, d.Results)
	}
}

func TestInspectionStalenessTracksLastProgress(t *testing.T) {
	e := newEnv(t, device(1, "done", "offline"), device(2, "lost", "offline"))
	runID, args := e.planTargets()
	ctx := t.Context()
	if _, err := e.pool.Exec(ctx, `UPDATE inspection_runs SET created_at = now() - interval '2 hours',
		started_at = now() - interval '2 hours' WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.inspectOne(ctx, args[0]); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.detail(runID).Run.Status; got != "running" {
		t.Fatalf("active long run ended as %s", got)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE inspection_runs SET progress_at = now() - interval '2 hours' WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.inspectOne(ctx, args[1]); err != nil {
		t.Fatal(err)
	}
	d := e.detail(runID)
	want := DeviceProgress{Requested: 2, Completed: 2, Skipped: 1, Failed: 1}
	if d.Run.Status != "failed" || d.Run.Progress == nil || *d.Run.Progress != want ||
		d.Run.Counts != (Counts{NoData: 1}) || len(d.Results) != 1 || d.Results[0].Status != StatusNoData {
		t.Fatalf("expired run=%+v progress=%+v results=%+v", d.Run, d.Run.Progress, d.Results)
	}
	stats, err := e.mod.loadStats(ctx, d.Run.CreatedAt, time.UTC, 14)
	if err != nil {
		t.Fatal(err)
	}
	if day := stats.Daily[len(stats.Daily)-1]; day.NoData != 1 || day.Runs != 1 || day.FailedRuns != 1 {
		t.Fatalf("expired run daily stats: %+v", day)
	}
}

func TestInspectionPageCannotPassWithMissingTarget(t *testing.T) {
	e := newEnv(t, device(1, "good", "online"), device(2, "gone", "online"))
	e.mod.SetPages(pages.New(e.pool, e.mod.log, 180, 20))
	e.devs.list = e.devs.list[:1]
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(10), nil })
	runID, args := e.planTargets(1, 2)
	if len(args) != 1 {
		t.Fatalf("planned devices: %+v", args)
	}
	if err := e.mod.inspectOne(t.Context(), args[0]); err != nil {
		t.Fatal(err)
	}
	var summary string
	err := e.pool.QueryRow(t.Context(), `SELECT v.resolved->'header'->>'summary_key'
		FROM pages p JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE p.source_type = 'inspection_run' AND p.source_id = $1`, runID).Scan(&summary)
	if err != nil || summary != "pages.inspection.partial" {
		t.Fatalf("summary=%q err=%v", summary, err)
	}
}
