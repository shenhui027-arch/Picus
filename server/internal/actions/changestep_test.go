package actions

import "testing"

// A change run's request may never be decided by its requester, whatever AllowSelfApproval says.
func TestChangeStepNeverSelfApproved(t *testing.T) {
	t.Skip("TODO(codex): FileChangeStep for user A; AllowSelfApproval(true); A approves -> self_approval; B approves -> the change " +
		"hook runs in the transaction, no executeArgs job is queued.")
}

// The IM bot path (Decide) refuses change requests: console only.
func TestChangeStepConsoleOnly(t *testing.T) {
	t.Skip("TODO(codex): Decide on a change request -> console_only.")
}

// A ChangeOnly action cannot be filed through the general request path (POST /actions/requests, AI, workflows).
func TestProposeRefusesChangeOnly(t *testing.T) {
	t.Skip("TODO(codex): propose package.switch_version -> change_only, nothing inserted.")
}

// ClaimChangeStep keeps the device exclusive and refuses while a terminal window is open.
func TestClaimChangeStep(t *testing.T) {
	t.Skip("TODO(codex): another running request on the device -> errDeviceBusy; an approved terminal.open with execute_by in the " +
		"future -> ErrTerminalOpen; execute_by passed -> expired and audited; approved -> running and audited.")
}

// Rejected, expired and cancelled change requests reach the change hook, not the conversation hook.
func TestChangeStepEndedHook(t *testing.T) {
	t.Skip("TODO(codex): OnChangeEnded receives each; OnResult does not.")
}
