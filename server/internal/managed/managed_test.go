package managed

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
	"picus/internal/secrets"
	"picus/internal/testdb"
)

var testDatabase = testdb.NewTemplate("managed")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

func testDB(t *testing.T) *pgxpool.Pool { return testDatabase.Pool(t) }

func managedAdmin(t *testing.T, pool *pgxpool.Pool, name string) auth.User {
	t.Helper()
	user := auth.User{Username: name, Role: "admin"}
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (username, password_hash, role)
		VALUES ($1, 'unused', 'admin') RETURNING id`, name).Scan(&user.ID); err != nil {
		t.Fatal(err)
	}
	return user
}

func latestReconcileJob(t *testing.T, pool *pgxpool.Pool, targetID int64) *jobs.Job[reconcileArgs] {
	t.Helper()
	var job jobs.Job[reconcileArgs]
	if err := pool.QueryRow(t.Context(), `SELECT id, args FROM jobs WHERE kind = 'managed_reconcile'
		AND (args->>'target_id')::bigint = $1 ORDER BY id DESC LIMIT 1`, targetID).Scan(&job.ID, &job.Args); err != nil {
		t.Fatal(err)
	}
	return &job
}

type fakeDevices struct {
	list   []devices.Device
	writes []edgeproto.ManagedWriteParams
	answer edgeproto.ManagedWriteResult
	err    error // returned by Call instead of answer when set
	onCall func()
}

func (f *fakeDevices) Devices(context.Context) ([]devices.Device, error) { return f.list, nil }
func (f *fakeDevices) Call(_ context.Context, _ int64, method string, params any) (json.RawMessage, error) {
	if method != edgeproto.MethodManagedWrite {
		return nil, errors.New("unexpected method " + method)
	}
	f.writes = append(f.writes, params.(edgeproto.ManagedWriteParams))
	if f.onCall != nil {
		f.onCall()
	}
	if f.err != nil {
		return nil, f.err
	}
	return json.Marshal(f.answer)
}

// A saved change becomes a pending delivery that its proposer cannot approve; another admin's
// approval writes it through the Edge; the same content is not proposed again; an auto-approved
// target skips the person. The file, which holds the webhook token, never reaches the audit log.
func TestDeliveryApprovalAndExecution(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	var managedEdge, withoutCapability int64
	for name, id := range map[string]*int64{"am-01": &managedEdge, "am-unreported": &withoutCapability} {
		if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts) VALUES ($1, '{}') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	devs := &fakeDevices{answer: edgeproto.ManagedWriteResult{OK: true, SHA256: "x", PreviousSHA256: "prev"}, list: []devices.Device{
		{ID: managedEdge, Name: "am-01", Status: "online", Facts: edgeproto.HostFacts{
			Managed:      []edgeproto.ManagedPath{{Target: edgeproto.ManagedAlertmanager, Path: "/etc/alertmanager/alertmanager.yml"}},
			Capabilities: []edgeproto.Capability{{Name: edgeproto.CapManagedAlertmanager, Granted: true, State: edgeproto.StateOK}},
		}},
		{ID: withoutCapability, Name: "am-unreported", Status: "online"},
	}}
	content := "route: {receiver: picus}\n# credentials: s3cret-token\n"
	var sourceContent atomic.Value
	sourceContent.Store(content)
	source := SourceFuncs{
		ReadyFunc:   func(context.Context) (string, string) { return "", "" },
		ContentFunc: func(context.Context) ([]byte, error) { return []byte(sourceContent.Load().(string)), nil },
	}
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var selfApproval atomic.Bool
	queue := jobs.New(pool, log)
	m := New(pool, queue, box, devs, selfApproval.Load, map[string]Source{KindAlertmanager: source}, log)
	approvals := actions.New(pool, queue, devs, nil, log)
	approvals.UseManagedDecisions(m.DecideApproval)
	alice := managedAdmin(t, pool, "alice")
	bob := managedAdmin(t, pool, "bob")
	operator := auth.User{Username: "operator", Role: "operator"}

	var refusal *Error
	if _, err := m.createTarget(ctx, KindAlertmanager, withoutCapability, false, alice); !errors.As(err, &refusal) || refusal.Code != "managed.capability_missing" {
		t.Fatalf("device without the capability accepted as target: %v", err)
	}
	if _, err := m.createTarget(ctx, KindAlertmanager, managedEdge, true, alice); !errors.As(err, &refusal) ||
		refusal.Status != http.StatusForbidden || refusal.Code != "managed.auto_approve_forbidden" {
		t.Fatalf("created auto-approved target while self-approval disabled: %v", err)
	}
	target, err := m.createTarget(ctx, KindAlertmanager, managedEdge, false, alice)
	if err != nil {
		t.Fatal(err)
	}

	waitForChange := func(actor, want string, afterID int64) int64 {
		t.Helper()
		if err := m.Changed(ctx, KindAlertmanager, actor); err != nil {
			t.Fatal(err)
		}
		if err := (reconcileWorker{m}).Work(ctx, latestReconcileJob(t, pool, target.ID)); err != nil {
			t.Fatal(err)
		}
		var id int64
		var requestedBy, status string
		var hasContent bool
		err := pool.QueryRow(ctx, `SELECT id, requested_by, status, sealed IS NOT NULL FROM managed_deliveries
			WHERE target_id = $1 AND id > $2 AND "trigger" = 'change' ORDER BY id DESC LIMIT 1`, target.ID, afterID).
			Scan(&id, &requestedBy, &status, &hasContent)
		if err != nil || requestedBy != want || status != StatusPending || !hasContent {
			t.Fatalf("delivery %d: requester = %q, status = %q, sealed present = %v (%v)", id, requestedBy, status, hasContent, err)
		}
		return id
	}
	firstID := waitForChange("alice", "alice", 0)
	if _, err := m.decide(ctx, firstID, alice, true, ""); !errors.As(err, &refusal) || refusal.Code != "managed.self_approval" {
		t.Fatalf("proposer approved own delivery: %v", err)
	}
	items, total, err := approvals.Awaiting(ctx, bob, 10)
	if err != nil || total != 1 || len(items) != 1 || items[0].Source != actions.SourceManaged || items[0].Action != "managed.alertmanager" || !items[0].ExpiresAt.IsZero() ||
		items[0].RequestedByID == nil || *items[0].RequestedByID != alice.ID {
		t.Fatalf("managed approval in administrator's to-do list: %+v, total %d: %v", items, total, err)
	}
	approvalID := items[0].ID
	var actionRefusal *actions.Error
	if _, total, err := approvals.Awaiting(ctx, operator, 0); err != nil || total != 0 {
		t.Fatalf("operator's to-do count %d: %v", total, err)
	}
	if err := m.DecideApproval(ctx, approvalID, operator, true, ""); !errors.As(err, &actionRefusal) || actionRefusal.Code != "forbidden" {
		t.Fatalf("operator approved managed delivery: %v", err)
	}
	if _, err := approvals.Decide(ctx, approvalID, alice, true, ""); !errors.As(err, &actionRefusal) || actionRefusal.Code != "self_approval" {
		t.Fatalf("proposer approved from the approval center: %v", err)
	}
	// Even if the name changes, both the list and the write path recognize the requester by ID.
	renamed := alice
	renamed.Username = "renamed-alice"
	if _, err := pool.Exec(ctx, `UPDATE users SET username = $1 WHERE id = $2`, renamed.Username, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, total, err := approvals.Awaiting(ctx, renamed, 0); err != nil || total != 0 {
		t.Fatalf("managed approval in renamed requester's to-do list: %d: %v", total, err)
	}
	if _, err := approvals.Decide(ctx, approvalID, renamed, true, ""); !errors.As(err, &actionRefusal) || actionRefusal.Code != "self_approval" {
		t.Fatalf("proposer approved with a changed username: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET username = $1 WHERE id = $2`, alice.Username, alice.ID); err != nil {
		t.Fatal(err)
	}
	result, err := approvals.Decide(ctx, approvalID, bob, true, "")
	if err != nil || result.Status != actions.StatusApproved || result.DecidedBy != bob.Username {
		t.Fatalf("managed approval decision %+v: %v", result, err)
	}
	if strings.Contains(string(mustJSON(t, result)), "s3cret") {
		t.Fatal("managed content exposed by the approval center")
	}
	if err := m.execute(ctx, firstID); err != nil {
		t.Fatal(err)
	}
	if len(devs.writes) != 1 || devs.writes[0].Content != content || devs.writes[0].Target != edgeproto.ManagedAlertmanager {
		t.Fatalf("Edge got %+v", devs.writes)
	}
	var status, previous string
	var cleared bool
	if err := pool.QueryRow(ctx, `SELECT status, previous_sha256, sealed IS NULL FROM managed_deliveries WHERE id = $1`, firstID).
		Scan(&status, &previous, &cleared); err != nil || status != StatusApplied || previous != "prev" || !cleared {
		t.Fatalf("delivery %s %s, sealed cleared = %v (%v)", status, previous, cleared, err)
	}
	recent, err := approvals.Executed(ctx, time.Now().Add(-time.Hour), 10)
	if err != nil || len(recent) != 1 || recent[0].ID != approvalID || recent[0].Status != actions.StatusSucceeded || recent[0].DecidedAt == nil {
		t.Fatalf("managed approval missing after execution: %+v: %v", recent, err)
	}
	if again, err := m.propose(ctx, target.ID, alice, false); err != nil || again.ID != 0 {
		t.Fatalf("unchanged content proposed again: %+v (%v)", again, err)
	}

	auto := true
	if _, err := m.updateTarget(ctx, target.ID, &auto, nil, alice); !errors.As(err, &refusal) ||
		refusal.Status != http.StatusForbidden || refusal.Code != "managed.auto_approve_forbidden" {
		t.Fatalf("enabled auto-approval while self-approval disabled: %v", err)
	}
	selfApproval.Store(true)
	if _, err := m.updateTarget(ctx, target.ID, &auto, nil, alice); err != nil {
		t.Fatal(err)
	}
	content = "route: {receiver: picus, group_wait: 30s}\n# credentials: s3cret-token\n"
	sourceContent.Store(content)
	second, err := m.propose(ctx, target.ID, alice, false)
	if err != nil || second.Status != StatusApproved || !second.AutoApproved {
		t.Fatalf("auto-approved proposal %+v (%v)", second, err)
	}

	var leaked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action LIKE 'managed.%' AND detail::text LIKE '%s3cret%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("content in the audit log: %d (%v)", leaked, err)
	}
	var auditActions string
	if err := pool.QueryRow(ctx, `SELECT string_agg(action, ',' ORDER BY id) FROM audit_log WHERE action LIKE 'managed.delivery.%'`).Scan(&auditActions); err != nil {
		t.Fatal(err)
	}
	if want := "managed.delivery.propose,managed.delivery.approve,managed.delivery.apply,managed.delivery.propose,managed.delivery.approve"; auditActions != want {
		t.Fatalf("audit %s", auditActions)
	}
	if strings.Contains(string(mustJSON(t, second)), "s3cret") {
		t.Fatal("content in the API answer")
	}

	if _, err := pool.Exec(ctx, `UPDATE managed_deliveries SET sealed = NULL WHERE id = $1`, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.execute(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	var code string
	if err := pool.QueryRow(ctx, `SELECT status, result_code FROM managed_deliveries WHERE id = $1`, second.ID).
		Scan(&status, &code); err != nil || status != StatusFailed || code != "content_missing" || len(devs.writes) != 1 {
		t.Fatalf("missing content: status = %q, code = %q, Edge calls = %d (%v)", status, code, len(devs.writes), err)
	}

	selfApproval.Store(false)
	sourceContent.Store("route: {receiver: picus, group_wait: 45s}\n")
	waitForChange("", "system", second.ID)
	auto = false
	if updated, err := m.updateTarget(ctx, target.ID, &auto, nil, alice); err != nil || updated.AutoApprove {
		t.Fatalf("could not disable auto-approval: %+v (%v)", updated, err)
	}

	// Invalidate both a queued delivery Bob approved and an earlier change
	// that would otherwise create an automatically approved delivery for him.
	queued := waitForChange("alice", "alice", second.ID)
	if _, err := m.decide(ctx, queued, bob, true, "reviewed"); err != nil {
		t.Fatal(err)
	}
	auto = true
	selfApproval.Store(true)
	if _, err := m.updateTarget(ctx, target.ID, &auto, nil, alice); err != nil {
		t.Fatal(err)
	}
	sourceContent.Store("route: {receiver: picus, group_wait: 55s}\n")
	if err := m.Changed(ctx, KindAlertmanager, bob.Username); err != nil {
		t.Fatal(err)
	}
	stale := latestReconcileJob(t, pool, target.ID)
	service := auth.NewService(pool)
	service.OnDelegationRevoked(WithdrawDeliveriesOf)
	for _, role := range []string{"operator", "admin"} {
		if _, err := service.UpdateUser(ctx, alice, bob.ID, auth.UserChange{Role: &role}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.execute(ctx, queued); err != nil {
		t.Fatal(err)
	}
	if err := (reconcileWorker{m}).Work(ctx, stale); err != nil {
		t.Fatal(err)
	}
	var cancelled, newer, audited int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE id = $1 AND status = 'cancelled'
			AND result_code = 'user_revoked' AND sealed IS NULL AND decided_by = 'bob'),
		count(*) FILTER (WHERE id > $1), (SELECT count(*) FROM audit_log
			WHERE action = 'managed.delivery.cancel' AND detail->>'reason' = 'user_revoked')
		FROM managed_deliveries`, queued).Scan(&cancelled, &newer, &audited); err != nil ||
		cancelled != 1 || newer != 0 || audited != 2 || len(devs.writes) != 1 {
		t.Fatalf("revocation cancelled=%d newer=%d audits=%d writes=%d err=%v", cancelled, newer, audited, len(devs.writes), err)
	}
	if err := m.Changed(ctx, KindAlertmanager, bob.Username); err != nil {
		t.Fatal(err)
	}
	if err := (reconcileWorker{m}).Work(ctx, latestReconcileJob(t, pool, target.ID)); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM managed_deliveries WHERE id > $1 AND status = 'approved'
		AND auto_approved AND requested_by = 'bob'`, queued).Scan(&newer); err != nil || newer != 1 {
		t.Fatalf("fresh grant produced %d approvals: %v", newer, err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReconcileOnlyCurrentDesiredVersion(t *testing.T) {
	for _, auto := range []bool{false, true} {
		name := "manual approval"
		if auto {
			name = "auto approval"
		}
		t.Run(name, func(t *testing.T) {
			pool := testDB(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var edgeID int64
			if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts) VALUES ('prometheus', '{}') RETURNING id`).Scan(&edgeID); err != nil {
				t.Fatal(err)
			}
			devs := &fakeDevices{answer: edgeproto.ManagedWriteResult{OK: true}, list: []devices.Device{{ID: edgeID, Name: "prometheus", Status: "online",
				Facts: edgeproto.HostFacts{Capabilities: []edgeproto.Capability{{Name: edgeproto.CapManagedPrometheusRules, Granted: true, State: edgeproto.StateOK}}}}}}
			box, err := secrets.New("test-master-key-test-master-key-00")
			if err != nil {
				t.Fatal(err)
			}
			var content atomic.Value
			content.Store("old rules")
			entered, release := make(chan struct{}), make(chan struct{})
			source := SourceFuncs{
				ReadyFunc: func(context.Context) (string, string) { return "", "" },
				ContentFunc: func(ctx context.Context) ([]byte, error) {
					value := content.Load().(string)
					if value == "old rules" {
						close(entered)
						select {
						case <-release:
						case <-ctx.Done():
							return nil, ctx.Err()
						}
					}
					return []byte(value), nil
				},
			}
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			newModule := func() *Module {
				return New(pool, jobs.New(pool, log), box, devs, func() bool { return true }, map[string]Source{KindPrometheusRules: source}, log)
			}
			m := newModule()
			target, err := m.createTarget(ctx, KindPrometheusRules, edgeID, auto, auth.User{Username: "editor", Role: "admin"})
			if err != nil {
				t.Fatal(err)
			}
			record := `INSERT INTO catalog_versions (category, entry_key, version, op, source, layer, actor)
				VALUES ('alert-rules', 'example', $1, 'update', 'ui', 'ui', $2)`
			if _, err := pool.Exec(ctx, record, 1, "earlier"); err != nil {
				t.Fatal(err)
			}
			first := latestReconcileJob(t, pool, target.ID)
			rollback := errors.New("configuration save failed")
			if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, record, 2, "rolled-back"); err != nil {
					return err
				}
				return rollback
			}); !errors.Is(err, rollback) {
				t.Fatal(err)
			}
			if job := latestReconcileJob(t, pool, target.ID); job.Args.Version != 1 || job.ID != first.ID {
				t.Fatalf("rolled-back save changed durable work: %+v", job)
			}

			done := make(chan error, 1)
			go func() { done <- (reconcileWorker{m}).Work(ctx, first) }()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("older job exited before obtaining its content: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			content.Store("new rules")
			if _, err := pool.Exec(ctx, record, 2, "later"); err != nil {
				t.Fatal(err)
			}
			// A new module has only the persisted job and the current configuration.
			restarted := newModule()
			latest := latestReconcileJob(t, pool, target.ID)
			for _, job := range []*jobs.Job[reconcileArgs]{latest, first, latest} {
				if err := (reconcileWorker{restarted}).Work(ctx, job); err != nil {
					t.Fatal(err)
				}
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			var count, id, version int64
			var status, actor string
			if err := pool.QueryRow(ctx, `SELECT count(*) OVER (), id, desired_version, status, requested_by
				FROM managed_deliveries WHERE target_id = $1 ORDER BY id DESC LIMIT 1`, target.ID).
				Scan(&count, &id, &version, &status, &actor); err != nil || count != 1 || version != 2 || actor != "later" {
				t.Fatalf("deliveries=%d id=%d version=%d status=%s actor=%s (%v)", count, id, version, status, actor, err)
			}
			if !auto && status != StatusPending || auto && status != StatusApproved {
				t.Fatalf("approval state = %q for auto approval %v", status, auto)
			}
			if auto {
				if err := restarted.execute(ctx, id); err != nil || len(devs.writes) != 1 || devs.writes[0].Content != "new rules" {
					t.Fatalf("Edge writes = %+v (%v)", devs.writes, err)
				}
			}
		})
	}
}

func TestStaleManagedApprovalIsSuperseded(t *testing.T) {
	for _, tc := range []struct {
		name, readyCode string
		generationFails bool
		decide          bool
	}{
		{name: "source not ready", readyCode: "not_external"},
		{name: "generation fails on last attempt", generationFails: true},
		{name: "reviewer decides before reconciliation", decide: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := testDB(t)
			ctx := t.Context()
			var deviceID, targetID int64
			if err := pool.QueryRow(ctx, `INSERT INTO devices (name) VALUES ('managed') RETURNING id`).Scan(&deviceID); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, `INSERT INTO managed_targets (kind, device_id, created_by, updated_by, desired_version)
				VALUES ($1, $2, 'editor', 'editor', 2) RETURNING id`, KindAlertmanager, deviceID).Scan(&targetID); err != nil {
				t.Fatal(err)
			}
			pending := func(version int64) (id, approvalID int64) {
				t.Helper()
				if err := pool.QueryRow(ctx, `INSERT INTO managed_deliveries
					(target_id, sha256, size, sealed, status, "trigger", requested_by, desired_version)
					VALUES ($1, 'digest', 1, decode('01', 'hex'), 'pending', 'change', 'editor', $2) RETURNING id, approval_id`,
					targetID, version).Scan(&id, &approvalID); err != nil {
					t.Fatal(err)
				}
				return id, approvalID
			}
			old, approvalID := pending(1)
			current, _ := pending(2)
			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			m := New(pool, jobs.New(pool, log), nil, nil, func() bool { return false }, map[string]Source{
				KindAlertmanager: SourceFuncs{
					ReadyFunc: func(context.Context) (string, string) { return tc.readyCode, "source is not ready" },
					ContentFunc: func(context.Context) ([]byte, error) {
						return nil, errors.New("source failed to generate content")
					},
				},
			}, log)
			if tc.decide {
				reviewer := managedAdmin(t, pool, "reviewer")
				for range 2 {
					var conflict *actions.Error
					err := m.DecideApproval(ctx, approvalID, reviewer, true, "")
					if !errors.As(err, &conflict) || conflict.Code != "config_changed" || conflict.Status != http.StatusConflict {
						t.Fatalf("decision on obsolete version: %v", err)
					}
				}
			} else {
				job := &jobs.Job[reconcileArgs]{Attempt: 5, MaxAttempts: 5, Args: reconcileArgs{TargetID: targetID, Version: 2, Actor: "editor"}}
				err := (reconcileWorker{m}).Work(ctx, job)
				if (err != nil) != tc.generationFails {
					t.Fatalf("reconcile error = %v, want an error = %v", err, tc.generationFails)
				}
			}
			var status string
			var cleared, finished bool
			if err := pool.QueryRow(ctx, `SELECT status, sealed IS NULL, finished_at IS NOT NULL FROM managed_deliveries WHERE id = $1`, old).
				Scan(&status, &cleared, &finished); err != nil || status != StatusSuperseded || !cleared || !finished {
				t.Fatalf("obsolete approval = %s, sealed cleared = %v, finished = %v (%v)", status, cleared, finished, err)
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*), max(status) FILTER (WHERE id = $2) FROM managed_deliveries WHERE target_id = $1`, targetID, current).
				Scan(&count, &status); err != nil || count != 2 || status != StatusPending {
				t.Fatalf("after reconciliation: deliveries = %d, current approval = %s (%v)", count, status, err)
			}
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'managed.delivery.supersede'
				AND target = 'managed_delivery:' || $1::bigint::text`, old).Scan(&count); err != nil || count != 1 {
				t.Fatalf("supersede audits = %d (%v)", count, err)
			}
		})
	}
}

// An out-of-order approval cannot roll back a newer write. A lost result forces a new proposal
// even when the desired file matches the last confirmed application.
func TestOutOfOrderAndLostReceipt(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	var edgeID int64
	if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts) VALUES ('am-01', '{}') RETURNING id`).Scan(&edgeID); err != nil {
		t.Fatal(err)
	}
	devs := &fakeDevices{answer: edgeproto.ManagedWriteResult{OK: true}, list: []devices.Device{{ID: edgeID, Name: "am-01", Status: "online",
		Facts: edgeproto.HostFacts{Capabilities: []edgeproto.Capability{{Name: edgeproto.CapManagedAlertmanager, Granted: true, State: edgeproto.StateOK}}}}}}
	var content atomic.Value
	source := SourceFuncs{
		ReadyFunc:   func(context.Context) (string, string) { return "", "" },
		ContentFunc: func(context.Context) ([]byte, error) { return []byte(content.Load().(string)), nil },
	}
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(pool, jobs.New(pool, log), box, devs, func() bool { return false }, map[string]Source{KindAlertmanager: source}, log)
	alice := managedAdmin(t, pool, "alice")
	bob := managedAdmin(t, pool, "bob")
	target, err := m.createTarget(ctx, KindAlertmanager, edgeID, false, alice)
	if err != nil {
		t.Fatal(err)
	}
	approved := func(text string) int64 {
		t.Helper()
		content.Store(text)
		d, err := m.propose(ctx, target.ID, alice, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.decide(ctx, d.ID, bob, true, ""); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	state := func(id int64) (status, code string, sealed bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT status, result_code, sealed IS NOT NULL FROM managed_deliveries WHERE id = $1`, id).
			Scan(&status, &code, &sealed); err != nil {
			t.Fatal(err)
		}
		return
	}

	older, newer := approved("a: 1\n"), approved("a: 2\n")
	if err := m.execute(ctx, newer); err != nil {
		t.Fatal(err)
	}
	if err := m.execute(ctx, older); err != nil {
		t.Fatal(err)
	}
	if len(devs.writes) != 1 || devs.writes[0].Content != "a: 2\n" {
		t.Fatalf("Edge got %+v", devs.writes)
	}
	if status, _, sealed := state(older); status != StatusSuperseded || sealed {
		t.Fatalf("older delivery %s, sealed kept = %v", status, sealed)
	}
	if status, _, sealed := state(newer); status != StatusApplied || sealed {
		t.Fatalf("newer delivery %s, sealed kept = %v", status, sealed)
	}

	devs.err = context.DeadlineExceeded
	late := approved("a: 3\n")
	if err := m.execute(ctx, late); err != nil {
		t.Fatal(err)
	}
	if status, code, sealed := state(late); status != StatusUnknown || code != "no_answer" || sealed {
		t.Fatalf("timed out delivery %s %s, sealed kept = %v", status, code, sealed)
	}
	var approvalStatus string
	if err := pool.QueryRow(ctx, `SELECT a.status FROM approval_requests a JOIN managed_deliveries d ON a.id = d.approval_id WHERE d.id = $1`, late).
		Scan(&approvalStatus); err != nil || approvalStatus != actions.StatusUnknown {
		t.Fatalf("approval center status = %q (%v)", approvalStatus, err)
	}
	content.Store("a: 2\n")
	correction, err := m.propose(ctx, target.ID, alice, false)
	if err != nil || correction.Status != StatusPending || correction.ID <= late {
		t.Fatalf("correction after lost receipt: %+v (%v)", correction, err)
	}
	devs.err = nil
	if _, err := m.decide(ctx, correction.ID, bob, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.execute(ctx, correction.ID); err != nil || len(devs.writes) != 3 || devs.writes[2].Content != "a: 2\n" {
		t.Fatalf("correction did not reach Edge: %+v (%v)", devs.writes, err)
	}
}

func TestClassifyDeliveryWithoutReceipt(t *testing.T) {
	for _, tt := range []struct {
		name, raw, status, code string
		err                     error
	}{
		{"offline before send", "", StatusFailed, "device_offline", devices.ErrNotConnected},
		{"cancelled before send", "", StatusFailed, "request_not_sent", errors.Join(devices.ErrRequestNotSent, context.DeadlineExceeded)},
		{"disconnected after send", "", StatusUnknown, "no_answer", devices.ErrDisconnected},
		{"timed out waiting for receipt", "", StatusUnknown, "no_answer", context.DeadlineExceeded},
		{"missing receipt payload", `{}`, StatusUnknown, "no_answer", nil},
		{"explicit refusal", `{"ok":false,"code":"reload_failed"}`, StatusFailed, "reload_failed", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status, result := classify(json.RawMessage(tt.raw), tt.err)
			if status != tt.status || result.Code != tt.code {
				t.Fatalf("delivery outcome = %s/%s, want %s/%s", status, result.Code, tt.status, tt.code)
			}
		})
	}
}

func TestDisableCancelsQueuedDeliveries(t *testing.T) {
	pool := testDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var edgeID int64
	if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts) VALUES ('am-01', '{}') RETURNING id`).Scan(&edgeID); err != nil {
		t.Fatal(err)
	}
	devs := &fakeDevices{answer: edgeproto.ManagedWriteResult{OK: true}, list: []devices.Device{{ID: edgeID, Name: "am-01", Status: "online",
		Facts: edgeproto.HostFacts{Capabilities: []edgeproto.Capability{{Name: edgeproto.CapManagedAlertmanager, Granted: true, State: edgeproto.StateOK}}}}}}
	var content string
	source := SourceFuncs{
		ReadyFunc:   func(context.Context) (string, string) { return "", "" },
		ContentFunc: func(context.Context) ([]byte, error) { return []byte(content), nil },
	}
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(pool, jobs.New(pool, log), box, devs, func() bool { return false }, map[string]Source{KindAlertmanager: source}, log)
	alice := managedAdmin(t, pool, "alice")
	bob := managedAdmin(t, pool, "bob")
	target, err := m.createTarget(ctx, KindAlertmanager, edgeID, false, alice)
	if err != nil {
		t.Fatal(err)
	}
	propose := func(text string) int64 {
		t.Helper()
		content = text
		d, err := m.propose(ctx, target.ID, alice, true)
		if err != nil || d.Status != StatusPending {
			t.Fatalf("proposal %+v (%v)", d, err)
		}
		return d.ID
	}
	approve := func(id int64, user auth.User) {
		t.Helper()
		if d, err := m.decide(ctx, id, user, true, ""); err != nil || d.Status != StatusApproved {
			t.Fatalf("approval %+v (%v)", d, err)
		}
	}
	setEnabled := func(enabled bool) {
		t.Helper()
		if updated, err := m.updateTarget(ctx, target.ID, nil, &enabled, bob); err != nil || updated.Enabled != enabled {
			t.Fatalf("set enabled = %v: %+v (%v)", enabled, updated, err)
		}
	}
	checkCancelled := func(id int64) {
		t.Helper()
		var status, code string
		var cleared, finished bool
		if err := pool.QueryRow(ctx, `SELECT status, result_code, sealed IS NULL, finished_at IS NOT NULL FROM managed_deliveries WHERE id = $1`, id).
			Scan(&status, &code, &cleared, &finished); err != nil || status != StatusCancelled || code != "target_disabled" || !cleared || !finished {
			t.Fatalf("delivery %d: status = %q, code = %q, sealed cleared = %v, finished = %v (%v)", id, status, code, cleared, finished, err)
		}
	}
	checkCancelAudit := func(id int64, wantActor, wantRetry string) {
		t.Helper()
		var count int
		var actor, kind, reason, retry string
		var deviceID, targetID int64
		if err := pool.QueryRow(ctx, `SELECT count(*) OVER (), actor, detail->>'kind', detail->>'reason',
			(detail->>'device_id')::bigint, (detail->>'target_id')::bigint, COALESCE((detail->'retry')::text, '')
			FROM audit_log WHERE action = 'managed.delivery.cancel' AND target = 'managed_delivery:' || $1::bigint::text`, id).
			Scan(&count, &actor, &kind, &reason, &deviceID, &targetID, &retry); err != nil || count != 1 ||
			actor != wantActor || kind != KindAlertmanager || reason != "target_disabled" || deviceID != edgeID ||
			targetID != target.ID || retry != wantRetry {
			t.Fatalf("cancel audit for %d: count = %d, actor = %q, kind = %q, reason = %q, device = %d, target = %d, retry = %q (%v)", id, count, actor, kind, reason, deviceID, targetID, retry, err)
		}
	}
	getDelivery := func(id int64) Delivery {
		t.Helper()
		rows, err := pool.Query(ctx, deliverySelect+` WHERE d.id = $1`, id)
		if err != nil {
			t.Fatal(err)
		}
		d, err := pgx.CollectOneRow(rows, pgx.RowToStructByNameLax[Delivery])
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	startInFlight := func(id int64) func() error {
		t.Helper()
		entered := make(chan struct{})
		release := make(chan struct{})
		done := make(chan struct{})
		releaseCall := sync.OnceFunc(func() { close(release) })
		devs.onCall = func() {
			close(entered)
			<-release
		}
		var executeErr error
		go func() {
			defer close(done)
			executeErr = m.execute(ctx, id)
		}()
		t.Cleanup(func() {
			releaseCall()
			<-done
		})
		select {
		case <-entered:
		case <-done:
			t.Fatalf("delivery %d returned before entering Edge Call: %v", id, executeErr)
		case <-ctx.Done():
			t.Fatalf("waiting for delivery %d to enter Edge Call: %v", id, ctx.Err())
		}
		return func() error {
			releaseCall()
			<-done
			devs.onCall = nil
			return executeErr
		}
	}

	const runningContent = "route: {receiver: picus}\n"
	running := propose(runningContent)
	approve(running, bob)
	approved := propose("route: {receiver: picus, group_wait: 30s}\n")
	approve(approved, bob)
	pending := propose("route: {receiver: picus, group_wait: 45s}\n")

	finishRunning := startInFlight(running)
	setEnabled(false)
	var audited, cancelled, inFlight int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'managed.delivery.cancel'`).Scan(&audited); err != nil || audited != 2 {
		t.Fatalf("cancel audit count = %d (%v)", audited, err)
	}
	if err := pool.QueryRow(ctx, `SELECT (detail->>'cancelled')::int, (detail->>'in_flight')::int
		FROM audit_log WHERE action = 'managed.target.update' AND actor = 'bob' AND target = 'managed_target:' || $1::bigint::text`, target.ID).
		Scan(&cancelled, &inFlight); err != nil || cancelled != 2 || inFlight != 1 {
		t.Fatalf("target audit: cancelled = %d, in_flight = %d (%v)", cancelled, inFlight, err)
	}
	for _, id := range []int64{pending, approved} {
		checkCancelled(id)
		checkCancelAudit(id, bob.Username, "")
		for _, approve := range []bool{true, false} {
			var refusal *Error
			if _, err := m.decide(ctx, id, bob, approve, "reviewed"); !errors.As(err, &refusal) ||
				refusal.Status != http.StatusConflict || refusal.Code != "managed.target_disabled" {
				t.Fatalf("decide delivery %d with approve = %v: %v", id, approve, err)
			}
		}
	}
	if d := getDelivery(running); d.Status != StatusRunning || !d.StartedBeforeDisable {
		t.Fatalf("running delivery after disable: %+v", d)
	}
	if err := finishRunning(); err != nil || len(devs.writes) != 1 || devs.writes[0].Content != runningContent {
		t.Fatalf("execute in-flight delivery: Edge writes = %+v (%v)", devs.writes, err)
	}
	if d := getDelivery(running); d.Status != StatusApplied || !d.StartedBeforeDisable {
		t.Fatalf("applied delivery after disable: %+v", d)
	}
	if err := m.execute(ctx, approved); err != nil || len(devs.writes) != 1 {
		t.Fatalf("execute cancelled delivery: Edge calls = %d (%v)", len(devs.writes), err)
	}
	checkCancelled(approved)

	content = runningContent
	setEnabled(true)
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM managed_deliveries WHERE target_id = $1`, target.ID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("delivery count after enabling with unchanged content = %d (%v)", count, err)
	}
	checkCancelled(pending)
	checkCancelled(approved)
	content = "route: {receiver: picus, group_wait: 60s}\n"
	setEnabled(false)
	setEnabled(true)
	var reenabledID int64
	if err := pool.QueryRow(ctx, `SELECT count(*), COALESCE(max(id), 0) FROM managed_deliveries WHERE target_id = $1 AND id > $2`, target.ID, pending).
		Scan(&count, &reenabledID); err != nil || count != 1 {
		t.Fatalf("new deliveries after enabling with changed content = %d (%v)", count, err)
	}
	if d := getDelivery(reenabledID); d.Status != StatusPending || d.RequestedBy != bob.Username || d.Trigger != "change" {
		t.Fatalf("proposal after enabling with changed content: %+v", d)
	}

	approve(reenabledID, alice)
	// Bypass updateTarget so the worker sees an approved delivery on a disabled target.
	if _, err := pool.Exec(ctx, `UPDATE managed_targets SET enabled = false WHERE id = $1`, target.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.execute(ctx, reenabledID); err != nil || len(devs.writes) != 1 {
		t.Fatalf("execute approved delivery on disabled target: Edge calls = %d (%v)", len(devs.writes), err)
	}
	checkCancelled(reenabledID)
	checkCancelAudit(reenabledID, "system", "")

	content = runningContent
	setEnabled(true)
	const retryContent = "route: {receiver: picus, group_wait: 75s}\n"
	retrying := propose(retryContent)
	approve(retrying, bob)
	finishRetrying := startInFlight(retrying)
	setEnabled(false)
	if d := getDelivery(retrying); d.Status != StatusRunning || !d.StartedBeforeDisable {
		t.Fatalf("running delivery before retry: %+v", d)
	}

	// A retry in another process has its own per-target lock and sees the unfinished delivery in the database.
	retryDevs := &fakeDevices{answer: devs.answer}
	retryModule := New(pool, jobs.New(pool, log), box, retryDevs, m.selfApproval, m.sources, log)
	if err := retryModule.execute(ctx, retrying); err != nil || len(retryDevs.writes) != 0 {
		t.Fatalf("retry on disabled target: Edge calls = %d (%v)", len(retryDevs.writes), err)
	}
	if d := getDelivery(retrying); d.Status != StatusUnknown || d.ResultCode != "interrupted" || !d.StartedBeforeDisable {
		t.Fatalf("retry did not preserve the uncertain outcome: %+v", d)
	}
	if err := finishRetrying(); err != nil || len(devs.writes) != 2 || devs.writes[1].Content != retryContent {
		t.Fatalf("finish original attempt: Edge writes = %+v (%v)", devs.writes, err)
	}
	if d := getDelivery(retrying); d.Status != StatusUnknown || !d.StartedBeforeDisable {
		t.Fatalf("retry result changed after the original attempt stopped: %+v", d)
	}
}
