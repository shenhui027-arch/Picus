package actions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
)

type actionOpTestDevices struct {
	*fakeDevices
	call func(string, any) (json.RawMessage, error)
}

func (d actionOpTestDevices) Call(_ context.Context, deviceID int64, method string, params any) (json.RawMessage, error) {
	if deviceID != 3 {
		return nil, errors.New("wrong device")
	}
	return d.call(method, params)
}

func approvedActionOp(t *testing.T) (*testEnv, string) {
	t.Helper()
	e := newEnv(t)
	alice := e.login("alice", "operator")
	carol := e.login("carol", "operator")
	e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, alice)
	e.expect(http.StatusOK, "POST", "/api/v1/approvals/1/approve", `{}`, carol)
	var opID string
	if err := testPool.QueryRow(t.Context(), `SELECT op_id FROM action_requests WHERE id = 1`).Scan(&opID); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(edgeproto.OpIDPattern).MatchString(opID) {
		t.Fatalf("operation id = %q", opID)
	}
	return e, opID
}

func TestRecoverInterruptedAction(t *testing.T) {
	for _, tc := range []struct {
		name, state, status, code string
		result                    *edgeproto.ActionResult
		err                       error
	}{
		{name: "finished", state: edgeproto.ActionOpFinished, status: StatusSucceeded, result: &edgeproto.ActionResult{Output: "recorded output"}},
		{name: "not seen", state: edgeproto.ActionOpNotSeen, status: StatusFailed, code: reasonNotDispatched},
		{name: "running", state: edgeproto.ActionOpRunning, status: StatusUnknown, code: reasonInterrupted},
		{name: "query failed", status: StatusUnknown, code: reasonInterrupted, err: devices.ErrDisconnected},
		{name: "offline", status: StatusUnknown, code: reasonInterrupted, err: devices.ErrNotConnected},
		{name: "old Edge", status: StatusUnknown, code: reasonInterrupted, err: devices.ErrEdgeOutdated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, opID := approvedActionOp(t)
			ctx := t.Context()
			var age time.Duration
			if tc.state == edgeproto.ActionOpNotSeen {
				age = dispatchWindow + time.Second
			}
			if _, err := testPool.Exec(ctx, `UPDATE action_requests SET status = 'running',
				started_at = now() - make_interval(secs => $1) WHERE id = 1`, age.Seconds()); err != nil {
				t.Fatal(err)
			}
			calls := 0
			e.module.devs = actionOpTestDevices{e.devs, func(method string, params any) (json.RawMessage, error) {
				calls++
				p, ok := params.(edgeproto.ActionOpParams)
				if method != edgeproto.MethodActionOp || !ok || p.OpID != opID {
					t.Fatalf("dispatch on recovery: %s %+v", method, params)
				}
				if tc.err != nil {
					return nil, tc.err
				}
				return json.Marshal(edgeproto.ActionOpResult{State: tc.state, Result: tc.result})
			}}
			for range 2 {
				if err := e.module.execute(ctx, 1); err != nil {
					t.Fatal(err)
				}
			}
			r := e.request(1)
			if calls != 1 || r.Status != tc.status || r.ErrorCode != tc.code || r.FinishedAt == nil ||
				tc.result != nil && (r.Output != tc.result.Output || r.ExitCode == nil || *r.ExitCode != tc.result.ExitCode) {
				t.Fatalf("calls = %d, recorded %+v, want %s / %s", calls, r, tc.status, tc.code)
			}
		})
	}
}

func TestNotSeenDispatchWindow(t *testing.T) {
	started := time.Now()
	m := &Module{devs: actionOpTestDevices{call: func(method string, _ any) (json.RawMessage, error) {
		if method != edgeproto.MethodActionOp {
			t.Fatalf("recovery sent %s", method)
		}
		return json.Marshal(edgeproto.ActionOpResult{State: edgeproto.ActionOpNotSeen})
	}}}
	for _, tc := range []struct {
		name, wantStatus, wantCode string
		started                    *time.Time
		windowElapsed              bool
		wantErr                    error
	}{
		{name: "within window", started: &started, wantErr: errActionDispatchPending},
		{name: "past window", started: &started, windowElapsed: true, wantStatus: StatusFailed, wantCode: reasonNotDispatched},
		{name: "no start time", wantStatus: StatusUnknown, wantCode: reasonInterrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.recoverAction(t.Context(), Request{DeviceID: 3, StartedAt: tc.started, dispatchWindowElapsed: tc.windowElapsed})
			if !errors.Is(err, tc.wantErr) || got.status != tc.wantStatus || got.errorCode != tc.wantCode {
				t.Fatalf("recovery = %+v, %v, want %s / %s / %v", got, err, tc.wantStatus, tc.wantCode, tc.wantErr)
			}
		})
	}
}

