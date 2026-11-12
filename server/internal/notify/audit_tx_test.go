package notify

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

// failAudit makes every insert into audit_log fail until the test ends.
func failAudit(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE OR REPLACE FUNCTION notify_test_fail_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit unavailable'; END $$`,
		`CREATE TRIGGER notify_test_fail_audit BEFORE INSERT ON audit_log FOR EACH ROW EXECUTE FUNCTION notify_test_fail_audit()`,
	} {
		if _, err := testPool.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DROP TRIGGER IF EXISTS notify_test_fail_audit ON audit_log`)
		_, _ = testPool.Exec(context.Background(), `DROP FUNCTION IF EXISTS notify_test_fail_audit()`)
	})
}

// A channel change that cannot be audited must not take effect: where notifications go is exactly
// what the audit log has to show.
func TestFailedAuditKeepsChannelUnchanged(t *testing.T) {
	setup(t)
	channel := newChannel(t, "webhook", "https://old.example.com/hook", "")
	failAudit(t)
	status, raw := api(t, "admin", http.MethodPut, fmt.Sprintf("/api/v1/notify/channels/%d", channel.ID),
		map[string]any{"name": "新名称", "url": "https://new.example.com/hook"})
	mustStatus(t, http.StatusInternalServerError, status, raw)
	items, err := testService.channels(context.Background(), channel.ID)
	if err != nil || len(items) != 1 || items[0].Name != channel.Name || items[0].Target != channel.Target {
		t.Fatalf("channel changed after failed update: %+v, %v", items, err)
	}
}
