package devices_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
)

// What other packages keep about a device goes in the transaction that removes it: a hook sees
// the device already gone, and a hook that fails keeps the device.
func TestRemoveRunsHooksInItsTransaction(t *testing.T) {
	e := setup(t, t.TempDir())
	kept, gone := e.enroll("web-01"), e.enroll("web-02")
	var fail bool
	var seen []int64
	e.mod.OnRemove(func(ctx context.Context, tx pgx.Tx, actor string, deviceID int64) error {
		var left int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM devices WHERE id = $1`, deviceID).Scan(&left); err != nil {
			return err
		}
		if left != 0 || actor != adminName {
			t.Errorf("hook for %d by %q: %d rows left", deviceID, actor, left)
		}
		seen = append(seen, deviceID)
		if fail {
			return errors.New("hook failed")
		}
		return nil
	})
	if status, _ := e.do("DELETE", "/api/v1/devices/"+itoa(gone.ID), e.adminCookie, nil); status != http.StatusNoContent {
		t.Fatalf("remove: %d", status)
	}
	fail = true
	if status, _ := e.do("DELETE", "/api/v1/devices/"+itoa(kept.ID), e.adminCookie, nil); status != http.StatusInternalServerError {
		t.Fatalf("remove with a failing hook: %d, want 500", status)
	}
	if len(seen) != 2 || seen[0] != gone.ID || seen[1] != kept.ID {
		t.Errorf("hooks ran for %v", seen)
	}
	if n := e.count(`SELECT count(*) FROM devices WHERE id = $1`, kept.ID); n != 1 {
		t.Error("a failing hook did not keep the device")
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action = 'device.remove'`); n != 1 {
		t.Errorf("removal audit rows = %d, want 1", n)
	}
}
