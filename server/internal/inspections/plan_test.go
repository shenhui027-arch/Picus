package inspections

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"picus/internal/devices"
	"picus/internal/jobs"
)

type lockCheckingDevices struct {
	check func(context.Context)
	list  []devices.Device
}

func (d lockCheckingDevices) Devices(ctx context.Context) ([]devices.Device, error) {
	if d.check != nil {
		d.check(ctx)
	}
	return d.list, nil
}

func (d lockCheckingDevices) Call(context.Context, int64, string, any) (json.RawMessage, error) {
	return nil, nil
}

func TestPlanLoadsDevicesOutsideTransaction(t *testing.T) {
	pool := openTestPool(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue := jobs.New(pool, log)

	var taskID, runID int64
	if err := pool.QueryRow(ctx, `INSERT INTO inspection_tasks (name, interval_minutes, checks, created_by)
		VALUES ('pool-check', 60, '[]', 'admin') RETURNING id`).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO inspection_runs (task_id, trigger, status)
		VALUES ($1, 'manual', 'queued') RETURNING id`, taskID).Scan(&runID); err != nil {
		t.Fatal(err)
	}

	called := false
	m := New(pool, queue, lockCheckingDevices{
		list: []devices.Device{{ID: 1, Name: "host-1", Status: statusOnline}},
		check: func(ctx context.Context) {
			called = true
			// Verify inspection_runs row is NOT locked while Devices() runs.
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var id int64
			if err := tx.QueryRow(ctx, `SELECT id FROM inspection_runs WHERE id = $1 FOR UPDATE NOWAIT`, runID).Scan(&id); err != nil {
				t.Fatalf("Devices() was called while inspection_runs row %d was locked: %v", runID, err)
			}
		},
	}, nil, log)

	if err := m.plan(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("Devices() was not called")
	}
}
