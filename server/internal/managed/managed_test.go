package managed

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"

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
	alice := auth.User{ID: 1, Username: "alice", Role: "admin"}
	bob := auth.User{ID: 2, Username: "bob", Role: "admin"}

	var refusal *Error
	if _, err := m.createTarget(ctx, KindAlertmanager, oldEdge, false, alice); !errors.As(err, &refusal) || refusal.Code != "managed.capability_missing" {
		t.Fatalf("old Edge accepted as target: %v", err)
	}
	target, err := m.createTarget(ctx, KindAlertmanager, newEdge, false, alice)
	if err != nil {
		t.Fatal(err)
	}

	first, err := m.propose(ctx, target.ID, "alice", false)
	if err != nil || first.Status != StatusPending {
		t.Fatalf("proposal %+v (%v)", first, err)
	}
	if _, err := m.decide(ctx, first.ID, alice, true, ""); !errors.As(err, &refusal) || refusal.Code != "managed.self_approval" {
		t.Fatalf("proposer approved own delivery: %v", err)
	}
	if _, err := m.decide(ctx, first.ID, bob, true, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.execute(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if len(devs.writes) != 1 || devs.writes[0].Content != content || devs.writes[0].Target != edgeproto.ManagedAlertmanager {
		t.Fatalf("Edge got %+v", devs.writes)
	}
	var status, previous string
	if err := pool.QueryRow(ctx, `SELECT status, previous_sha256 FROM managed_deliveries WHERE id = $1`, first.ID).Scan(&status, &previous); err != nil || status != StatusApplied || previous != "prev" {
		t.Fatalf("delivery %s %s (%v)", status, previous, err)
	}
	if again, err := m.propose(ctx, target.ID, "alice", false); err != nil || again.ID != 0 {
		t.Fatalf("unchanged content proposed again: %+v (%v)", again, err)
	}

	auto := true
	if _, err := m.updateTarget(ctx, target.ID, &auto, nil, alice); err != nil {
		t.Fatal(err)
	}
	content = "route: {receiver: picus, group_wait: 30s}\n# credentials: s3cret-token\n"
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
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
