package postmortem

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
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
	if m.pages == nil {
		return nil
	}
	inc, err := m.incident(ctx, p.IncidentID)
	if err != nil {
		return fmt.Errorf("postmortem %d: read page incident: %w", p.ID, err)
	}
	in := pageInput{Postmortem: p, Incident: inc}
	report, ok, err := m.deps.Investigations.Conclusion(ctx, p.IncidentID)
	if err != nil {
		return fmt.Errorf("postmortem %d: read investigation conclusion: %w", p.ID, err)
	}
	if ok {
		in.Report = &report
	}
	in.Disposal, err = m.disposal(ctx, p.IncidentID)
	if err != nil {
		return fmt.Errorf("postmortem %d: read disposal: %w", p.ID, err)
	}
	if in.Report != nil {
		snapshot, id, found, err := m.pages.CurrentSnapshot(ctx, tx, "report", report.ID)
		if err != nil {
			return fmt.Errorf("postmortem %d: read investigation page: %w", p.ID, err)
		}
		if found {
			in.Investigation, in.InvestigationPageID = &snapshot, id
		}
	}
	language := m.language
	if !agent.KnownLanguage(language) {
		language = "zh-CN"
	}
	doc, snapshot, err := buildPage(in, language)
	if err != nil {
		return fmt.Errorf("postmortem %d: build page: %w", p.ID, err)
	}
	err = m.pages.Publish(ctx, tx, pages.Publication{
		Kind: "postmortem", SourceType: "postmortem", SourceID: p.ID, Status: p.Status,
		Language: language, Object: cmp.Or(inc.Object, inc.Service), TemplateKey: pages.PostmortemTemplateKey,
		MinRole: "viewer", CreatedBy: &user.ID, PublishKey: pagePublishKey(p), Actor: user.Username,
		Document: doc, Snapshot: snapshot,
	})
	if err != nil {
		return fmt.Errorf("postmortem %d: publish page: %w", p.ID, err)
	}
	return nil
}

