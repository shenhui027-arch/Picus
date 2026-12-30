package changerun

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changeskill"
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
	type roleScope struct {
		Role   string   `json:"role"`
		Order  int      `json:"order"`
		Hosts  int      `json:"hosts"`
		Scopes []string `json:"scopes"`
	}
	roles := make([]roleScope, 0, len(p.Roles))
	for _, r := range p.Roles {
		scopes := make(map[string]bool, len(r.Devices))
		for _, d := range r.Devices {
			scopes[d.ScopeDigest] = true
		}
		roles = append(roles, roleScope{r.Role, r.Order, len(r.Devices), slices.Sorted(maps.Keys(scopes))})
	}
	slices.SortFunc(roles, func(a, b roleScope) int {
		if n := cmp.Compare(a.Order, b.Order); n != 0 {
			return n
		}
		return cmp.Compare(a.Role, b.Role)
	})
	return digestJSON(struct {
		Digest      string      `json:"digest"`
		From        string      `json:"from"`
		To          string      `json:"to"`
		Environment string      `json:"environment"`
		DeployForm  string      `json:"deploy_form"`
		Roles       []roleScope `json:"roles"`
	}{p.Digest, p.FromVersion, p.ToVersion, environment, deployForm, roles})
}

// ScopeDigest is the digest of the parts of a device's scope that the given steps use: Actions,
// the units of service.* steps that AllowsUnit, AllowsPackage of package steps, and the
// ConfigGrants (format, path, fields) of config steps' roots.
func ScopeDigest(scope *actioncatalog.Scope, steps []PlannedStep) string {
	if scope == nil {
		return ""
	}
	units, packages := map[string]bool{}, map[string]bool{}
	files := map[string]actioncatalog.ConfigGrant{}
	for _, step := range steps {
		switch {
		case strings.HasPrefix(step.Action, "service."):
			if unit, ok := actioncatalog.NormalizeUnit(step.Params["unit"]); ok && scope.AllowsUnit(unit) {
				units[unit] = true
			}
		case step.Action == "package.switch_version":
			if name := step.Params["package"]; scope.AllowsPackage(name) {
				packages[name] = true
			}
		case strings.HasPrefix(step.Action, "config."):
			for _, grant := range scope.ConfigGrantsUnder(step.Params["root"]) {
				fields := slices.Clone(grant.Fields)
				slices.Sort(fields)
				grant.Fields = slices.Compact(fields)
				files[grant.Path] = grant
			}
		}
	}
	grants := make([]actioncatalog.ConfigGrant, 0, len(files))
	for _, filename := range slices.Sorted(maps.Keys(files)) {
		grants = append(grants, files[filename])
	}
	return digestJSON(struct {
		Actions  bool                        `json:"actions"`
		Units    []string                    `json:"units"`
		Packages []string                    `json:"packages"`
		Files    []actioncatalog.ConfigGrant `json:"config"`
	}{scope.Actions, slices.Sorted(maps.Keys(units)), slices.Sorted(maps.Keys(packages)), grants})
}

// CountSuccess records a finished run's success in tx when it qualifies (rules above) and returns
// the new count. A second call for the same run changes nothing.
func CountSuccess(ctx context.Context, tx pgx.Tx, run Run) (int, error) {
	counted, why := qualifies(run)
	var successes int
	if counted {
		insert, err := tx.Exec(ctx, `INSERT INTO change_run_successes (run_id, scope_key) VALUES ($1,$2) ON CONFLICT (run_id) DO NOTHING`, run.ID, run.ScopeKey)
		if err != nil {
			return 0, err
		}
		counted = insert.RowsAffected() != 0
		if !counted {
			why = "already_counted"
		}
	}
	if counted {
		err := tx.QueryRow(ctx, `INSERT INTO change_run_eligibility (scope_key, successes, last_run_id) VALUES ($1,1,$2)
			ON CONFLICT (scope_key) DO UPDATE SET successes=change_run_eligibility.successes+1, last_run_id=$2, updated_at=now()
			RETURNING successes`, run.ScopeKey, run.ID).Scan(&successes)
		if err != nil {
			return 0, err
		}
	} else {
		eligibility, err := ReadEligibility(ctx, tx, run.ScopeKey)
		if err != nil {
			return 0, err
		}
		successes = eligibility.Successes
	}
	return successes, auditRun(ctx, tx, run.RequestedBy, "change_run.eligibility", run.ID,
		map[string]any{"scope": run.ScopeKey, "successes": successes, "counted": counted, "why_not": why})
}

