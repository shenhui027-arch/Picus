package managed

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
	"picus/internal/secrets"
)

func TestExecuteWorkerTimeoutAndRetryPolicy(t *testing.T) {
	var w executeWorker
	if got := w.Timeout(); got != executeJobTimeout {
		t.Fatalf("Timeout() = %v, want %v", got, executeJobTimeout)
	}
	job := &jobs.Job[executeArgs]{ID: 1, Attempt: 1, MaxAttempts: executeOpts.MaxAttempts}
	busyDelay := time.Until(w.NextRetryForError(job, errTargetBusy))
	if busyDelay <= 0 || busyDelay > targetBusyRetry+time.Second {
		t.Fatalf("NextRetryForError(errTargetBusy) delay = %v, want ~%v", busyDelay, targetBusyRetry)
	}
	if got := w.NextRetryForError(job, errors.New("transient db error")); !got.IsZero() {
		t.Fatalf("NextRetryForError(transient) = %v, want zero time", got)
	}
}

func TestExecuteDoesNotBlockOnBusyTarget(t *testing.T) {
	pool := testDB(t)
	ctx := t.Context()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	box, err := secrets.New("managed-busy-test-key-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	queue := jobs.New(pool, log)

	var deviceID int64
	if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts) VALUES ('edge-busy', '{}') RETURNING id`).Scan(&deviceID); err != nil {
		t.Fatal(err)
	}
	devs := &fakeDevices{
		answer: edgeproto.ManagedWriteResult{OK: true, SHA256: "x"},
		list: []devices.Device{{
			ID: deviceID, Name: "edge-busy", Status: "online",
			Facts: edgeproto.HostFacts{
				Managed:      []edgeproto.ManagedPath{{Target: KindPrometheusRules, Path: "/etc/prometheus/rules/picus-custom.yml"}},
				Capabilities: []edgeproto.Capability{{Name: edgeproto.CapManagedPrometheusRules, Granted: true, State: edgeproto.StateOK}},
			},
		}},
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	devs.onCall = func() {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
	}

	content := "groups: []\n"
	sources := map[string]Source{
		KindPrometheusRules: SourceFuncs{
			ReadyFunc:   func(context.Context) (string, string) { return "", "" },
			ContentFunc: func(context.Context) ([]byte, error) { return []byte(content), nil },
		},
	}
	m := New(pool, queue, box, devs, func() bool { return true }, sources, log)
	var targetID int64
	if err := pool.QueryRow(ctx, `INSERT INTO managed_targets (kind, device_id, enabled, created_by, updated_by)
		VALUES ($1, $2, true, 'alice', 'alice') RETURNING id`, KindPrometheusRules, deviceID).Scan(&targetID); err != nil {
		t.Fatal(err)
	}
	alice := auth.User{ID: 1, Username: "alice", Role: "admin"}
	d1, err := m.propose(ctx, targetID, alice, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.decide(ctx, d1.ID, alice, true, "ok"); err != nil {
		t.Fatal(err)
	}
	content = "groups:\n  - name: g\n    rules: []\n"
	d2, err := m.propose(ctx, targetID, alice, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.decide(ctx, d2.ID, alice, true, "ok"); err != nil {
		t.Fatal(err)
	}

	done1 := make(chan error, 1)
	go func() {
		done1 <- m.execute(ctx, d1.ID)
	}()
	t.Cleanup(func() {
		close(release)
		<-done1
	})

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first delivery did not reach Edge call")
	}

	start := time.Now()
	err = m.execute(ctx, d2.ID)
	elapsed := time.Since(start)
	if !errors.Is(err, errTargetBusy) {
		t.Fatalf("second execute error = %v, want errTargetBusy", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("second execute blocked for %v, want non-blocking busy check", elapsed)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM managed_deliveries WHERE id = $1`, d2.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != StatusApproved {
		t.Fatalf("second delivery status = %q, want %q", status, StatusApproved)
	}
}
