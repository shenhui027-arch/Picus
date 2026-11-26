package changerun

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/testdb"
)

// Database tests (PICUS_TEST_DATABASE_URL). Fixture to build in TestMain's helpers: two users
// (requester operator, approver operator) and an admin; a published nginx upgrade revision
// (author != reviewer) inserted directly; fake devices 11 (canary) and 12 (follower) with
// FeatureChange, Facts.Scope granting nginx package, /etc/nginx/nginx.conf fields and
// nginx.service; a fake Edge answering change.precheck / change.run / change.op from a script; the
// real actions module (approvals) and jobs queue run synchronously.

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	db := testdb.New("changerun")
	defer db.Close()
	testPool = db.Open()
	m.Run()
}

// 自批被拒：the requester cannot approve a step, also with AllowSelfApproval on.
func TestSelfApprovalRefused(t *testing.T) {
	t.Skip("TODO(codex): actions.AllowSelfApproval(true); requester approves the step request -> actions.self_approval; another operator -> approved.")
}

// 缺审批：nothing is dispatched without an approved request bound to the step.
func TestNoDispatchWithoutApproval(t *testing.T) {
	t.Skip("TODO(codex): dispatch job for an awaiting_approval step -> no change.run call; an approved request of another step or " +
		"with other params (binding_mismatch) -> step refused, no call.")
}

// 动作开关关闭 / 未授权包/配置/服务: the precheck refuses the host, both hosts stay untouched.
func TestPrecheckRefusesScope(t *testing.T) {
	t.Skip("TODO(codex): Facts.Scope.Actions false -> actions_disabled; package / config field / unit not granted -> not_allowed with " +
		"the scope reason; Edge without FeatureChange -> edge_outdated. Run precheck_failed, no request filed, no change.run.")
}

// 前提不满足两台不写：one host failing its precheck leaves both hosts without any write.
func TestPrecheckFailureWritesNowhere(t *testing.T) {
	t.Skip("TODO(codex): follower reports source_version mismatch; run precheck_failed; zero change.run calls to 11 and 12; zero action_requests.")
}

// 过期：an approval that expired before dispatch is not used; a fresh precheck and a new approval are needed.
func TestApprovalExpired(t *testing.T) {
	t.Skip("TODO(codex): approve, move execute_by into the past, run dispatch -> step expired, run paused approval_expired, no call; " +
		"Resume -> new attempt, new request; the Edge refuses NotAfter in the past too (approval_expired).")
}

// 重放（平台侧）：a repeated dispatch job never sends twice.
func TestDispatchJobRepeatSendsOnce(t *testing.T) {
	t.Skip("TODO(codex): run the dispatch job twice for one step -> one change.run call; a job that finds the step dispatched asks " +
		"change.op once and records its answer.")
}

// 金丝雀失败或 unknown 不派第二台。
func TestCanaryFailureOrUnknownStopsFollower(t *testing.T) {
	t.Skip("TODO(codex): canary package step answers failed -> run failed, follower never gets a request or a call; canary step call " +
		"times out after sending -> step and run unknown, follower nothing, a second run on device 11 cannot dispatch either.")
}

// Follower waits for the canary's verify and the observation window.
func TestFollowerWaitsForObserveWindow(t *testing.T) {
	t.Skip("TODO(codex): canary verified; before ObserveSeconds no follower request; after it the follower's first write step is filed.")
}

// unknown handling: Resolve consults the Edge ledger first.
func TestResolveUnknown(t *testing.T) {
	t.Skip("TODO(codex): ledger says succeeded -> outcome succeeded only; not_run against a started entry -> ErrResolution; the " +
		"requester may not resolve; resolve failed -> run failed, rollback possible.")
}

// 核对后只恢复指定点：the rollback restores the apply's own backup id with the after-digest as expect.
func TestRollbackRestoresOnlyTheAppliedPoint(t *testing.T) {
	t.Skip("TODO(codex): canary did backup (bk-A), apply, then failed at reload; PlanRollback -> config.restore {backup_id bk-A, " +
		"expect = apply After digest} on the canary only, follower nothing; each rollback step its own request (also in group mode); " +
		"backup expired -> run manual rollback_manual; current digest neither before nor after -> external_change.")
}

// 整组审批资格：3 counted successes open it; failure / unknown / rollback reset it.
func TestGroupEligibilityCountAndReset(t *testing.T) {
	t.Skip("TODO(codex): mixed plan (one groupable action, e.g. a test-registered catalog action without classes, and the nginx " +
		"root/package/config/restart steps). Two successes -> RequestGroup not_eligible; third -> eligible; group approval covers " +
		"only the groupable step, root/package/config/restart and rollback steps still get own requests; a group-mode success " +
		"does not count; then one failed step -> 0; unknown -> 0; dispatched rollback -> 0; precheck refusal, rejection, expiry " +
		"keep the count; another environment or digest counts from 0; the same run counted twice -> once.")
}

// 审计与备份保留期。
func TestRetention(t *testing.T) {
	t.Skip("TODO(codex): Purge deletes runs finished before now-AuditRetentionDays with their steps, requests and audit rows, keeps " +
		"younger and unfinished ones; Options below 365 become 365; every change.run carries BackupRetentionDays (default 7) and the " +
		"step's backup expires_at is shown.")
}

// Audit chain: change_id -> revision -> run -> step/attempt -> approval -> Edge receipt.
func TestAuditChain(t *testing.T) {
	t.Skip("TODO(codex): after a full run every transition has an audit row in the same transaction as the state change, and the " +
		"step rows link request_id and op_id to the receipt.")
}
