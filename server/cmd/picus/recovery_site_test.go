package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/jobs"
	"picus/internal/notify"
	"picus/internal/secrets"
	"picus/internal/store"
	"picus/internal/testdb"
)

func TestRestoreBoundaryAndExclusiveStartup(t *testing.T) {
	ctx := t.Context()
	dsn := testdb.Empty(t, "boundary")
	conn, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Database = config.Database{Host: conn.Host, Port: int(conn.Port), User: conn.User, Name: conn.Database, Password: conn.Password, SSLMode: "disable"}
	if conn.TLSConfig != nil {
		cfg.Database.SSLMode = "require"
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var deliveries atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deliveries.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()
	cfg.Listen = receiver.Listener.Addr().String()
	site, closeSite, err := openPlatform(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSite()
	// Keep this separate observer alive across site shutdowns. A recovered
	// site always has to establish ownership through openPlatform itself.
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	assertSQL := func(q string) {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, q).Scan(&ok); err != nil || !ok {
			t.Fatalf("invariant failed: %s, err=%v", q, err)
		}
	}
	box, err := secrets.New("test-master-key-test-master-key-00")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("notify.channel", []byte(fmt.Sprintf(`{"url":%q}`, receiver.URL)))
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO notify_channels(name,kind,target_hint,credentials) VALUES ('local','webhook','test',$1)`, sealed)
	exec(`INSERT INTO action_requests(action,steps,risk,device_id,reason,source,requested_by,status,expires_at) VALUES
		('terminal.open','[]','high',1,'test','manual','operator','running',now()+interval '1 hour'),
		('diag.collect','[]','low',1,'test','manual','operator','pending',now()+interval '1 hour');
		INSERT INTO terminal_windows(request_id, device_id,username,user_id,starts_at,expires_at)
		VALUES (1,1,'operator',1,now(),now()+interval '1 hour')`)
	newQueue := func(p *platform) (*jobs.Queue, *notify.Service) {
		q := jobs.New(p.pool, log)
		s := notify.New(p.pool, auth.NewService(p.pool), box, q, cfg, log)
		return q, s
	}
	enqueue := func(s *notify.Service, title string) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			ids, err := s.SendTo(ctx, tx, notify.Outgoing{ChannelID: 1, Title: title, Text: "synthetic", Actor: "test", Origin: "test"})
			if err == nil && len(ids) != 1 {
				return fmt.Errorf("queued %d deliveries", len(ids))
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	_, svc := newQueue(site)
	enqueue(svc, "snapshot")
	const original = `SELECT (SELECT ended_at IS NULL FROM terminal_windows WHERE request_id=1)
		AND (SELECT status='running' FROM action_requests WHERE id=1)
		AND (SELECT status='pending' FROM action_requests WHERE id=2)
		AND (SELECT count(*)=1 FROM jobs WHERE kind='notify_send')
		AND (SELECT status='pending' FROM notify_deliveries WHERE title='snapshot')
		AND NOT EXISTS(SELECT 1 FROM audit_log WHERE action='database.restore_reconciled')`
	contend := func(listen string, want error) {
		t.Helper()
		other := cfg
		other.Listen = listen
		if _, release, err := openPlatform(ctx, other, log); !errors.Is(err, want) {
			if release != nil {
				release()
			}
			t.Fatalf("startup at %s: %v, want %v", listen, err, want)
		}
		assertSQL(original)
		if deliveries.Load() != 0 {
			t.Fatal("gated site sent a notification")
		}
	}
	contend(cfg.Listen, store.ErrSiteInUse)
	contend("127.0.0.1:0", store.ErrSiteInUse)
	closeSite()
	// External operators perform the offline commands with exclusive ownership.
	register := func() string {
		t.Helper()
		if _, err := prepareRestoredDB(ctx, pool, "not_this_database"); err == nil {
			t.Fatal("wrong database accepted")
		}
		id, err := prepareRestoredDB(ctx, pool, conn.Database)
		if err != nil || id == "" {
			t.Fatalf("prepare: %v", err)
		}
		return id
	}
	id := register()
	if again := register(); again != id {
		t.Fatal("preparation was not idempotent")
	}
	assertSQL(`SELECT count(*)=1 FROM audit_log WHERE action='database.restore_prepared'`)
	contend(cfg.Listen, store.ErrRestoreHeld)
	contend("127.0.0.1:0", store.ErrRestoreHeld)
	for _, code := range []string{"", "another-batch"} {
		if err := reconcileRestoredDB(ctx, pool, "UTC", code); err == nil {
			t.Fatal("confirmed without the batch ID")
		}
	}
	exec(`UPDATE jobs SET args=jsonb_set(args,'{oid}','0') WHERE kind='database_restore_pending'`)
	if err := reconcileRestoredDB(ctx, pool, "UTC", id); err == nil {
		t.Fatal("accepted copied marker")
	}
	exec(`UPDATE jobs SET args=jsonb_set(args,'{oid}',to_jsonb((SELECT oid FROM pg_database WHERE datname=current_database())))
		WHERE kind='database_restore_pending'`)
	// Fail at the last write. The marker and all original jobs must survive.
	exec(`ALTER TABLE audit_log ADD CONSTRAINT test_block CHECK (action<>'database.restore_reconciled') NOT VALID`)
	if err := reconcileRestoredDB(ctx, pool, "UTC", id); err == nil {
		t.Fatal("unexpected commit")
	}
	assertSQL(original)
	exec(`ALTER TABLE audit_log DROP CONSTRAINT test_block`)
	if err := reconcileRestoredDB(ctx, pool, "UTC", id); err != nil {
		t.Fatal(err)
	}
	if err := reconcileRestoredDB(ctx, pool, "UTC", id); err == nil {
		t.Fatal("consumed confirmation was reusable")
	}
	assertSQL(`SELECT (SELECT ended_at IS NOT NULL FROM terminal_windows WHERE request_id=1)
		AND (SELECT status='unknown' FROM action_requests WHERE id=1)
		AND (SELECT status='pending' FROM action_requests WHERE id=2)
		AND (SELECT status='skipped' FROM notify_deliveries WHERE title='snapshot')
		AND NOT EXISTS(SELECT 1 FROM jobs WHERE kind IN ('database_restore_pending','notify_send'))
		AND (SELECT count(*)=1 FROM audit_log WHERE action='database.restore_reconciled')`)

	resumed, release, err := openPlatform(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	_, svc = newQueue(resumed)
	enqueue(svc, "after recovery")
	release()
	// A new message must survive a regular restart. The old one must never run.
	resumed, release, err = openPlatform(ctx, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	q, _ := newQueue(resumed)
	if err := q.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := q.Stop(ctx); err != nil {
			t.Error(err)
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var done bool
		if err := pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM jobs WHERE kind='notify_send')`).Scan(&done); err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	assertSQL(`SELECT (SELECT status='sent' FROM notify_deliveries WHERE title='after recovery')
		AND (SELECT status='skipped' FROM notify_deliveries WHERE title='snapshot')
		AND (SELECT count(*)=1 FROM audit_log WHERE action='database.restore_reconciled')`)
	if got := deliveries.Load(); got != 1 {
		t.Fatalf("received %d calls, want the one new message", got)
	}
}
