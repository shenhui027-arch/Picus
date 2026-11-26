package devices_test

import (
	"context"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// A heartbeat stuck on a locked device row must not keep the server from stopping: Stop cancels
// the tunnel's database call and returns once the tunnel is gone.
func TestStopEndsTunnelBlockedOnDatabase(t *testing.T) {
	e := setup(t, t.TempDir())
	d := e.enroll("web-01")
	conn := e.bringOnline(d, "0.1.0")
	done := watchClose(conn)

	// Another transaction holds the device row, so saving the heartbeat waits for it.
	ctx := context.Background()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM devices WHERE id = $1 FOR UPDATE`, d.ID); err != nil {
		t.Fatal(err)
	}
	send(t, conn, edgeproto.TypeHeartbeat, "", edgeproto.Heartbeat{Metrics: edgeproto.Metrics{At: time.Now(), CPUPercent: pct(1)}})
	blocker := int(tx.Conn().PgConn().PID())
	waiting := func() int {
		return e.count(`SELECT count(*) FROM pg_stat_activity
			WHERE wait_event_type = 'Lock' AND $1 = ANY(pg_blocking_pids(pid))`, blocker)
	}
	eventually(t, "heartbeat save waiting on the row lock", func() bool { return waiting() == 1 })

	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	e.mod.Stop(stopCtx)
	if stopCtx.Err() != nil {
		t.Fatal("Stop ran into its deadline: the blocked tunnel was not ended")
	}
	waitClosed(t, done, "tunnel after Stop")
	// The row is still locked, so the save can only have ended by being cancelled.
	eventually(t, "the blocked save to be cancelled", func() bool { return waiting() == 0 })
}
