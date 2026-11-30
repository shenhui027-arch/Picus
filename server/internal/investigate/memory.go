package investigate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/knowledge"
)

// CaseStore keeps what reviewed reports leave in the knowledge base (knowledge.Module): a confirmed
// report becomes a case, a rejected one with a note becomes the experience of a wrong conclusion.
type CaseStore interface {
	SaveInvestigationCase(ctx context.Context, user auth.User, in knowledge.InvestigationCase) (knowledge.Document, error)
	WithdrawInvestigationCase(ctx context.Context, user auth.User, reportID int64) error
}

// SetCaseStore sets where reviewed reports are kept. Call it before the server serves requests.
func (m *Module) SetCaseStore(c CaseStore) { m.cases = c }

const (
	caseEvidence = 5
	caseActions  = 4
)

// syncCase brings what a report left in the knowledge base in line with the review it has now.
// Every review, every undo and every case save of an investigation goes through it, one at a time
// (caseSync): the report is read under the lock, so a request that lost a race cannot bring back an
// undone conclusion, or remove the case of a later review. The deployment is a single process, so
// a process lock is enough, and it holds no database connection while the knowledge module takes
// its own. What it cannot keep is logged: the review stands either way.
//
// Under the lock, for the report as stored now:
//   - its own case is withdrawn first;
//   - rejected with a note: its rejection experience is saved;
//   - then the incident's newest confirmed report (by reviewed_at), this one or another, has its
//     case saved (SaveInvestigationCase gives way the incident's other confirmed cases): so a late
//     sync of an older confirmation cannot replace a newer one, and an undo brings back the case
//     the undone confirmation had replaced.
func (m *Module) syncCase(ctx context.Context, user auth.User, reportID int64) {
	if m.cases == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	m.caseSync.Lock()
	defer m.caseSync.Unlock()
	report, err := getReport(ctx, m.pool, reportID)
	if err != nil {
		m.log.Warn("read report for investigation case", "report", reportID, "error", err)
		return
	}
	if err := m.cases.WithdrawInvestigationCase(ctx, user, report.ID); err != nil {
		m.log.Warn("withdraw investigation case", "report", report.ID, "error", err)
	}
	if report.Status == StatusRejected && strings.TrimSpace(report.ReviewNote) != "" {
		if err := m.saveCaseOf(ctx, user, report); err != nil {
			m.log.Warn("save investigation case", "report", report.ID, "error", err)
		}
	}
	// The incident's confirmed case is always its newest confirmed report's, whichever report this
	// sync is for: a confirmation, an undo, or a late sync of an older review.
	latest, ok, err := m.latestConfirmed(ctx, report.IncidentID)
	if err != nil {
		m.log.Warn("read latest confirmed investigation", "incident", report.IncidentID, "error", err)
		return
	}
	if ok {
		if err := m.saveCaseOf(ctx, user, latest); err != nil {
			m.log.Warn("save investigation case", "report", latest.ID, "error", err)
		}
	}
}

// saveCaseOf saves the case of a reviewed report (confirmed, or rejected with a note): the incident
// is read as the investigation reads it, and the Markdown is caseMarkdown's.
func (m *Module) saveCaseOf(ctx context.Context, user auth.User, report Report) error {
	detail, status, err := m.readIncident(ctx, investigator, report.IncidentID)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("read incident %d: HTTP %d", report.IncidentID, status)
	}
	title, markdown := caseMarkdown(report, detail, m.loc)
	_, err = m.cases.SaveInvestigationCase(ctx, user, knowledge.InvestigationCase{
		ReportID: report.ID, IncidentID: report.IncidentID, Rejected: report.Status == StatusRejected, Title: title, Markdown: markdown,
	})
	return err
}

// latestConfirmed is the newest confirmed report of incident, by reviewed_at; ok is false when there
// is none.
func (m *Module) latestConfirmed(ctx context.Context, incidentID int64) (report Report, ok bool, err error) {
	report, err = scanReport(m.pool.QueryRow(ctx, `SELECT `+reportColumns+` FROM investigation_reports
		WHERE status = 'confirmed' AND incident_id = $1 ORDER BY reviewed_at DESC, id DESC LIMIT 1`, incidentID))
	if errors.Is(err, errNotFound) {
		return Report{}, false, nil
	}
	return report, err == nil, err
}

// conclusionText is what a report concluded, as a case or a later investigation words it: its root
// cause, or that there was no fault and why.
func conclusionText(r Report) string {
	if r.NoFault != "" {
		return "没有故障：" + r.NoFault
	}
	return r.RootCause
}