// ResetEligibility sets the scope's count to zero in tx (reason: ReasonStepFailed,
// ReasonNoAnswer, ReasonVerifyFailed, "rollback"), audited.
func ResetEligibility(ctx context.Context, tx pgx.Tx, scopeKey string, runID int64, reason string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO change_run_eligibility (scope_key, successes, reset_at, reset_reason, reset_run_id)
		VALUES ($1,0,now(),$2,$3) ON CONFLICT (scope_key) DO UPDATE
		SET successes=0, reset_at=now(), reset_reason=$2, reset_run_id=$3, updated_at=now()`, scopeKey, reason, runID); err != nil {
		return err
	}
	return auditRun(ctx, tx, "", "change_run.eligibility", runID,
		map[string]any{"scope": scopeKey, "successes": 0, "counted": false, "why_not": reason})
}

// ReadEligibility returns the scope's count.
func ReadEligibility(ctx context.Context, db pgx.Tx, scopeKey string) (Eligibility, error) {
	e := Eligibility{Threshold: GroupThreshold}
	err := db.QueryRow(ctx, `SELECT successes, reset_reason FROM change_run_eligibility WHERE scope_key=$1`, scopeKey).Scan(&e.Successes, &e.LastReset)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Eligibility{}, err
	}
	e.Eligible = e.Successes >= e.Threshold
	return e, nil
}

// qualifies says whether a finished run counts, and why not.
func qualifies(run Run) (bool, string) {
	if run.Mode != ModeStepwise {
		return false, "group_mode"
	}
	if run.Status != RunSucceeded {
		return false, "run_not_succeeded"
	}
	written, verified := map[int64]bool{}, map[int64]bool{}
	completed := make(map[int]bool, len(run.Steps))
	for _, s := range run.Steps {
		switch {
		case s.Direction == DirectionRollback:
			return false, "rollback"
		case s.ResolvedBy != "" || s.Resolution != "":
			return false, "resolved"
		case s.Attempt != 1:
			return false, "retried"
		case s.Status == StepFailed:
			return false, ReasonStepFailed
		case s.Status == StepUnknown:
			return false, ReasonNoAnswer
		case s.Status == StepRefused && s.DispatchedAt != nil:
			return false, ReasonEdgeRefused
		case s.Status != StepSucceeded:
			return false, "step_not_succeeded"
		case s.Action != "" && (s.AlreadyAt || s.Receipt != nil && s.Receipt.AlreadyAt):
			return false, "already_target"
		}
		completed[s.Seq] = true
		if s.Action != "" && s.Action != actioncatalog.BuiltinConfigBackup {
			written[s.DeviceID] = true
		}
		if s.Phase == changeskill.PhaseVerify {
			verified[s.DeviceID] = true
		}
	}
	for _, s := range run.Plan.Steps {
		if !completed[s.Seq] {
			return false, "step_missing"
		}
	}
	for _, role := range run.Plan.Roles {
		for _, d := range role.Devices {
			if !written[d.ID] || !verified[d.ID] {
				return false, "host_not_verified"
			}
		}
	}
	if len(written) == 0 {
		return false, "no_writes"
	}
	return true, ""
}

// RequestGroup files the group approval of a ready, stepwise run whose scope is eligible. The
// request covers exactly the run's ApprovalGroupable write steps (device, seq, action) until the
// run ends; steps with an approval class and every rollback step still wait for their own approval.
// Refusals: ErrState, ErrNotEligible, ErrNothingToGroup, ErrNotRequester (only the requester asks).
func (m *Module) RequestGroup(ctx context.Context, user auth.User, runID int64) (Run, error) {
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := checkActor(ctx, tx, user); err != nil {
			return err
		}
		run, err := loadRun(ctx, tx, runID, true)
		if err != nil {
			return err
		}
		if user.ID != run.RequestedID || user.ID != run.delegate.ID || user.DelegationEpoch != run.delegate.DelegationEpoch {
			return ErrNotRequester
		}
		now := m.now()
		if run.Status != RunReady || run.Mode != ModeStepwise || run.GroupRequestID != nil || !now.Before(run.ExpiresAt) {
			return ErrState
		}
		eligibility, err := ReadEligibility(ctx, tx, run.ScopeKey)
		if err != nil {
			return err
		}
		if !eligibility.Eligible {
			return ErrNotEligible
		}
		planned := make(map[int]PlannedStep, len(run.Plan.Steps))
		for _, step := range run.Plan.Steps {
			planned[step.Seq] = step
		}
		var group []actions.ChangeGroupItem
		for _, step := range run.Steps {
			p := planned[step.Seq]
			if step.Direction != DirectionForward || step.Action == "" || step.Status != StepWaiting ||
				step.Approval != ApprovalGroupable || p.Approval != ApprovalGroupable || len(p.Classes) != 0 ||
				step.Action != p.Action || step.DeviceID != p.DeviceID {
				continue
			}
			if a, ok := actioncatalog.Lookup(step.Action); ok && a.PerHostAlways() {
				continue
			}
			group = append(group, actions.ChangeGroupItem{StepID: step.ID, DeviceID: step.DeviceID,
				DeviceName: step.DeviceName, Seq: step.Seq, Action: step.Action})
		}
		if len(group) == 0 {
			return ErrNothingToGroup
		}
		expiresAt := now.Add(m.opts.StepApprovalTTL)
		if run.ExpiresAt.Before(expiresAt) {
			expiresAt = run.ExpiresAt
		}
		req, err := m.approvals.FileChangeGroup(ctx, tx, actions.ChangeGroupProposal{
			Requester: user, Reason: run.Note, ExpiresAt: expiresAt,
			View: actions.ChangeView{RunID: run.ID, SkillName: run.SkillName, Revision: run.Revision, Digest: run.Digest,
				FromVersion: run.FromVersion, ToVersion: run.ToVersion, Group: group},
		})
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE change_runs SET group_request_id=$2, updated_at=now() WHERE id=$1`, run.ID, req.ID); err != nil {
			return err
		}
		return auditRun(ctx, tx, run.RequestedBy, "change_run.group_request", run.ID,
			map[string]any{"request_id": req.ID, "group": group, "expires_at": expiresAt})
	})
	if err != nil {
		return Run{}, err
	}
	return m.Get(ctx, user, runID)
}