// pageRef is the published page of a postmortem for the view; nil before its first publication.
//
// TODO(codex): nil, nil when m.pages == nil; else m.pages.PageOf(ctx, m.pool, "postmortem", id)
// and &PageRef{PageID, Version} when found.
func (m *Module) pageRef(ctx context.Context, postmortemID int64) (*PageRef, error) {
	if m.pages == nil {
		return nil, nil
	}
	id, version, found, err := m.pages.PageOf(ctx, m.pool, "postmortem", postmortemID)
	if err != nil || !found {
		return nil, err
	}
	return &PageRef{PageID: id, Version: version}, nil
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
	facts := pageFacts(in)
	sources, err := pages.PostmortemSources(facts)
	if err != nil {
		return pages.Document{}, pages.Snapshot{}, err
	}
	doc := pages.FromPostmortem(facts, sources, language)
	wire, err := json.Marshal(doc)
	if err != nil {
		return doc, pages.Snapshot{}, err
	}
	fullBlocks := doc.Blocks
	if len(wire) > pages.MaxDocumentBytes {
		doc.Blocks = slices.Clone(fullBlocks)
		for i := range doc.Blocks {
			if doc.Blocks[i].Key == "root_cause" || doc.Blocks[i].Key == "lessons" {
				doc.Blocks[i].Body = "…"
			}
		}
	}
	checked, err := pages.Validate(doc, language)
	if err != nil {
		return doc, pages.Snapshot{}, err
	}
	for i, block := range fullBlocks {
		checked.Blocks[i].Body = block.Body
	}
	base, err := pages.ResolveValidated(checked, sources)
	if err != nil {
		return doc, pages.Snapshot{}, err
	}
	snapshot := base
	excluded, passed := pages.MergeInvestigation(&snapshot, in.Investigation)
	pages.ApplyPostmortemHeader(&snapshot, facts, language, excluded, passed)
	// Account for the fields saveVersion adds before applying its own size check.
	// A 64-byte zone name and the longest page id suffice for sizing without assigning a number.
	budgeted := snapshot
	budgeted.Timezone = strings.Repeat("x", 64)
	budgeted.Header.ReportNo = "PM-9223372036854775807"
	budgeted.Header.GeneratedBy, budgeted.Header.Classification = "Picus", "internal"
	if wire, err = json.Marshal(budgeted); err != nil {
		return doc, pages.Snapshot{}, err
	}
	if len(wire) > pages.MaxSnapshotBytes {
		// Give the merge the full cover size so copied evidence makes room for it.
		points := base.Header.Points
		base.Timezone, base.Header = budgeted.Timezone, budgeted.Header
		excluded, passed = pages.MergeInvestigation(&base, in.Investigation)
		base.Header.Points = points
		pages.ApplyPostmortemHeader(&base, facts, language, excluded, passed)
		if wire, err = json.Marshal(base); err != nil {
			return doc, pages.Snapshot{}, err
		}
		if len(wire) > pages.MaxSnapshotBytes {
			return doc, pages.Snapshot{}, fmt.Errorf("postmortem page snapshot exceeds %d bytes", pages.MaxSnapshotBytes)
		}
		base.Timezone, base.Header.ReportNo, base.Header.GeneratedBy, base.Header.Classification = "", "", "", ""
		snapshot = base
	}
	return doc, snapshot, nil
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
	p, inc := in.Postmortem, in.Incident
	facts := pages.PostmortemPage{
		PostmortemID: p.ID, IncidentID: p.IncidentID, Status: p.Status,
		IncidentTitle: inc.Title, Severity: inc.Severity, Object: cmp.Or(inc.Object, inc.Service),
		Summary: p.Summary, RootCause: p.RootCause, Lessons: p.Lessons, Services: p.Services,
		Investigation: in.Investigation, InvestigationPageID: in.InvestigationPageID,
	}
	format := func(at *time.Time) string {
		if at == nil || at.IsZero() {
			return ""
		}
		return at.UTC().Format(time.RFC3339Nano)
	}
	d := durations(p.Timeline, inc.StartedAt, inc.ResolvedAt)
	facts.DurationSeconds, facts.DurationFrom = d.DurationSeconds, d.DurationFrom
	facts.DetectSeconds, facts.RecoverSeconds = d.DetectSeconds, d.RecoverSeconds
	if d.DurationSeconds != nil {
		facts.Period = &pages.Period{Start: format(cmp.Or(d.OnsetAt, &d.DetectedAt)), End: format(d.RecoveredAt)}
	}
	type timedEvent struct {
		at    time.Time
		event pages.PostmortemEvent
	}
	var timeline []timedEvent
	addEvent := func(at *time.Time, phase, source, text string) {
		if at != nil && !at.IsZero() {
			timeline = append(timeline, timedEvent{at: *at, event: pages.PostmortemEvent{At: format(at), Phase: phase, Source: source, Text: text}})
		}
	}
	for _, item := range p.Timeline {
		if item.Omitted == 0 {
			addEvent(&item.At, item.Phase, item.Source, item.Text)
		}
	}
	if r := in.Report; r != nil {
		facts.ReportID, facts.Headline = r.ID, r.Headline
		addEvent(r.StartedAt, PhaseDiagnose, "investigation", "")
		addEvent(r.FinishedAt, PhaseDiagnose, "investigation", "")
	}
	for _, action := range in.Disposal.Actions {
		addEvent(&action.CreatedAt, PhaseMitigate, "approval", action.Title)
		addEvent(action.FinishedAt, PhaseMitigate, "approval", action.Title)
		facts.Disposal = append(facts.Disposal, pages.PostmortemDisposal{
			Kind: "approval", Title: action.Title, Object: action.DeviceName, Status: action.Status,
			At: format(&action.CreatedAt), FinishedAt: format(action.FinishedAt),
		})
	}
	for _, run := range in.Disposal.WorkflowRuns {
		addEvent(&run.CreatedAt, PhaseMitigate, "workflow", run.WorkflowName)
		facts.Disposal = append(facts.Disposal, pages.PostmortemDisposal{
			Kind: "workflow", Title: run.WorkflowName, Status: run.Status,
			At: format(&run.CreatedAt), FinishedAt: format(run.FinishedAt),
		})
	}
	if p.Status == StatusConfirmed {
		facts.ConfirmedBy, facts.ConfirmedAt = p.ConfirmedByName, format(p.ConfirmedAt)
		addEvent(p.ConfirmedAt, PhaseReview, "postmortem", "")
	}
	slices.SortStableFunc(timeline, func(a, b timedEvent) int { return a.at.Compare(b.at) })
	for _, event := range timeline {
		facts.Timeline = append(facts.Timeline, event.event)
	}
	for _, item := range p.ActionItems {
		facts.Actions = append(facts.Actions, pages.PostmortemAction{
			Text: item.Text, Type: item.Type, Owner: item.Owner, Due: item.Due, Status: item.Status,
		})
	}
	if in.Investigation != nil {
		facts.Peak = pages.InvestigationPeak(*in.Investigation)
	}
	return facts
}
