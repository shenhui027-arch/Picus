package changerun

import "testing"

// Unit tests without a database.

func TestBuildPlanBindsRolesInOrder(t *testing.T) {
	t.Skip("TODO(codex): nginx upgrade plan with canary (1 device) and follower (1 device): steps of the canary first, an observe " +
		"step between the roles, the follower's first step depends on the canary's verify and the observe step; {{param}} " +
		"substituted, config_root resolved from the device's config grants; approval per_step for every change action.")
}

func TestBuildPlanRefuses(t *testing.T) {
	t.Skip("TODO(codex): not executable; version pair outside the plan; a role missing / fewer than min_nodes / a device twice / " +
		"unknown device -> ErrBadBinding; enum value outside Values, int out of range, unknown param -> ErrBadParams (越界参数).")
}

func TestBindRuntime(t *testing.T) {
	t.Skip("TODO(codex): package.switch_version gets artifact from the precheck finding and Expect{Package, FromVersion}; config.apply " +
		"gets baseline and the backup id of the earlier succeeded config.backup of the same device; no backup -> reason; a " +
		"non-runtime param is never overwritten.")
}

func TestScopeKey(t *testing.T) {
	t.Skip("TODO(codex): same digest/versions/environment/form/grants/topology -> same key with other devices of the same ScopeDigest; " +
		"any part changed -> another key; device order inside a role does not matter.")
}

func TestQualifies(t *testing.T) {
	t.Skip("TODO(codex): a clean stepwise run counts; group mode, any failed / unknown / refused-after-write / resolved / retried / " +
		"rolled back step, an AlreadyAt write step, or a role without its verify -> not counted with the why-not code.")
}

func TestClassifyChange(t *testing.T) {
	t.Skip("TODO(codex): not connected / request not sent -> refused; EdgeError -> refused with its code; timeout / dropped tunnel -> " +
		"unknown no_answer; receipt succeeded / failed / refused -> same; receipt of another op id -> unknown.")
}
