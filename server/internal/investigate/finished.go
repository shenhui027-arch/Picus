package investigate

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

// Concluded is an automatic investigation (trigger auto or followup) that ended with a conclusion:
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
	if report.Trigger != "auto" && report.Trigger != triggerFollowup {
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
