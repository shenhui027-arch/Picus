package investigate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/knowledge"
)

type manualCause struct {
	RootCause string `json:"root_cause"`
	Object    string `json:"object"`
	Note      string `json:"note"`
}

func (m *Module) recordRootCause(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	var in manualCause
	if !httpapi.ReadJSON(w, r, &in) {
		return
	}
	in.RootCause, in.Object, in.Note = strings.TrimSpace(in.RootCause), strings.TrimSpace(in.Object), strings.TrimSpace(in.Note)
	if in.RootCause == "" || utf8.RuneCountInString(in.RootCause) > 2000 || utf8.RuneCountInString(in.Object) > 200 ||
		utf8.RuneCountInString(in.Note) > maxReviewNote || strings.ContainsRune(in.RootCause+in.Object+in.Note, 0) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.manual_cause_invalid", "请填写根因（最多 2000 字），对象最多 200 字，备注最多 500 字")
		return
	}
	report, err := m.setManualCause(r.Context(), user, id, in)
	switch {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "报告不存在")
	case errors.Is(err, errNotPending):
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.manual_cause_state", "只有无结论或失败的报告可以补记根因，请刷新")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		m.syncCase(r.Context(), user, id)
		httpapi.WriteJSON(w, http.StatusOK, report)
	}
}

func (m *Module) setManualCause(ctx context.Context, user auth.User, id int64, in manualCause) (report Report, err error) {
	var inputs reportPageInputs
	if m.pages != nil {
		report, err = getReport(ctx, m.pool, id)
		if err != nil {
			return report, err
		}
		if report.Status != StatusInconclusive && report.Status != StatusFailed {
			return report, errNotPending
		}
		inputs, err = m.storedPageInputs(ctx, report)
		if err != nil {
			return report, err
		}
	}
	name := user.DisplayName
	if name == "" {
		name = user.Username
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		report, err = scanReport(tx.QueryRow(ctx, `UPDATE investigation_reports
		    SET manual_review = jsonb_build_object('status', status, 'root_cause', root_cause, 'object', object, 'headline', headline),
		        status = 'confirmed', root_cause = $2, object = $3, headline = '',
		        reviewed_by_name = $4, reviewed_at = now(), review_note = $5
		  WHERE id = $1 AND status IN ('inconclusive', 'failed') RETURNING `+reportColumns,
			id, in.RootCause, in.Object, name, in.Note))
		if errors.Is(err, errNotFound) {
			if _, err := getReport(ctx, tx, id); err != nil {
				return err
			}
			return errNotPending
		}
		if err != nil {
			return err
		}
		if err := auth.AuditIn(ctx, tx, user.Username, "investigation.record_root_cause", target(report)); err != nil {
			return err
		}
		return m.publishReportPage(ctx, tx, report, inputs, "manual:"+report.ReviewedAt.UTC().Format(time.RFC3339Nano),
			user.Username, &user.ID, reportPageRule{})
	})
	return report, err
}

// HasReport reports whether investigation report id exists. Every signed-in user can read every
// report, so it is the only check feedback on a report needs.
func (m *Module) HasReport(ctx context.Context, id int64) (bool, error) {
	_, err := getReport(ctx, m.pool, id)
	if errors.Is(err, errNotFound) {
		return false, nil
	}
	return err == nil, err
}

// CorrectionCase is the experience a person's "not useful" feedback with a correction makes of
// report id: the same document a rejection with that note would leave (what the report concluded,
// and the correction), written as by. ok is false when the report gave no conclusion, which
// leaves nothing to be wrong about.
func (m *Module) CorrectionCase(ctx context.Context, id int64, correction, by string) (c knowledge.InvestigationCase, ok bool, err error) {
	report, err := getReport(ctx, m.pool, id)
	if errors.Is(err, errNotFound) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if strings.TrimSpace(report.RootCause) == "" && strings.TrimSpace(report.NoFault) == "" {
		return c, false, nil
	}
	detail, status, err := m.readIncident(ctx, investigator, report.IncidentID)
	if err != nil {
		return c, false, err
	}
	if status != http.StatusOK {
		return c, false, fmt.Errorf("read incident %d: status %d", report.IncidentID, status)
	}
	report.Status, report.ReviewNote, report.ReviewedByName = StatusRejected, correction, by
	title, markdown := caseMarkdown(report, detail, m.loc)
	return knowledge.InvestigationCase{ReportID: report.ID, IncidentID: report.IncidentID, Rejected: true, Title: title, Markdown: markdown}, true, nil
}
