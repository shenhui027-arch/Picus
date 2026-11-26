package postmortem

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/pages"
)

// The incident-postmortem report page (报告体系重设计 §5.1, §7, §8.1 PR-F). Every save and every
// confirmation of a postmortem publishes a new version of one page per postmortem, in the same
// transaction, so the page never shows words the postmortem no longer has. An AI draft does not
// publish: the next save by a person does.

// SetPages turns on report pages; language is the site's report language (zh-CN, zh-TW, en).
func (m *Module) SetPages(service *pages.Service, language string) {
	m.pages, m.language = service, language
}

// pagePublishKey makes one publication per saved postmortem version: a retried request for the
// same version republishes nothing, a later save gets its own page version.
func pagePublishKey(p Postmortem) string { return fmt.Sprintf("v%d", p.Version) }

// pageInput is what publishPage gathers in the transaction; buildPage turns it into the page
// without touching the database, so the projection is testable on its own.
type pageInput struct {
	Postmortem Postmortem // as saved, times in any zone
	Incident   incidents.Incident
	Report     *investigate.Report // the conclusion the postmortem drew on; nil without one
	Disposal   Disposal
	// Investigation is the investigation page's current frozen snapshot and its page id; nil/0
	// when the report has no page (yet).
	Investigation       *pages.Snapshot
	InvestigationPageID int64
}

// publishPage publishes the postmortem's page inside the caller's transaction. It is a no-op
// while pages are off (m.pages == nil).
//
// TODO(codex):
//  1. Return nil when m.pages == nil.
//  2. Gather a pageInput: m.incident(ctx, p.IncidentID); m.deps.Investigations.Conclusion
//     (ok=false → Report nil); m.disposal(ctx, p.IncidentID); when a report exists,
//     m.pages.CurrentSnapshot(ctx, tx, "report", report.ID) for Investigation/InvestigationPageID.
//  3. language := m.language, falling back to "zh-CN" unless agent.KnownLanguage(language).
//  4. doc, snapshot, err := buildPage(in, language).
//  5. m.pages.Publish(ctx, tx, pages.Publication{
//     Kind: "postmortem", SourceType: "postmortem", SourceID: p.ID, Status: p.Status,
//     Language: language, Object: cmp.Or(inc.Object, inc.Service), TemplateKey: pages.PostmortemTemplateKey,
//     MinRole: "viewer", CreatedBy: &user.ID, PublishKey: pagePublishKey(p), Actor: user.Username,
//     Document: doc, Snapshot: snapshot}).
//     OwnerID stays nil: the page belongs to the platform like the postmortem itself.
//  6. A projection error must fail the save (the transaction rolls back) — the page and the
//     postmortem never disagree. Wrap errors with the postmortem id.
func (m *Module) publishPage(ctx context.Context, tx pgx.Tx, p Postmortem, user auth.User) error {
	return nil
}

// pageRef is the published page of a postmortem for the view; nil before its first publication.
//
// TODO(codex): nil, nil when m.pages == nil; else m.pages.PageOf(ctx, m.pool, "postmortem", id)
// and &PageRef{PageID, Version} when found.
func (m *Module) pageRef(ctx context.Context, postmortemID int64) (*PageRef, error) {
	return nil, nil
}

// buildPage projects a postmortem and what surrounds it into the page's document and snapshot.
//
// TODO(codex):
//  1. facts := pageFacts(in); sources, err := pages.PostmortemSources(facts).
//  2. doc := pages.FromPostmortem(facts, sources, language); checked, err := pages.Validate(doc, language)
//     — keep the full text bodies for the snapshot and shorten only the versioned document when
//     it exceeds pages.MaxDocumentBytes, as investigate.buildReportPage does.
//  3. snapshot, err := pages.ResolveValidated(checked, sources).
//  4. excluded, passed := pages.MergeInvestigation(&snapshot, in.Investigation).
//  5. pages.ApplyPostmortemHeader(&snapshot, facts, language, excluded, passed).
//  6. Return doc (the possibly shortened versioned document), snapshot.
func buildPage(in pageInput, language string) (pages.Document, pages.Snapshot, error) {
	return pages.Document{}, pages.Snapshot{}, nil
}

// pageFacts turns the gathered records into the page's facts, times in RFC 3339 UTC (the
// snapshot shows them in the site zone).
//
// TODO(codex):
//   - Ids, Status, Summary, RootCause, Lessons, Services as saved; IncidentTitle, Severity,
//     Object = cmp.Or(inc.Object, inc.Service); Headline from Report when present.
//   - Durations: durations(p.Timeline, inc.StartedAt, inc.ResolvedAt) → DurationSeconds,
//     DurationFrom, DetectSeconds, RecoverSeconds; Period {start: OnsetAt or DetectedAt, end:
//     RecoveredAt} only when RecoveredAt is set.
//   - Timeline (PostmortemEvent): every postmortem item except omitted rows (Omitted != 0
//     becomes no event), with Phase and Source as saved and Text = item.Text — never item.Actor
//     (§7.3 对事不对人). Then the moments the platform knows, each once and only when its time
//     is set: the report's StartedAt (Phase diagnose, Source "investigation", text key-like
//     wording in the page language is NOT available here, so use Text "" and let the front end
//     word Source+Phase), the report's FinishedAt (diagnose, "investigation"), each disposal
//     action's CreatedAt (mitigate, "approval", Text = action title) and FinishedAt, each
//     workflow run's CreatedAt (mitigate, "workflow", Text = workflow name), and ConfirmedAt
//     when confirmed (review, "postmortem"). Sort by time, stable.
//   - Actions: as saved (Text, Type, Owner, Due, Status).
//   - Disposal: approvals then workflow runs, as PostmortemDisposal{Kind "approval"|"workflow",
//     Title, Object = device name or "", Status, At, FinishedAt} — no requester or decider names.
//   - Peak: pages.InvestigationPeak(*in.Investigation) when Investigation != nil.
//   - ConfirmedBy/ConfirmedAt only when Status is confirmed.
//   - Investigation, InvestigationPageID passed through.
func pageFacts(in pageInput) pages.PostmortemPage {
	return pages.PostmortemPage{}
}
