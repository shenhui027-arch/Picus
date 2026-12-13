package knowledge

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/textutil"
)

const casePathPrefix = "cases/incident-"

// PostmortemCaseSQL exposes the saved cases bound to postmortems for snapshot queries.
const PostmortemCaseSQL = `SELECT incident_id, postmortem_id, id, title, imported_at, case_version
	FROM knowledge_documents WHERE doc_type = 'case' AND postmortem_id IS NOT NULL`

// ErrCaseVersionConflict means a newer version of this incident's case is already stored.
var ErrCaseVersionConflict = errors.New("a newer case version already exists")

// CaseInput is a confirmed postmortem written out as a Markdown document.
type CaseInput struct {
	IncidentID      int64
	PostmortemID    int64
	Version         int64
	Title, Markdown string
}

func casePath(incidentID, postmortemID int64) string {
	if postmortemID == 0 {
		return fmt.Sprintf(casePathPrefix+"%d.md", incidentID)
	}
	return fmt.Sprintf(casePathPrefix+"%d-postmortem-%d.md", incidentID, postmortemID)
}

// SaveCase stores a postmortem case, replacing the previous document only when the version is current or newer.
func (m *Module) SaveCase(ctx context.Context, user auth.User, in CaseInput) (Document, error) {
	select {
	case m.importSlots <- struct{}{}:
		defer func() { <-m.importSlots }()
	case <-ctx.Done():
		return Document{}, ctx.Err()
	}
	doc, err := m.prepare(ctx, casePath(in.IncidentID, in.PostmortemID), []byte(in.Markdown), importDefaults{docType: "case", source: "事件复盘"}, user.Username)
	if err != nil {
		return Document{}, fmt.Errorf("prepare case: %w", err)
	}
	if title := textutil.CutRunes(in.Title, maxTitleRunes); title != doc.title {
		// The confirmed case title must be the one used for both the budget and heading paths.
		doc.title = title
		doc.chunks, _, _ = markdownChunks(doc.body, title)
		doc.chunks = finishChunks(title, doc.chunks)
	}
	// A case's paths follow the incident's naming, not a folder of documents, so its links would
	// resolve against the wrong directory; cases keep none.
	doc.links = nil
	doc.incidentID = &in.IncidentID
	doc.postmortemID = in.PostmortemID
	doc.caseVersion = &in.Version
	stored, _, err := m.store.save(ctx, doc)
	if err != nil {
		return Document{}, err
	}
	m.wakeIndexer()
	return m.present(stored), nil
}

// CaseOf returns the case document saved from a postmortem, if it still exists.
func (m *Module) CaseOf(ctx context.Context, incidentID, postmortemID int64) (Document, bool, error) {
	const query = `SELECT ` + documentColumns + ` FROM knowledge_documents d WHERE d.incident_id = $1 AND d.doc_type = 'case'`
	var d Document
	var err error
	if postmortemID > 0 {
		err = m.store.pool.QueryRow(ctx, query+` AND d.postmortem_id = $2`, incidentID, postmortemID).Scan(documentFields(&d)...)
	} else {
		err = m.store.pool.QueryRow(ctx, query+` AND d.path = $2`, incidentID, casePath(incidentID, 0)).Scan(documentFields(&d)...)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, false, nil
	}
	if err != nil {
		return Document{}, false, fmt.Errorf("load case: %w", err)
	}
	return m.present(d), true, nil
}
