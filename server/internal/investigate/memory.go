package investigate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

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

// remember keeps a reviewed report in the knowledge base, after its review was committed. What it
// cannot keep is logged: the review stands either way.
func (m *Module) remember(ctx context.Context, user auth.User, report Report) {
	if m.cases == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// A report reviewed again leaves only what its latest review says.
	if err := m.cases.WithdrawInvestigationCase(ctx, user, report.ID); err != nil {
		m.log.Warn("withdraw investigation case", "report", report.ID, "error", err)
	}
	if report.Status == StatusRejected && strings.TrimSpace(report.ReviewNote) == "" {
		return // nothing to learn from a rejection that says no more
	}
	if report.Status != StatusConfirmed && report.Status != StatusRejected {
		return
	}
	detail, status, err := m.readIncident(ctx, investigator, report.IncidentID)
	if err != nil || status != http.StatusOK {
		m.log.Warn("read incident for investigation case", "report", report.ID, "status", status, "error", err)
		return
	}
	// Reviewed again or undone meanwhile: what is kept is for the review that stands now.
	if now, err := getReport(ctx, m.pool, report.ID); err != nil || now.Status != report.Status || !sameTime(now.ReviewedAt, report.ReviewedAt) {
		return
	}
	title, markdown := caseMarkdown(report, detail, m.loc)
	if _, err := m.cases.SaveInvestigationCase(ctx, user, knowledge.InvestigationCase{
		ReportID: report.ID, IncidentID: report.IncidentID, Rejected: report.Status == StatusRejected, Title: title, Markdown: markdown,
	}); err != nil {
		m.log.Warn("save investigation case", "report", report.ID, "error", err)
	}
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
		fmt.Fprintf(&b, "- 当时的结论（已被人否定）：%s\n- 当时认定的对象：%s\n- 否定的原因与更正：%s\n", or(r.RootCause), or(r.Object), or(r.ReviewNote))
	} else {
		fmt.Fprintf(&b, "- 根因：%s\n- 根因对象：%s\n", or(r.RootCause), or(r.Object))
		if note := line(r.ReviewNote); note != "" {
			fmt.Fprintf(&b, "- 确认时的备注：%s\n", note)
		}
		if len(r.Evidence) > 0 {
			b.WriteString("- 关键证据：\n")
			for _, e := range r.Evidence[:min(len(r.Evidence), caseEvidence)] {
				fmt.Fprintf(&b, "  - %s（%s）\n", line(e.Finding), e.Tool)
			}
		}
		if len(r.Actions) > 0 {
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

// undoReview takes back the review of a report: it is pending again, and what it left in the
// knowledge base is withdrawn.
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
	if m.cases != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
		if err := m.cases.WithdrawInvestigationCase(ctx, user, id); err != nil {
			m.log.Warn("withdraw investigation case", "report", id, "error", err)
		}
		cancel()
	}
	httpapi.WriteJSON(w, http.StatusOK, report)
}

func (m *Module) reopen(ctx context.Context, user auth.User, id int64) (Report, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after commit
	report, err := scanReport(tx.QueryRow(ctx,
		`UPDATE investigation_reports
		    SET status = 'pending', reviewed_by = '', reviewed_by_name = '', reviewed_at = NULL, review_note = ''
		  WHERE id = $1 AND status IN ('confirmed', 'rejected') RETURNING `+reportColumns, id))
	if errors.Is(err, errNotFound) {
		if _, err := getReport(ctx, tx, id); err != nil {
			return Report{}, err
		}
		return Report{}, errNotReviewed
	}
	if err != nil {
		return Report{}, err
	}
	if err := auth.AuditIn(ctx, tx, user.Username, "investigation.unreview", target(report)); err != nil {
		return Report{}, err
	}
	return report, tx.Commit(ctx)
}

// reference tells the tools whose results are only references, never the ground of a root cause on
// their own: the knowledge base and the similar incidents of the past.
func reference(tool string) bool {
	return tool == "search_knowledge" || tool == "read_knowledge" || tool == agenttools.SimilarIncidentsName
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

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
