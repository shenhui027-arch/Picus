package changerun

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/edgeproto"
)

// Resolution settles an unknown step.
type Resolution struct {
	// Empty settles only a refusal confirmed by a fresh ledger read and needs no note.
	// Explicit outcomes are "succeeded", "failed", and "not_run".
	Outcome string `json:"outcome"`
	Note    string `json:"note"` // required for a manual outcome, <= 500 chars
}

// Resolve settles an unknown step for an operator (not the requester). It first asks the Edge
// (change.op): a finished ledger entry constrains the outcome (ErrResolution). A refusal can be
// settled immediately. For not_seen, "not_run" must wait until the dispatch expires; "succeeded"
// still requires current verification. The step request is settled too (actions.FinishChangeStep).
// The run's eligibility scope was already reset when the step became unknown and stays reset.
func (m *Module) Resolve(ctx context.Context, user auth.User, runID, stepID int64, r Resolution) (Run, error) {
	if !user.Can("operator") {
		return Run{}, ErrNotRequester
	}
	r.Note = strings.TrimSpace(r.Note)
	if (r.Outcome != "" && r.Note == "") || strings.ContainsRune(r.Note, 0) || utf8.RuneCountInString(r.Note) > 500 {
		return Run{}, ErrResolution
	}
	return m.mutateRun(ctx, user, runID, func(tx pgx.Tx, run Run) error {
		if user.ID == run.RequestedID || user.Username == run.RequestedBy || user.ID == run.delegate.ID {
			return errSelfResolve
		}
		step, ok := interruptedStep(run)
		if !ok || run.Status != RunUnknown || step.ID != stepID || step.Status != StepUnknown {
			return ErrState
		}
		ledger, err := m.readOp(ctx, step)
		if err != nil {
			return err
		}
		switch ledger.Status {
		case edgeproto.ChangeSucceeded, edgeproto.ChangeFailed:
			if r.Outcome != ledger.Status {
				return ErrResolution
			}
		case edgeproto.ChangeRefused:
			if r.Outcome != "" && r.Outcome != "not_run" {
				return ErrResolution
			}
		case edgeproto.ChangeNotSeen:
			if r.Outcome != "not_run" {
				return ErrResolution
			}
		case edgeproto.ChangeUnknown:
			if r.Outcome != "succeeded" && r.Outcome != "failed" {
				return ErrResolution
			}
		default:
			return ErrResolution
		}
		status, reason, runStatus := StepFailed, ReasonStepFailed, RunFailed
		if step.Direction == DirectionRollback {
			runStatus = RunRollbackFailed
		}
		detail := ledger.Reason
		if ledger.Status == edgeproto.ChangeRefused {
			status, reason, detail = changeReceiptOutcome(ledger)
			r.Outcome, runStatus = "not_run", RunPaused
		} else if r.Outcome == "not_run" {
			// A call whose answer was lost can still reach the Edge before its deadline.
			var deadline *time.Time
			if step.RequestID != nil {
				if err := tx.QueryRow(ctx, `SELECT LEAST(execute_by, expires_at, $2) FROM action_requests WHERE id = $1`,
					*step.RequestID, run.executionDeadline()).Scan(&deadline); err != nil {
					return err
				}
			}
			if deadline != nil && m.now().Before(deadline.Add(edgeproto.ChangeClockSkew)) {
				return ErrResolution
			}
			status, reason, runStatus = StepRefused, ReasonEdgeRefused, RunPaused
		} else if r.Outcome == "succeeded" {
			if !satisfiesWrite(run, step, ledger) || !m.verifyStep(ctx, run, step) {
				return ErrResolution
			}
			status, reason, runStatus = StepSucceeded, "", activeDirection(run)
		}
		if run.Reason == ReasonApprovalCancelled {
			runStatus = RunCancelled
		}
		if err := storeChangeResult(ctx, tx, step, ledger, status, reason, detail, user.Username, r.Outcome); err != nil {
			return err
		}
		if err := auditRun(ctx, tx, user.Username, "resolve", runID, map[string]any{
			"step_id": step.ID, "op_id": step.OpID, "ledger_status": ledger.Status, "outcome": r.Outcome, "note": r.Note}); err != nil {
			return err
		}
		if ledger.Status == edgeproto.ChangeRefused && runStatus == RunPaused && step.Direction == DirectionRollback {
			if manual := rollbackRefusalReason(detail); manual != "" {
				return stopRollback(ctx, tx, run, step, manual, detail)
			}
		}
		if err := setRunStatus(ctx, tx, runID, runStatus, reason, user.Username, terminalRun(runStatus)); err != nil {
			return err
		}
		if runStatus == RunRunning || runStatus == RunRollingBack {
			return m.queue.InsertTx(ctx, tx, advanceArgs{RunID: runID}, nil)
		}
		return nil
	})
}

// OpStatus asks the step's Edge for its ledger entry now (change.op), for the unknown dialog.
func (m *Module) OpStatus(ctx context.Context, user auth.User, runID, stepID int64) (any, error) {
	if !user.Can("operator") {
		return nil, ErrNotRequester
	}
	run, err := m.readRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	for _, step := range run.Steps {
		if step.ID == stepID {
			return m.readOp(ctx, step)
		}
	}
	return nil, ErrNotFound
}
