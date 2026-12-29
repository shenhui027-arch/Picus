package alertrules

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertmanager"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/textutil"
)

const proposalExecutionTimeout = 45 * time.Second

// QuarantineRestored runs in the restore-marker transaction, before workers
// start. A backup without a claim may predate a successful external write.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	var supported bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_attribute
		WHERE attrelid=to_regclass('public.config_proposals') AND attname='execution_id' AND NOT attisdropped)`).Scan(&supported)
	if err != nil || !supported {
		// Older rollback targets have no replayable execution IDs.
		return 0, err
	}
	result, err := tx.Exec(ctx, `UPDATE public.config_proposals SET status='uncertain',
		apply_error='数据库已从备份恢复，请先核对原执行结果，勿重复下发' WHERE status='approved'`)
	return result.RowsAffected(), err
}

type proposalOutcome struct {
	status, receipt, problem string
	conflict                 *proposalConflict
	check, resolution, note  string
}

// Each approval's unique execution_id authorizes exactly one attempt. Persist
// its start and actor together, including when a worker takes over the intent.
func (s *Service) claimProposal(ctx context.Context, intent ConfigProposal, actor string) (ConfigProposal, error) {
	var p ConfigProposal
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		p, err = scanConfigProposal(tx.QueryRow(ctx, `UPDATE config_proposals
			SET execution_started_at = clock_timestamp()
			WHERE id = $1 AND status = 'approved' AND execution_id = $2::uuid AND execution_started_at IS NULL
			RETURNING `+proposalCols, intent.ID, intent.ExecutionID))
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actor, AuditConfigProposalClaim, fmt.Sprintf("config_proposal:%d", p.ID),
			map[string]any{
				"domain": p.Domain, "entry_key": p.EntryKey, "execution_id": p.ExecutionID,
				"execution_started_at": p.ExecutionStartedAt, "reviewed_by": p.ReviewedBy,
				"payload_sha256": p.PayloadSHA256, "base_version": p.BaseVersion,
			})
	})
	if err != nil {
		return ConfigProposal{}, err
	}
	return p, nil
}

func (s *Service) executeProposal(ctx context.Context, intent ConfigProposal, actor string) (ConfigProposal, error) {
	execCtx, cancel := context.WithTimeout(ctx, proposalExecutionTimeout)
	defer cancel()

	p, err := s.claimProposal(execCtx, intent, actor)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.readProposal(execCtx, intent.ID)
	}
	if err != nil {
		return ConfigProposal{}, err
	}
	out := s.applyApprovedProposal(execCtx, p)
	return s.finishProposal(ctx, p, out, actor)
}

func (s *Service) applyApprovedProposal(ctx context.Context, p ConfigProposal) proposalOutcome {
	if p.PayloadSHA256 == "" || p.ReviewedBy == nil {
		return proposalOutcome{status: ProposalStatusFailed, problem: "提案的校验材料或审批信息已失效，请重新提交"}
	}
	if p.Domain == ProposalDomainSilence {
		if s.silences == nil {
			return proposalOutcome{status: ProposalStatusFailed, problem: "未配置静默执行器"}
		}
		ns, err := p.silence()
		if err != nil {
			return proposalOutcome{status: ProposalStatusFailed, problem: err.Error()}
		}
		id, err := s.silences.CreateSilenceOnce(ctx, ns)
		if err == nil && id != "" {
			return proposalOutcome{status: ProposalStatusApplied, receipt: id}
		}
		if errors.Is(err, alertmanager.ErrNotConfigured) || errors.Is(err, alertmanager.ErrRejected) {
			return proposalOutcome{status: ProposalStatusFailed, problem: err.Error()}
		}
		// A transport error may mean only the reply was lost.
		return s.checkProposalReceipt(ctx, p, s.silenceReceipts(ctx))
	}
	if s.catalog == nil {
		return proposalOutcome{status: ProposalStatusFailed, problem: "未配置目录编辑器"}
	}
	dir, key, value, err := catalogTargetForProposal(p)
	if err != nil {
		return proposalOutcome{status: ProposalStatusFailed, problem: err.Error()}
	}
	note := p.ReviewNote
	if note == "" {
		note = fmt.Sprintf("审批通过配置提案 #%d（%s）", p.ID, p.Title)
	}
	if p.Domain == ProposalDomainAnomalyRule {
		current, err := proposalProfile(p.Payload)
		if err != nil || p.dependency == nil || p.dependency.Key != current.Key || p.dependency.SHA256 != current.SHA256 {
			return proposalOutcome{status: ProposalStatusFailed, problem: "异常检测参数已变更，请重新回测并提交审批"}
		}
		p.dependency = current
	}
	version, err := s.catalog.ApplyEntry(ctx, dir, key, value, *p.BaseVersion, p.ExecutionID, *p.ReviewedBy, note, p.dependency)
	if err == nil {
		return proposalOutcome{status: ProposalStatusApplied, receipt: catalogReceipt(dir, key, version)}
	}
	var refusal *catalog.PublishError
	if errors.As(err, &refusal) && refusal.Code == "catalog.conflict" {
		out := proposalOutcome{status: ProposalStatusFailed, problem: "目录已变更，请对比最新内容后重新提交审批"}
		if latest, ok := refusal.Params["latest"].(int); ok {
			fields, _ := refusal.Params["changed_fields"].([]string)
			reload, _ := refusal.Params["reload_required"].(bool)
			if reload {
				out.problem = "目录文件已在外部修改，请先重载目录，对比最新内容后重新提交审批"
			}
			out.conflict = &proposalConflict{BaseVersion: *p.BaseVersion, LatestVersion: latest, ChangedFields: fields, ReloadRequired: reload}
		}
		return out
	}
	if refusal != nil && refusal.Code == "alertrules.not_configured" {
		// The publisher refused before sending anything. A failed local undo
		// would already have replaced this error with catalog.outcome_unknown.
		return proposalOutcome{status: ProposalStatusFailed, problem: refusal.Message}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || catalog.IsPublishFailure(err) ||
		(refusal != nil && refusal.Code == "catalog.outcome_unknown") {
		return s.checkProposalReceipt(ctx, p, nil)
	}
	return proposalOutcome{status: ProposalStatusFailed, problem: err.Error()}
}

func catalogReceipt(dir, key string, version int) string {
	return fmt.Sprintf("%s/%s@%d", dir, key, version)
}

func (p ConfigProposal) silence() (alertmanager.NewSilence, error) {
	ns, err := buildAlertmanagerSilence(p.Payload, *p.ReviewedBy, p.ExecutionStartedAt.UTC())
	ns.Comment += " [Picus " + p.ExecutionID + "]"
	return ns, err
}

func sameSilence(actual alertmanager.Silence, expected alertmanager.NewSilence) bool {
	if actual.ID == "" || actual.CreatedBy != expected.CreatedBy || actual.Comment != expected.Comment ||
		actual.EndsAt.UnixMilli() != expected.EndsAt.UnixMilli() || len(actual.Matchers) != len(expected.Matchers) {
		return false
	}
	// Alertmanager may reorder matchers and advance a past start to its own clock.
	counts := make(map[alertmanager.Matcher]int, len(expected.Matchers))
	for _, m := range expected.Matchers {
		counts[m]++
	}
	for _, m := range actual.Matchers {
		if counts[m] == 0 {
			return false
		}
		counts[m]--
	}
	return true
}

// Share a single read of Alertmanager across one recovery pass. A stale or
// incomplete list can never authorize another POST.
func (s *Service) silenceReceipts(ctx context.Context) func() ([]alertmanager.Silence, error) {
	return sync.OnceValues(func() ([]alertmanager.Silence, error) {
		check, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		return s.silences.Silences(check)
	})
}

func (s *Service) checkProposalReceipt(ctx context.Context, p ConfigProposal, silences func() ([]alertmanager.Silence, error)) proposalOutcome {
	unknown := proposalOutcome{status: ProposalStatusUncertain, check: "unverified", problem: "执行结果待核对，请按执行标识检查目录版本或静默记录，勿重复下发"}
	if p.ExecutionID == "" {
		unknown.problem = "旧版审批缺少执行标识，请人工核对目录版本或静默记录，勿重复下发"
		return unknown
	}
	if p.PayloadSHA256 == "" || p.ReviewedBy == nil || p.ExecutionStartedAt == nil {
		return unknown
	}
	unknown.check = "unavailable"
	if p.Domain == ProposalDomainSilence {
		if s.silences == nil {
			return unknown
		}
		expected, err := p.silence()
		if err != nil {
			return unknown
		}
		items, err := silences()
		if err != nil {
			return unknown
		}
		var id string
		for _, item := range items {
			if !strings.Contains(item.Comment, p.ExecutionID) {
				continue
			}
			if id != "" || !sameSilence(item, expected) {
				unknown.check = "ambiguous"
				return unknown
			}
			id = item.ID
		}
		if id != "" {
			return proposalOutcome{status: ProposalStatusApplied, receipt: id, check: "confirmed"}
		}
		unknown.check = "missing"
		return unknown
	}
	dir, key, _, err := catalogTargetForProposal(p)
	if err != nil || s.catalog == nil {
		return unknown
	}
	version := *p.BaseVersion + 1
	found, err := s.catalog.ConfirmEntry(ctx, p.ExecutionID, dir, key, version, *p.ReviewedBy)
	if err != nil {
		return unknown
	}
	if !found {
		unknown.check = "missing"
		return unknown
	}
	return proposalOutcome{status: ProposalStatusApplied, receipt: catalogReceipt(dir, key, version), check: "confirmed"}
}

func (s *Service) readProposal(ctx context.Context, id int64) (ConfigProposal, error) {
	return scanConfigProposal(s.pool.QueryRow(ctx, `SELECT `+proposalCols+` FROM config_proposals WHERE id=$1`, id))
}

func (s *Service) finishProposal(parent context.Context, p ConfigProposal, out proposalOutcome, actor string) (ConfigProposal, error) {
	// A timed-out publisher still needs a separate, bounded window for its audit.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ConfigProposal{}, err
	}
	defer tx.Rollback(ctx)
	updated, err := scanConfigProposal(tx.QueryRow(ctx,
		`UPDATE config_proposals SET status = $3, apply_error = $4, receipt = $5, conflict = $6
		WHERE id = $1 AND execution_id IS NOT DISTINCT FROM NULLIF($2, '')::uuid
		  AND execution_started_at IS NOT DISTINCT FROM $7::timestamptz
		  AND (status = $8 OR (status = 'uncertain' AND $3 = 'applied'))
		RETURNING `+proposalCols,
		p.ID, p.ExecutionID, out.status, textutil.ClipRunes(out.problem, 500), out.receipt, out.conflict, p.ExecutionStartedAt, p.Status))
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		return s.readProposal(ctx, p.ID)
	}
	if err != nil {
		return ConfigProposal{}, err
	}
	detail := map[string]any{
		"domain": p.Domain, "entry_key": p.EntryKey, "execution_id": p.ExecutionID,
		"execution_started_at": p.ExecutionStartedAt, "reviewed_by": p.ReviewedBy,
		"status": updated.Status, "receipt": updated.Receipt, "apply_error": updated.ApplyError,
		"conflict": updated.Conflict,
	}
	if out.check != "" {
		detail["check"] = out.check
	}
	action := AuditConfigProposalExecute
	if p.Status == ProposalStatusUncertain {
		action = AuditConfigProposalReconcile
		if out.resolution != "" {
			detail["requested_resolution"], detail["note"] = out.resolution, out.note
		}
	}
	if err := auth.AuditDetailIn(ctx, tx, actor, action, fmt.Sprintf("config_proposal:%d", p.ID), detail); err != nil {
		return ConfigProposal{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ConfigProposal{}, err
	}
	return updated, nil
}

// RunProposalRecovery runs at startup and periodically to catch an interrupted
// final transaction even if the server itself did not go down.
func (s *Service) RunProposalRecovery(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for startup := true; ctx.Err() == nil; startup = false {
		if err := s.recoverProposals(ctx, startup); err != nil && ctx.Err() == nil {
			s.log.Warn("configuration proposal recovery failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) recoverProposals(ctx context.Context, startup bool) error {
	rows, err := s.pool.Query(ctx, `SELECT `+proposalCols+` FROM config_proposals
		WHERE status = 'approved' OR (status = 'uncertain' AND execution_id IS NOT NULL AND execution_started_at IS NOT NULL)
		ORDER BY status, id`)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ConfigProposal, error) { return scanConfigProposal(row) })
	if err != nil {
		return err
	}
	var problems error
	silences := s.silenceReceipts(ctx)
	for _, p := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p.ExecutionID != "" && p.ExecutionStartedAt == nil && p.Status == ProposalStatusApproved {
			// The decision committed but no worker ever claimed it.
			_, err = s.executeProposal(ctx, p, "system")
		} else {
			// At startup a receipt can close a freshly interrupted attempt.
			// Routine polls leave enough time for the original worker to finish.
			inFlight := p.Status == ProposalStatusApproved && p.ExecutionStartedAt != nil && time.Since(*p.ExecutionStartedAt) < 2*proposalExecutionTimeout
			if inFlight && !startup {
				continue
			}
			checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			out := s.checkProposalReceipt(checkCtx, p, silences)
			cancel()
			// Another replica may still be publishing. Absence of a receipt is
			// never permission to replay a write that might have been sent.
			if out.status == ProposalStatusUncertain && (p.Status == ProposalStatusUncertain || inFlight) {
				continue
			}
			_, err = s.finishProposal(ctx, p, out, "system")
		}
		problems = errors.Join(problems, err)
	}
	return problems
}
