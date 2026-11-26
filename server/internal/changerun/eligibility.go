package changerun

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
)

// Group approval eligibility (design §4 连续执行的资格, §8 decision 4).
//
// The scope is: the skill's content digest, the version pair, the environment, the deploy form,
// the reviewed Edge action grants of the bound hosts (BoundDevice.ScopeDigest, as a sorted set
// per role) and the role topology (role names, order and host count). A replaced host counts only
// when its ScopeDigest matches. Changing any part is another scope, counted from zero.
//
// A run counts once (change_run_successes is keyed by run_id) when: mode stepwise, status
// succeeded, every role's every host did every forward step and its verify passed, no step ever
// failed, was unknown, refused after writing, resolved by a person, retried or rolled back, and no
// write step was AlreadyAt (a host already at the target proves nothing). Not counted, and not
// reset either: a precheck refusal, a rejection, an expiry, a cancel before the first write.
// Reset to zero: a step failed after dispatch, an unknown result, a failed verify after a write,
// the first rollback step dispatched - in that run's scope.

// Eligibility is a scope's count as the run page shows it.
type Eligibility struct {
	Successes int  `json:"successes"`
	Threshold int  `json:"threshold"`
	Eligible  bool `json:"eligible"`
	// LastReset says why the count was last set to zero, if ever.
	LastReset string `json:"last_reset,omitempty"`
}

// ScopeKey is the eligibility scope of a run plan (sha256 hex of the canonical parts above).
func ScopeKey(p RunPlan, environment, deployForm string) string {
	// TODO(codex): canonical JSON {digest, from, to, environment, deploy_form, roles: [{role, order,
	// hosts: len, scopes: sorted unique ScopeDigest}]}, sha256 hex.
	return ""
}

// ScopeDigest is the digest of the parts of a device's scope that the given steps use: Actions,
// the units of service.* steps that AllowsUnit, AllowsPackage of package steps, and the
// ConfigGrants (format, path, fields) of config steps' roots.
func ScopeDigest(scope *actioncatalog.Scope, steps []PlannedStep) string {
	// TODO(codex): nil scope -> "". Canonical JSON, sha256 hex.
	return ""
}

// CountSuccess records a finished run's success in tx when it qualifies (rules above) and returns
// the new count. A second call for the same run changes nothing.
func CountSuccess(ctx context.Context, tx pgx.Tx, run Run) (int, error) {
	// TODO(codex): qualifies(run) on run.Steps; INSERT change_run_successes ON CONFLICT DO NOTHING;
	// inserted -> upsert change_run_eligibility successes+1, last_run_id. Audit
	// "change_run.eligibility" {scope, successes, counted: bool, why_not}.
	return 0, errors.New("TODO(codex): CountSuccess")
}

// ResetEligibility sets the scope's count to zero in tx (reason: ReasonStepFailed,
// ReasonNoAnswer, ReasonVerifyFailed, "rollback"), audited.
func ResetEligibility(ctx context.Context, tx pgx.Tx, scopeKey string, runID int64, reason string) error {
	// TODO(codex): upsert successes 0, reset_at now(), reset_reason, reset_run_id.
	return errors.New("TODO(codex): ResetEligibility")
}

// ReadEligibility returns the scope's count.
func ReadEligibility(ctx context.Context, db pgx.Tx, scopeKey string) (Eligibility, error) {
	// TODO(codex): missing row -> zero; Eligible = Successes >= GroupThreshold.
	return Eligibility{Threshold: GroupThreshold}, errors.New("TODO(codex): ReadEligibility")
}

// qualifies says whether a finished run counts, and why not.
func qualifies(run Run) (bool, string) {
	// TODO(codex): the rules at the top of this file; why-not codes for the audit.
	return false, "TODO(codex)"
}

// RequestGroup files the group approval of a ready, stepwise run whose scope is eligible. The
// request covers exactly the run's ApprovalGroupable write steps (device, seq, action) until the
// run ends; steps with an approval class and every rollback step still wait for their own approval.
// Refusals: ErrState, ErrNotEligible, ErrNothingToGroup, ErrNotRequester (only the requester asks).
func (m *Module) RequestGroup(ctx context.Context, user auth.User, runID int64) (Run, error) {
	// TODO(codex): lock run; ReadEligibility; FileChangeGroup (ExpiresAt min(now+StepApprovalTTL,
	// run.expires_at), View.Group); store group_request_id; audit "change_run.group_request".
	return Run{}, errors.New("TODO(codex): RequestGroup")
}
