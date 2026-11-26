package changeskill

import (
	"context"
	"time"

	"picus/internal/auth"
)

// Audit actions, all with target "change_skill:<id>" and detail {"change_id", "skill_name",
// "revision", plus "digest" for publish}.
const (
	AuditExtract = "change_skill.extract"
	AuditUpdate  = "change_skill.update"
	AuditPublish = "change_skill.publish"
	AuditArchive = "change_skill.archive"
	AuditView    = "change_skill.view"
)

// Extract distils a closed change into a new draft owned by user.
//
//  1. m.changes.Snapshot(changeID): pgx.ErrNoRows passes through; an open record -> ErrChangeOpen.
//  2. Entry: req.Component, else the record's Component, lower-cased; Current().Component false
//     -> ErrNoComponent.
//  3. Denoise(DenoiseInput{Events, SessionStarts, Component}, Current()).
//  4. m.models.Default(ctx, llm.PurposeChat): llm.ErrNoModel passes through (handler: 409).
//     Propose(ctx with m.opts.ProposeTimeout, client, BuildProposeInput(...)).
//  5. ValidatePlan(ValidateInput{plan, entry, evidence, outcome, from, to}); decode findings are
//     prepended to its findings.
//  6. In one transaction: revision = 1 + max(revision) for plan.Name (lock with
//     pg_advisory_xact_lock(hashtext(plan.Name))); INSERT the row with evidence, the validated
//     plan, findings, executable, model name; Render with the new id, CheckPackage error findings
//     appended as RuleSchema errors (and executable false); UPDATE files and content_digest;
//     audit AuditExtract.
//
// A plan.Name that collides with a skill not from a change is not an error here (publish refuses).
func (m *Module) Extract(ctx context.Context, user auth.User, changeID int64, req ExtractRequest) (Draft, error) {
	// TODO(codex): implement as documented above.
	return Draft{}, nil
}

// List returns revisions newest first (updated_at DESC, id DESC), optionally by status ("" =
// all) and source change (0 = any), at most 100. ExpiresAt is set for drafts.
func (m *Module) List(ctx context.Context, status string, changeID int64) ([]Summary, error) {
	// TODO(codex): one query joining users for author and reviewer display names
	// (coalesce(nullif(display_name, ''), username)); error/warning counts from the findings jsonb.
	return nil, nil
}

// Get returns one revision for user, with CanEdit (author, draft), CanPublish (admin, not the
// author, draft) and CanArchive (admin, or the author while draft). A draft with error findings
// can still be published, as a reference skill that is not executable. Audits AuditView.
// pgx.ErrNoRows when it does not exist.
func (m *Module) Get(ctx context.Context, user auth.User, id int64) (Draft, error) {
	// TODO(codex): implement as documented above.
	return Draft{}, nil
}

// Update replaces the plan of a draft. Only its author (ErrNotEditor), only while draft
// (ErrNotDraft). The plan goes through ValidatePlan again with the stored evidence and source,
// the package is rendered again and the digest recomputed; updated_at = now (which also moves the
// retention deadline). Audits AuditUpdate. The row is locked FOR UPDATE.
func (m *Module) Update(ctx context.Context, user auth.User, id int64, plan Plan, decodeFindings []Finding) (Draft, error) {
	// TODO(codex): implement as documented above. plan.Name may not change (RuleSchema finding,
	// keep the stored name) because the revision number belongs to the name.
	return Draft{}, nil
}

// Publish freezes a draft. In one transaction, the row locked FOR UPDATE:
//   - status draft, else ErrNotDraft; user is admin (the route already requires it) and not the
//     author, else ErrSelfPublish;
//   - render the stored plan again and recompute the digest: it must equal the stored
//     content_digest and req.Digest, else ErrDigestChanged (the reviewer saw something else);
//   - another published revision of the same skill_name becomes archived (archived_by = user,
//     archive_note "superseded by revision N");
//   - status published, reviewer_id, published_at; audit AuditPublish with the digest;
//   - m.library.InstallFromChange(name, files) before commit: ErrNameTaken passes through and
//     rolls back. (The directory copy is for reading; PR 3 runs the row by digest.)
func (m *Module) Publish(ctx context.Context, user auth.User, id int64, req PublishRequest) (Draft, error) {
	// TODO(codex): implement as documented above.
	return Draft{}, nil
}

// Archive withdraws a draft or a published revision: admin always, the author only while draft
// (ErrNotArchiver); already archived -> ErrNotDraft. Sets archived_at, archived_by, archive_note.
// An archived published revision keeps its frozen content (the trigger forbids changes); its
// directory copy is left for the console to delete. Audits AuditArchive.
func (m *Module) Archive(ctx context.Context, user auth.User, id int64, req ArchiveRequest) (Draft, error) {
	// TODO(codex): implement as documented above.
	return Draft{}, nil
}

// Purge deletes drafts (status draft only) not updated for DraftRetentionDays before now.
// Published and archived revisions are kept. Registered with changes.Module.AlsoPurge, so it runs
// in the existing terminal purge job.
func (m *Module) Purge(ctx context.Context, now time.Time) error {
	// TODO(codex): DELETE FROM change_skill_revisions WHERE status = 'draft' AND updated_at < $1,
	// with $1 = now.UTC().AddDate(0, 0, -m.opts.DraftRetentionDays).
	return nil
}

// expiresAt is when a draft updated at updated is purged.
func (m *Module) expiresAt(updated time.Time) time.Time {
	return updated.AddDate(0, 0, m.opts.DraftRetentionDays)
}