func TestNotSeenWhileDispatchPendingKeepsRecoveryQueued(t *testing.T) {
	e, opID := approvedActionOp(t)
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET status = 'running', started_at = now() WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	e.module.devs = actionOpTestDevices{e.devs, func(method string, params any) (json.RawMessage, error) {
		p, ok := params.(edgeproto.ActionOpParams)
		if method != edgeproto.MethodActionOp || !ok || p.OpID != opID {
			t.Fatalf("recovery sent %s %+v", method, params)
		}
		return json.Marshal(edgeproto.ActionOpResult{State: edgeproto.ActionOpNotSeen})
	}}
	worker := executeWorker{e.module}
	job := &jobs.Job[executeArgs]{Attempt: 1, MaxAttempts: 2, Args: executeArgs{RequestID: 1}}
	if err := worker.Work(ctx, job); !errors.Is(err, errActionDispatchPending) {
		t.Fatalf("within-window recovery error = %v", err)
	}
	var originalID int64
	var beforeRetry time.Time
	if err := testPool.QueryRow(ctx, `SELECT id, clock_timestamp() FROM jobs WHERE kind = 'action_execute'`).Scan(&originalID, &beforeRetry); err != nil {
		t.Fatal(err)
	}
	job.Attempt = job.MaxAttempts
	if err := worker.Work(ctx, job); err != nil {
		t.Fatalf("last attempt failed to schedule recovery: %v", err)
	}
	if got := e.request(1); got.Status != StatusRunning || got.ErrorCode != "" || got.FinishedAt != nil {
		t.Fatalf("pending dispatch was finalized: %+v", got)
	}
	var requestID string
	var retryAt time.Time
	if err := testPool.QueryRow(ctx, `SELECT args->>'request_id', run_at FROM jobs
		WHERE kind = 'action_execute' AND id > $1`, originalID).Scan(&requestID, &retryAt); err != nil || requestID != "1" || !retryAt.After(beforeRetry) {
		t.Fatalf("next receipt check = %q at %v, %v", requestID, retryAt, err)
	}
}

func TestRestoredApprovalReplaysActionReceipt(t *testing.T) {
	e, opID := approvedActionOp(t)
	ctx := t.Context()
	runs, calls := 0, 0
	ledger := make(map[string]edgeproto.ActionResult)
	e.module.devs = actionOpTestDevices{e.devs, func(method string, params any) (json.RawMessage, error) {
		calls++
		p, ok := params.(edgeproto.ActionRunParams)
		if method != edgeproto.MethodActionRun || !ok || p.OpID != opID {
			t.Fatalf("unexpected dispatch: %s %+v", method, params)
		}
		r, found := ledger[p.OpID]
		if !found {
			runs++
			r = edgeproto.ActionResult{Output: "ran once"}
			ledger[p.OpID] = r
		}
		r.Replayed = found
		return json.Marshal(r)
	}}
	if err := e.module.execute(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := e.request(1); got.Status != StatusSucceeded || got.Output != "ran once" {
		t.Fatalf("first execution = %+v", got)
	}
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET status = 'approved', output = '', exit_code = NULL, started_at = NULL,
		finished_at = NULL, execute_by = now() + interval '1 minute' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := e.module.execute(ctx, 1); err != nil {
		t.Fatal(err)
	}
	got := e.request(1)
	if calls != 2 || runs != 1 || got.Status != StatusSucceeded || got.Output != "ran once" || e.auditDetailOf("action.result")["replayed"] != true {
		t.Fatalf("calls = %d, runs = %d, replayed execution = %+v", calls, runs, got)
	}
}
