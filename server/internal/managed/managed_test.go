package managed

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
	"picus/internal/secrets"
	"picus/internal/store"
)

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	const name = "picus_test_managed"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	parsed, _ := url.Parse(base)
	parsed.Path = "/" + name
	pool, err := store.Open(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// fakeDevices is one Edge that declared the Alertmanager file and one that predates managed paths.
type fakeDevices struct {
	list   []devices.Device
	writes []edgeproto.ManagedWriteParams
	answer edgeproto.ManagedWriteResult
	err    error // returned by Call instead of answer when set
}

func (f *fakeDevices) Devices(context.Context) ([]devices.Device, error) { return f.list, nil }
func (f *fakeDevices) Link(int64) (devices.Link, bool) {
	return devices.Link{Status: edgeproto.LinkOK, Features: []string{edgeproto.FeatureManaged}}, true
}
func (f *fakeDevices) Call(_ context.Context, _ int64, method string, params any) (json.RawMessage, error) {
	if method != edgeproto.MethodManagedWrite {
		return nil, errors.New("unexpected method " + method)
	}
	f.writes = append(f.writes, params.(edgeproto.ManagedWriteParams))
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
	var newEdge, oldEdge int64
	for name, id := range map[string]*int64{"am-01": &newEdge, "am-old": &oldEdge} {
		if err := pool.QueryRow(ctx, `INSERT INTO devices (name, facts) VALUES ($1, '{}') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	devs := &fakeDevices{answer: edgeproto.ManagedWriteResult{OK: true, SHA256: "x", PreviousSHA256: "prev"}, list: []devices.Device{
		{ID: newEdge, Name: "am-01", Status: "online", Facts: edgeproto.HostFacts{
			Managed:      []edgeproto.ManagedPath{{Target: edgeproto.ManagedAlertmanager, Path: "/etc/alertmanager/alertmanager.yml"}},
			Capabilities: []edgeproto.Capability{{Name: edgeproto.CapManagedAlertmanager, Granted: true, State: edgeproto.StateOK}},
		}},
		{ID: oldEdge, Name: "am-old", Status: "online"},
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
	m := New(pool, jobs.New(pool, log), box, devs, selfApproval.Load, map[string]Source{KindAlertmanager: source}, log)
	alice := auth.User{ID: 1, Username: "alice", Role: "admin"}
	bob := auth.User{ID: 2, Username: "bob", Role: "admin"}

	var refusal *Error
	if _, err := m.createTarget(ctx, KindAlertmanager, oldEdge, false, alice); !errors.As(err, &refusal) || refusal.Code != "managed.capability_missing" {
		t.Fatalf("old Edge accepted as target: %v", err)
	}
	if _, err := m.createTarget(ctx, KindAlertmanager, newEdge, true, alice); !errors.As(err, &refusal) ||
		refusal.Status != http.StatusForbidden || refusal.Code != "managed.auto_approve_forbidden" {
		t.Fatalf("created auto-approved target while self-approval disabled: %v", err)
	}
	target, err := m.createTarget(ctx, KindAlertmanager, newEdge, false, alice)
	if err != nil {
		t.Fatal(err)
	}

	waitForChange := func(actor, want string, afterID int64) int64 {
		t.Helper()
		wait, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		m.Changed(KindAlertmanager, actor)
		for {
			var id int64
			var requestedBy, status string
			var hasContent bool
			err := pool.QueryRow(wait, `SELECT id, requested_by, status, sealed IS NOT NULL FROM managed_deliveries
				WHERE target_id = $1 AND id > $2 AND "trigger" = 'change' ORDER BY id DESC LIMIT 1`, target.ID, afterID).
				Scan(&id, &requestedBy, &status, &hasContent)
			if err == nil {
				if requestedBy != want || status != StatusPending || !hasContent {
					t.Fatalf("delivery %d: requester = %q, status = %q, sealed present = %v", id, requestedBy, status, hasContent)
				}
				return id
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal(err)
			}
			select {
			case <-wait.Done():
				t.Fatalf("timed out waiting for a proposal by %q", want)
			case <-ticker.C:
			}
		}
	}
	firstID := waitForChange("alice", "alice", 0)
	if _, err := m.decide(ctx, firstID, alice, true, ""); !errors.As(err, &refusal) || refusal.Code != "managed.self_approval" {
		t.Fatalf("proposer approved own delivery: %v", err)
	}
	if _, err := m.decide(ctx, firstID, bob, true, ""); err != nil {
		t.Fatal(err)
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
	if again, err := m.propose(ctx, target.ID, "alice", false); err != nil || again.ID != 0 {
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
	second, err := m.propose(ctx, target.ID, "alice", false)
	if err != nil || second.Status != StatusApproved || !second.AutoApproved {
		t.Fatalf("auto-approved proposal %+v (%v)", second, err)
	}

	var leaked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action LIKE 'managed.%' AND detail::text LIKE '%s3cret%'`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("content in the audit log: %d (%v)", leaked, err)
	}
	var actions string
	if err := pool.QueryRow(ctx, `SELECT string_agg(action, ',' ORDER BY id) FROM audit_log WHERE action LIKE 'managed.delivery.%'`).Scan(&actions); err != nil {
		t.Fatal(err)
	}
	if want := "managed.delivery.propose,managed.delivery.approve,managed.delivery.apply,managed.delivery.propose,managed.delivery.approve"; actions != want {
		t.Fatalf("audit %s", actions)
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
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An approved delivery that runs after a newer one was applied is superseded without reaching the
// Edge; an Edge that does not answer in time fails the delivery with "timeout". Both drop the
// sealed content.
func TestOutOfOrderSupersededAndTimeout(t *testing.T) {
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
	alice := auth.User{ID: 1, Username: "alice", Role: "admin"}
	bob := auth.User{ID: 2, Username: "bob", Role: "admin"}
	target, err := m.createTarget(ctx, KindAlertmanager, edgeID, false, alice)
	if err != nil {
		t.Fatal(err)
	}
	approved := func(text string) int64 {
		t.Helper()
		content.Store(text)
		d, err := m.propose(ctx, target.ID, "alice", true)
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
	if status, code, sealed := state(late); status != StatusFailed || code != "timeout" || sealed {
		t.Fatalf("timed out delivery %s %s, sealed kept = %v", status, code, sealed)
	}
}
