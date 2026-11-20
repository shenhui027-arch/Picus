package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/textutil"
)

// The kinds of case an investigation leaves, by the source the knowledge base shows them under.
const (
	SourceConfirmed = "调查确认" // a root cause people confirmed
	SourceRejected  = "调查驳回" // a conclusion people rejected, with their correction
)

const (
	confirmedPathPrefix = "cases/investigation-"
	rejectedPathPrefix  = "cases/investigation-rejected-"
	// feedbackPathPrefix is followed by "<report>-<feedback>.md": one document per person's
	// feedback, apart from the review's, so that neither replaces the other.
	feedbackPathPrefix = "cases/investigation-feedback-"
)

// InvestigationCase is what a reviewed investigation report leaves in the knowledge base: a
// confirmed case, or the experience of a rejected conclusion.
type InvestigationCase struct {
	ReportID   int64
	IncidentID int64
	Rejected   bool
	// FeedbackID is set when the experience comes from a person's "not useful" feedback with a
	// correction rather than from the report's review; such a case is always a rejected one.
	FeedbackID int64
	Title      string
	Markdown   string
}

func feedbackPath(reportID, feedbackID int64) string {
	return feedbackPathPrefix + strconv.FormatInt(reportID, 10) + "-" + strconv.FormatInt(feedbackID, 10) + ".md"
}

func investigationPath(reportID int64, rejected bool) string {
	if rejected {
		return rejectedPathPrefix + strconv.FormatInt(reportID, 10) + ".md"
	}
	return confirmedPathPrefix + strconv.FormatInt(reportID, 10) + ".md"
}

// ReportOfPath is the investigation report a case document was saved from; 0 for any other document.
func ReportOfPath(path string) int64 {
	if rest, ok := strings.CutPrefix(path, feedbackPathPrefix); ok {
		report, _, _ := strings.Cut(rest, "-")
		id, err := strconv.ParseInt(report, 10, 64)
		if err != nil {
			return 0
		}
		return id
	}
	rest, ok := strings.CutPrefix(path, rejectedPathPrefix)
	if !ok {
		if rest, ok = strings.CutPrefix(path, confirmedPathPrefix); !ok {
			return 0
		}
	}
	id, err := strconv.ParseInt(strings.TrimSuffix(rest, ".md"), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// SaveInvestigationCase stores the case of a reviewed report, as a document of type "case" in the
// knowledge base, so that the investigations after it find it the way they find a postmortem case.
// A report has one document of each kind at most: reviewing it again replaces it. An incident keeps
// one confirmed case: confirming a later report of it replaces the earlier one's. A person's
// feedback (FeedbackID) keeps its own rejected case, which the review neither replaces nor withdraws.
func (m *Module) SaveInvestigationCase(ctx context.Context, user auth.User, in InvestigationCase) (Document, error) {
	select {
	case m.importSlots <- struct{}{}:
		defer func() { <-m.importSlots }()
	case <-ctx.Done():
		return Document{}, ctx.Err()
	}
	source := SourceConfirmed
	if in.Rejected || in.FeedbackID != 0 {
		in.Rejected, source = true, SourceRejected
	}
	path := investigationPath(in.ReportID, in.Rejected)
	if in.FeedbackID != 0 {
		path = feedbackPath(in.ReportID, in.FeedbackID)
	}
	doc, err := m.prepare(ctx, path, []byte(in.Markdown), importDefaults{docType: "case", source: source}, user.Username)
	if err != nil {
		return Document{}, fmt.Errorf("prepare investigation case: %w", err)
	}
	if title := textutil.CutRunes(in.Title, maxTitleRunes); title != doc.title {
		doc.title = title
		doc.chunks, _, _ = markdownChunks(doc.body, title)
		doc.chunks = finishChunks(title, doc.chunks)
	}
	doc.links = nil
	doc.incidentID = &in.IncidentID
	stored, _, err := m.store.save(ctx, doc)
	if err != nil {
		return Document{}, err
	}
	if !in.Rejected {
		// The incident's earlier confirmed cases give way to this one.
		rows, err := m.store.pool.Query(ctx, `SELECT id FROM knowledge_documents
			WHERE incident_id = $1 AND doc_type = 'case' AND source = $2 AND path LIKE 'cases/investigation-%' AND path NOT LIKE $3 AND path <> $4`,
			in.IncidentID, SourceConfirmed, rejectedPathPrefix+"%", path)
		if err != nil {
			return Document{}, fmt.Errorf("find earlier confirmed cases: %w", err)
		}
		earlier, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return Document{}, fmt.Errorf("find earlier confirmed cases: %w", err)
		}
		for _, id := range earlier {
			if err := m.store.remove(ctx, id, user.Username); err != nil && !errors.Is(err, errNotFound) {
				return Document{}, err
			}
		}
	}
	m.wakeIndexer()
	return m.present(stored), nil
}

// WithdrawInvestigationCase removes what a report left in the knowledge base, whichever kind it is:
// its review was undone. Nothing to remove is not an error.
func (m *Module) WithdrawInvestigationCase(ctx context.Context, user auth.User, reportID int64) error {
	rows, err := m.store.pool.Query(ctx, `SELECT id FROM knowledge_documents WHERE path = ANY($1) AND doc_type = 'case'`,
		[]string{investigationPath(reportID, false), investigationPath(reportID, true)})
	if err != nil {
		return fmt.Errorf("find investigation cases: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("find investigation cases: %w", err)
	}
	for _, id := range ids {
		if err := m.store.remove(ctx, id, user.Username); err != nil && !errors.Is(err, errNotFound) {
			return err
		}
	}
	return nil
}

// WithdrawFeedbackCase removes what a person's feedback on a report left in the knowledge base: the
// feedback was taken back or changed. Nothing to remove is not an error.
func (m *Module) WithdrawFeedbackCase(ctx context.Context, user auth.User, reportID, feedbackID int64) error {
	var id int64
	err := m.store.pool.QueryRow(ctx, `SELECT id FROM knowledge_documents WHERE path = $1 AND doc_type = 'case'`,
		feedbackPath(reportID, feedbackID)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find feedback case: %w", err)
	}
	if err := m.store.remove(ctx, id, user.Username); err != nil && !errors.Is(err, errNotFound) {
		return err
	}
	return nil
}
