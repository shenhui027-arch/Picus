package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"picus/internal/incidents"
)

// Concluded is an automatic investigation that ended with a conclusion:
// status awaiting_review (a root cause, or no fault) or inconclusive.
type Concluded struct {
	ReportID   int64
	IncidentID int64  // the incident the report is anchored to after anchorToPrimary
	Status     string // StatusAwaitingReview or StatusInconclusive
	RootCause  string
	NoFault    string
	Object     string
	SystemGaps []Gap
}

// WaivedCheck identifies a report check that was waived and the candidate it concerns.
type WaivedCheck struct {
	Code      string
	TopObject string
}

// WaivedChecks returns the problems recorded in check_waived gaps.
func WaivedChecks(gaps []Gap) []WaivedCheck {
	var checks []WaivedCheck
	for _, gap := range gaps {
		if gap.Code != "check_waived" {
			continue
		}
		problems, ok := gap.Params["problems"].([]draftProblem)
		if !ok {
			// Stored gaps are decoded through map[string]any.
			raw, err := json.Marshal(gap.Params["problems"])
			if err != nil || json.Unmarshal(raw, &problems) != nil {
				continue
			}
		}
		for _, problem := range problems {
			object, _ := problem.Params["top_object"].(string)
			checks = append(checks, WaivedCheck{Code: problem.Code, TopObject: object})
		}
	}
	return checks
}

// ConcludedHook runs inside the transaction that stored the report; it only writes rows and queues
// jobs, and an error from it rolls the save back (which is then tried again).
type ConcludedHook func(ctx context.Context, tx pgx.Tx, c Concluded) error

// OnConcluded registers a hook for every automatic investigation that ends with a conclusion. Call it
// at startup, before the queue starts.
func (m *Module) OnConcluded(hook ConcludedHook) { m.concludedHooks = append(m.concludedHooks, hook) }

// concluded runs the hooks for report reportID when it is an automatic one that ended with a
// conclusion, inside tx, after saveFinished and anchorToPrimary.
func (m *Module) concluded(ctx context.Context, tx pgx.Tx, reportID int64) error {
	if len(m.concludedHooks) == 0 {
		return nil
	}
	report, err := getReport(ctx, tx, reportID)
	if err != nil {
		return err
	}
	if report.Trigger != "auto" {
		return nil
	}
	if report.Status != StatusAwaitingReview && report.Status != StatusInconclusive {
		return nil
	}
	c := Concluded{
		ReportID: report.ID, IncidentID: report.IncidentID, Status: report.Status,
		RootCause: report.RootCause, NoFault: report.NoFault, Object: report.Object,
		SystemGaps: report.SystemGaps,
	}
	for _, hook := range m.concludedHooks {
		if err := hook(ctx, tx, c); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) saveInvestigation(saveCtx context.Context, reportID int64, f finished, session *steerSession, late []SteerNote, pageInputs reportPageInputs, pageRule reportPageRule) error {
	var attach incidents.InvestigationAttach
	if m.incidents != nil && len(f.related.attachable) > 0 {
		attach = m.incidents.PrepareInvestigationAttach(saveCtx)
	}
	return pgx.BeginFunc(saveCtx, m.pool, func(tx pgx.Tx) error {
		// The groups' lock before the report's row, as every change of the groups takes them.
		if m.incidents != nil {
			if err := m.incidents.LockGroupsIn(saveCtx, tx); err != nil {
				return err
			}
		}
		// Hold the report through saveFinished. A prior commit may have succeeded despite an error.
		var stored []SteerNote
		err := tx.QueryRow(saveCtx, `SELECT steer_notes FROM investigation_reports WHERE id = $1 AND status = 'investigating' FOR UPDATE`, reportID).Scan(&stored)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read final clues of investigation %d: %w", reportID, err)
		}
		clues := slices.Clone(late)
		for _, note := range stored {
			note.At = note.At.UTC()
			if session == nil || (!slices.Contains(session.snapshot, note) && !slices.Contains(session.notes, note)) {
				clues = append(clues, note)
			}
		}
		out := f
		if len(f.related.entries) > 0 {
			written, err := m.saveRelated(saveCtx, tx, reportID, f.related, attach)
			if err != nil {
				return err
			}
			if len(written) > 0 {
				seen, _ := f.reasonParams[paramSeen].([]int64)
				seen = append(slices.Clone(seen), written...)
				slices.Sort(seen)
				out.reasonParams = withParam(f.reasonParams, paramSeen, slices.Compact(seen))
			}
		}
		if len(clues) > 0 {
			said := make([]string, len(clues))
			for i, n := range clues {
				said[i] = n.redacted().String()
			}
			out.systemGaps = append(slices.Clone(f.systemGaps), Gap{Code: "late_clues", Params: map[string]any{"clues": said}})
		}
		if err := saveFinished(saveCtx, tx, reportID, out); err != nil {
			return err
		}
		if err := m.anchorToPrimary(saveCtx, tx, reportID); err != nil {
			return err
		}
		if m.pages != nil && reportPageStatus(out.status) {
			report, err := getReport(saveCtx, tx, reportID)
			if err != nil {
				return err
			}
			actor := "system"
			if report.RequestedBy != "" {
				actor = report.RequestedBy
			}
			if err := m.publishReportPage(saveCtx, tx, report, pageInputs, "finished", actor, nil, pageRule); err != nil {
				return err
			}
		}
		return m.concluded(saveCtx, tx, reportID)
	})
}
