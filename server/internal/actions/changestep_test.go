package actions

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
)

func fileTestChangeStep(t *testing.T, e *testEnv, user auth.User, deadline time.Time) Request {
	t.Helper()
	ctx := context.Background()
	action := "service.reload"
	params := map[string]string{"unit": "example.service"}
	steps, err := actioncatalog.ChangeSteps(action, params)
	if err != nil {
		t.Fatal(err)
	}
	var r Request
	err = pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		r, err = e.module.FileChangeStep(ctx, tx, ChangeStepProposal{
			Requester: user, Action: action, DeviceID: 3, Params: params, Steps: steps, Reason: "test",
			ExpiresAt: deadline, View: ChangeView{RunID: 9, StepID: 11, Attempt: 1, Classes: []string{actioncatalog.ClassRestart}},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func testApprovalCode(t *testing.T, err error, code string) {
	t.Helper()
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

// A change run's request may never be decided by its requester, whatever AllowSelfApproval says.
func TestChangeStepNeverSelfApproved(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.login("alice", "operator")
	e.login("bob", "operator")
	alice := auth.User{ID: 1, Username: "alice", Role: "operator"}
	bob := auth.User{ID: 2, Username: "bob", Role: "operator"}
	e.module.AllowSelfApproval(true)
	r := fileTestChangeStep(t, e, alice, time.Now().Add(time.Minute))
	if stored := e.request(r.ID); stored.Change == nil || stored.Change.RunID != 9 || stored.Source != SourceChangeRun {
		t.Fatalf("change columns: %+v", stored)
	}
	var called bool
	e.module.OnChangeApproved(func(ctx context.Context, tx pgx.Tx, req Request) error {
		inTx, err := getRequest(ctx, tx, req.ID, false)
		if err != nil {
			return err
		}
		if inTx.Status != StatusApproved || inTx.DecidedBy != bob.Username || inTx.Change.StepID != r.Change.StepID {
			t.Fatalf("approval hook's uncommitted row: %+v", inTx)
		}
		called = true
		return nil
	})
	_, err := e.module.decide(ctx, r.ID, alice, true, "", nil)
	testApprovalCode(t, err, "self_approval")
	if called || e.request(r.ID).Status != StatusPending {
		t.Fatal("self approval changed the request")
	}
	if _, err := e.module.decide(ctx, r.ID, bob, true, "", nil); err != nil || !called {
		t.Fatalf("approval by another operator: called %v, %v", called, err)
	}
	var queued int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = 'action_execute'`).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("queued %d ordinary action jobs: %v", queued, err)
	}
}

// The IM bot path (Decide) refuses change requests: console only.
func TestChangeStepConsoleOnly(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	r := fileTestChangeStep(t, e, auth.User{ID: 1, Username: "alice"}, time.Now().Add(time.Minute))
	_, err := e.module.Decide(context.Background(), r.ID, auth.User{ID: 2, Username: "bob", Role: "operator"}, true, "")
	testApprovalCode(t, err, "console_only")
	if e.request(r.ID).Status != StatusPending {
		t.Fatal("bot changed the request")
	}
}

// A ChangeOnly action cannot be filed through the general request path (POST /actions/requests, AI, workflows).
func TestProposeRefusesChangeOnly(t *testing.T) {
	e := newEnv(t)
	headers := e.login("operator", "operator")
	resp := e.expect(http.StatusBadRequest, http.MethodPost, "/api/v1/actions/requests",
		`{"action":"package.switch_version","params":{"package":"example","from_version":"1.0","to_version":"2.0"},"device_id":3,"reason":"test"}`, headers)
	if resp["code"] != "actions.change_only" {
		t.Fatalf("ordinary proposal result: %+v", resp)
	}
	var count int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM action_requests`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("change-only proposal inserted %d requests: %v", count, err)
	}
}

// ClaimChangeStep keeps the device exclusive and refuses while a terminal window is open.
func TestClaimChangeStep(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	ctx := context.Background()
	user := auth.User{ID: 1, Username: "alice"}
	newApproved := func() Request {
		t.Helper()
		r := fileTestChangeStep(t, e, user, time.Now().Add(time.Minute))
		if _, err := setDecision(ctx, testPool, r.ID, StatusApproved, "bob", 2, "Bob", "", time.Minute, nil); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := newApproved()
	blocker := newApproved()
	claim := func(id int64, want error) {
		t.Helper()
		err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
			_, err := ClaimChangeStep(ctx, tx, id)
			if !errors.Is(err, want) {
				t.Fatalf("claim request %d: want %v, got %v", id, want, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET status = 'running' WHERE id = $1`, blocker.ID); err != nil {
		t.Fatal(err)
	}
	claim(r.ID, errDeviceBusy)
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET status = 'approved', action = $2 WHERE id = $1`, blocker.ID, ActionTerminal); err != nil {
		t.Fatal(err)
	}
	claim(r.ID, ErrTerminalOpen)
	if e.request(r.ID).Status != StatusApproved {
		t.Fatal("blocked claim changed status")
	}
	if _, err := testPool.Exec(ctx, `UPDATE action_requests SET execute_by = now() - interval '1 second' WHERE id = ANY($1)`, []int64{blocker.ID, r.ID}); err != nil {
		t.Fatal(err)
	}
	claim(r.ID, errExpired)
	if e.request(r.ID).Status != StatusExpired || !slices.Contains(e.audit(), actorSystem+" action.expire "+target(r.ID)) {
		t.Fatalf("expired claim: %+v, audit %v", e.request(r.ID), e.audit())
	}
	fresh := newApproved()
	claim(fresh.ID, nil)
	if got := e.request(fresh.ID); got.Status != StatusRunning || got.StartedAt == nil ||
		!slices.Contains(e.audit(), actorSystem+" action.dispatch "+target(fresh.ID)) {
		t.Fatalf("running claim: %+v, audit %v", got, e.audit())
	}
}

// Rejected, expired and cancelled change requests reach the change hook, not the conversation hook.
func TestChangeStepEndedHook(t *testing.T) {
	e := newEnv(t)
	e.login("alice", "operator")
	e.login("bob", "operator")
	ctx := context.Background()
	user := auth.User{ID: 1, Username: "alice"}
	var got []string
	e.module.OnChangeEnded(func(_ context.Context, r Request) {
		if r.FinishedAt == nil {
			t.Errorf("%s change request %d has no finish time", r.Status, r.ID)
		}
		got = append(got, r.Status)
	})
	// The end hook also works when no general result hook has been registered.
	r := fileTestChangeStep(t, e, user, time.Now().Add(time.Minute))
	if _, err := e.module.decide(ctx, r.ID, auth.User{ID: 2, Username: "bob"}, false, "reject", nil); err != nil {
		t.Fatal(err)
	}
	e.module.OnResult(func(_ context.Context, r Request) { t.Errorf("ordinary result hook got change request %d", r.ID) })
	fileTestChangeStep(t, e, user, time.Now().Add(-time.Minute))
	if err := e.module.expireDue(ctx); err != nil {
		t.Fatal(err)
	}
	r = fileTestChangeStep(t, e, user, time.Now().Add(time.Minute))
	if _, err := e.module.cancel(ctx, r.ID, user); err != nil {
		t.Fatal(err)
	}
	if want := []string{StatusRejected, StatusExpired, StatusCancelled}; !slices.Equal(got, want) {
		t.Fatalf("ended %s, want %v", strings.Join(got, ", "), want)
	}
}
