package managed

import (
	"errors"
	"net/http"
	"testing"

	"picus/internal/actions"
	"picus/internal/auth"
)

func TestManagedRejectionRequiresCurrentAdminGrant(t *testing.T) {
	ctx := t.Context()
	pool := testDB(t)
	m := &Module{pool: pool, selfApproval: func() bool { return false }}
	owner := managedAdmin(t, pool, "owner")
	reviewer := managedAdmin(t, pool, "reviewer")
	var approvalID int64
	if err := pool.QueryRow(ctx, `WITH device AS (
		INSERT INTO devices (name) VALUES ('managed') RETURNING id
	), target AS (
		INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
		SELECT 'prometheus_rules', id, 'owner', 'owner' FROM device RETURNING id, desired_version
	)
	INSERT INTO managed_deliveries (target_id, sha256, size, status, "trigger", requested_by, desired_version)
	SELECT id, 'digest', 10, 'pending', 'change', 'owner', desired_version FROM target RETURNING approval_id`).Scan(&approvalID); err != nil {
		t.Fatal(err)
	}
	service := auth.NewService(pool)
	role := "operator"
	if _, err := service.UpdateUser(ctx, owner, reviewer.ID, auth.UserChange{Role: &role}); err != nil {
		t.Fatal(err)
	}
	var denied *actions.Error
	if err := m.DecideApproval(ctx, approvalID, reviewer, false, "reviewed"); !errors.As(err, &denied) || denied.Status != http.StatusForbidden {
		t.Fatalf("rejection by a demoted admin: %v", err)
	}
	role = "admin"
	restored, err := service.UpdateUser(ctx, owner, reviewer.ID, auth.UserChange{Role: &role})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DecideApproval(ctx, approvalID, restored.User, false, "reviewed"); err != nil {
		t.Fatalf("rejection with a fresh admin grant: %v", err)
	}
}