// caseMarkdown writes a reviewed report as one section: the features of the incident a later
// investigation is matched by, then what was concluded and what people said of it.
func caseMarkdown(r Report, d incidentDetail, loc *time.Location) (title, markdown string) {
	inc := d.Incident
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	or := func(s string) string {
		if s = line(s); s != "" {
			return s
		}
		return "未写"
	}
	var labels []string
	for k, v := range inc.Labels {
		labels = append(labels, line(k+"="+v))
	}
	slices.Sort(labels)
	var b strings.Builder
	if r.Status == StatusRejected {
		title = "被驳回的调查结论 · " + line(inc.Title)
	} else {
		title = "已确认的调查结论 · " + line(inc.Title)
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- 告警名：%s\n- 事件：%s\n- 服务：%s\n- 标签：%s\n- 发生时间：%s\n", or(inc.Labels["alertname"]), or(inc.Title),
		or(inc.Service), or(strings.Join(labels, "，")), inc.StartedAt.In(loc).Format("2006-01-02 15:04"))
	if r.Status == StatusRejected {
		fmt.Fprintf(&b, "- 当时的结论（已被人否定）：%s\n- 当时认定的对象：%s\n- 否定的原因与更正：%s\n", or(conclusionText(r)), or(r.Object), or(r.ReviewNote))
	} else {
		if r.NoFault != "" {
			fmt.Fprintf(&b, "- 结论：%s\n", or(conclusionText(r)))
		} else {
			fmt.Fprintf(&b, "- 根因：%s\n- 根因对象：%s\n", or(r.RootCause), or(r.Object))
		}
		if note := line(r.ReviewNote); note != "" {
			fmt.Fprintf(&b, "- 确认时的备注：%s\n", note)
		}
		if !r.ManualRootCause && len(r.Evidence) > 0 {
			b.WriteString("- 关键证据：\n")
			for _, e := range r.Evidence[:min(len(r.Evidence), caseEvidence)] {
				fmt.Fprintf(&b, "  - %s（%s）\n", line(e.Finding), e.Tool)
			}
		}
		if !r.ManualRootCause && len(r.Actions) > 0 {
			b.WriteString("- 处置建议：\n")
			for _, a := range r.Actions[:min(len(r.Actions), caseActions)] {
				fmt.Fprintf(&b, "  - %s\n", line(a.Title))
			}
		}
	}
	fmt.Fprintf(&b, "- 来源：事件 #%d 的调查报告 #%d，%s %s\n", r.IncidentID, r.ID, map[bool]string{true: "否定人", false: "确认人"}[r.Status == StatusRejected], or(r.ReviewedByName))
	return title, b.String()
}

var errNotReviewed = errors.New("report not reviewed")

// undoReview returns a report to awaiting review and withdraws its contribution to the knowledge base.
func (m *Module) undoReview(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := idParam(w, r.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	report, err := m.reopen(r.Context(), user, id)
	switch {
	case errors.Is(err, errNotFound):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "报告不存在")
		return
	case errors.Is(err, errNotReviewed):
		httpapi.WriteErrorCode(w, http.StatusConflict, "investigate.not_reviewed", "只有已确认或已否定的报告可以撤销，这份报告的状态已经变了，请刷新")
		return
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.syncCase(r.Context(), user, id)
	httpapi.WriteJSON(w, http.StatusOK, report)
}

func (m *Module) reopen(ctx context.Context, user auth.User, id int64) (Report, error) {
	var inputs reportPageInputs
	if m.pages != nil {
		current, err := getReport(ctx, m.pool, id)
		if err != nil {
			return Report{}, err
		}
		if current.ManualRootCause {
			inputs, err = m.storedPageInputs(ctx, current)
			if err != nil {
				return Report{}, err
			}
		} else {
			inputs = m.reviewPageInputs(ctx, id)
		}
	}
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	var manual bool
	err = tx.QueryRow(ctx, `SELECT manual_review IS NOT NULL FROM investigation_reports
		WHERE id = $1 AND status IN ('confirmed', 'rejected') FOR UPDATE`, id).Scan(&manual)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := getReport(ctx, tx, id); err != nil {
			return Report{}, err
		}
		return Report{}, errNotReviewed
	}
	if err != nil {
		return Report{}, err
	}
	report, err := scanReport(tx.QueryRow(ctx,
		`UPDATE investigation_reports
		    SET status = COALESCE(manual_review->>'status', 'awaiting_review'),
		        root_cause = COALESCE(manual_review->>'root_cause', root_cause),
		        object = COALESCE(manual_review->>'object', object), headline = COALESCE(manual_review->>'headline', headline),
		        manual_review = NULL, reviewed_by_name = '', reviewed_at = NULL, review_note = ''
		  WHERE id = $1 RETURNING `+reportColumns, id))
	if err != nil {
		return Report{}, err
	}
	if err := auth.AuditIn(ctx, tx, user.Username, "investigation.unreview", target(report)); err != nil {
		return Report{}, err
	}
	if manual {
		err = m.publishReportPage(ctx, tx, report, inputs, fmt.Sprintf("unrecord:%d", time.Now().UnixNano()), user.Username, &user.ID, reportPageRule{})
	} else {
		err = m.reviewPage(ctx, tx, report, user, inputs)
	}
	if err != nil {
		return Report{}, err
	}
	return report, tx.Commit(ctx)
}

// reference tells the tools whose results are only references, never the ground of a root cause on
// their own: the knowledge base, the similar incidents of the past and code.
func reference(tool string) bool {
	switch tool {
	case "search_knowledge", "read_knowledge", agenttools.SimilarIncidentsName,
		"read_code", "search_code", "compare_versions", "code_calls", "code_imports", "find_definition", "find_references":
		return true
	}
	return false
}

// SetSiteNotes sets where the site notes come from (sitenotes.Module.Section). Call it before the queue starts.
func (m *Module) SetSiteNotes(section func(context.Context) string) { m.siteNotes = section }

func (m *Module) notesSection(ctx context.Context) string {
	if m.siteNotes == nil {
		return ""
	}
	return m.siteNotes(ctx)
}

// CaseMarkdown is the knowledge base document a reviewed report leaves (its status says which
// kind): the title and the Markdown. An evaluation writes the history of its questions with it.
func CaseMarkdown(r Report, inc incidents.Incident, loc *time.Location) (title, markdown string) {
	return caseMarkdown(r, incidentDetail{Incident: inc}, loc)
}
