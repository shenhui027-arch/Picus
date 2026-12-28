package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"picus/internal/store"
)

func TestSiteExclusionAndOwnerLoss(t *testing.T) {
	url, db := migrationDatabase(t)
	ctx, stop := context.WithCancel(t.Context())
	lost := make(chan error, 1)
	holder := func(ctx context.Context) (func(), error) {
		return store.HoldSite(ctx, url, func(err error) { lost <- err })
	}
	release, err := holder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	// Cancellation starts a drain. Ownership must outlive it, including a probe.
	stop()
	time.Sleep(2200 * time.Millisecond)
	if other, err := holder(t.Context()); !errors.Is(err, store.ErrSiteInUse) {
		if other != nil {
			other()
		}
		t.Fatalf("concurrent start while draining: %v", err)
	}
	var empty bool
	if err := db.QueryRowContext(t.Context(), "SELECT to_regclass('public.goose_db_version') IS NULL").Scan(&empty); err != nil || !empty {
		t.Fatalf("a contender changed the empty database: empty=%t err=%v", empty, err)
	}
	release()
	select {
	case err := <-lost:
		t.Fatalf("graceful stop reported ownership loss: %v", err)
	default:
	}

	releaseNext, err := holder(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer releaseNext()
	// Kill only the lock session in this test's isolated database. Pool and
	// command connections remain usable; the guard must never reconnect.
	var terminated bool
	if err := db.QueryRowContext(t.Context(), `SELECT pg_terminate_backend(pid)
		FROM pg_stat_activity WHERE datname = current_database()
		AND application_name='picus-site' AND pid <> pg_backend_pid()`).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("disconnect site session: %t %v", terminated, err)
	}
	select {
	case err := <-lost:
		if err == nil {
			t.Fatal("missing ownership error")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("lost connection did not stop the owner")
	}
	releaseNext()
	last, err := holder(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	last()
}
