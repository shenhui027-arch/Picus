package actions

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"picus/internal/auth"
)

func TestApproverAvailabilityTracksAccountChanges(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	owner := e.login("owner", "admin")
	e.login("reviewer", "operator")
	admin := auth.User{ID: e.userID("owner"), Username: "owner", Role: "admin"}
	reviewer := auth.User{ID: e.userID("reviewer"), Username: "reviewer", Role: "operator"}
	service := auth.NewService(testPool)
	created := e.expect(http.StatusCreated, "POST", "/api/v1/actions/requests", cleanupBody, owner)
	id := int64(created["id"].(float64))
	path := fmt.Sprintf("/api/v1/approvals/%d", id)
	check := func(unavailable bool) {
		t.Helper()
		got := e.expect(http.StatusOK, "GET", path, "", owner)
		if got["no_approver"] != unavailable || got["can_decide"] != false || got["status"] != StatusPending {
			t.Fatalf("expected no_approver=%v and no self-approval on pending request: %v", unavailable, got)
		}
	}
	check(false)
	if err := service.ResetPassword(ctx, admin, reviewer.ID, "reset-by-owner"); err != nil {
		t.Fatal(err)
	}
	check(true)
	reset := e.signIn(reviewer.Username, "reset-by-owner")
	if got := e.expect(http.StatusForbidden, "POST", path+"/approve", `{}`, reset); got["code"] != "auth.password_change_required" {
		t.Fatalf("decision with a reset password: %v", got)
	}
	if err := service.ChangePassword(ctx, reviewer, "", "reset-by-owner", "chosen-by-reviewer"); err != nil {
		t.Fatal(err)
	}
	check(false)
	// A decision may already have passed session lookup when the reset takes place.
	// Even after the new password is set, that old grant cannot change the request.
	for _, approve := range []bool{false, true} {
		if _, err := e.module.Decide(ctx, id, reviewer, approve, "reviewed"); !errors.Is(err, errForbidden) {
			t.Fatalf("pre-reset decision (approve=%v): %v", approve, err)
		}
	}
	if _, err := service.UpdateUser(ctx, admin, reviewer.ID, auth.UserChange{Role: ptrTo("viewer")}); err != nil {
		t.Fatal(err)
	}
	check(true)
	if _, err := service.UpdateUser(ctx, admin, reviewer.ID, auth.UserChange{Role: ptrTo("operator")}); err != nil {
		t.Fatal(err)
	}
	check(false)
	fresh := e.signIn(reviewer.Username, "chosen-by-reviewer")
	if got := e.expect(http.StatusOK, "POST", path+"/reject", `{"note":"reviewed"}`, fresh); got["status"] != StatusRejected {
		t.Fatalf("new decision after reviewer access restored: %v", got)
	}
}
