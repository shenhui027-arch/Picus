package changeskill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/changes"
	"picus/internal/llm"
	"picus/internal/skills"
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
	src, err := m.changes.Snapshot(ctx, changeID)
	if err != nil {
		return Draft{}, err
	}
	if src.Status != changes.StatusClosed || src.ClosedAt == nil {
		return Draft{}, ErrChangeOpen
	}
	component := strings.ToLower(strings.TrimSpace(req.Component))
	if component == "" {
		component = strings.ToLower(strings.TrimSpace(src.Component))
	}
	rules := Current()
	entry, ok := rules.Component(component)
	if !ok {
		return Draft{}, ErrNoComponent
	}
	evidence := Denoise(DenoiseInput{Events: src.Events, SessionStarts: src.SessionStarts, Component: component}, rules)
	client, model, err := m.models.Default(ctx, llm.PurposeChat)
	if err != nil {
		return Draft{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, m.opts.ProposeTimeout)
	started := time.Now()
	plan, findings, usage, err := Propose(callCtx, client, BuildProposeInput(src, req.Kind, evidence, entry))
	cancel()
	if err != nil {
		// The API answers only "proposal_failed"; the cause (service error, stop reason, unreadable
		// plan) is kept here so a failed extraction can be diagnosed without another paid call.
		var top []string
		for _, f := range findings {
			if f.Field == "$" {
				top = append(top, f.Message)
			}
		}
		slog.Warn("change skill extraction failed", "change", changeID, "model", model.Name, "error", err,
			"seconds", int(time.Since(started).Seconds()), "input_tokens", usage.InputTokens,
			"output_tokens", usage.OutputTokens, "findings", top)
		return Draft{}, err
	}
	// Configuration edits are supplied by a human reviewer after extraction.
	plan.ConfigEdits = nil
	validated := ValidatePlan(ValidateInput{Plan: plan, Entry: entry, Evidence: evidence,
		SourceOutcome: src.Outcome, FromVersion: src.FromVersion, ToVersion: src.ToVersion})
	plan = validated.Plan
	if !validSkillName(plan.Name) {
		plan.Name = fmt.Sprintf("change-%d", changeID)
	}
	var out Draft
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var d draftRow
		d.SkillName, d.Component, d.Model, d.SourceOutcome, d.SourceChangeID = plan.Name, component, model.Name, src.Outcome, &changeID
		d.closedAt, d.Evidence = *src.ClosedAt, evidence
		if err := lockSkillName(ctx, tx, plan.Name); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO change_skill_revisions
			(skill_name, revision, component, source_change_id, source_outcome, source_closed_at, evidence, plan, model, author_id)
			SELECT $1, coalesce(max(revision), 0)+1, $2, $3, $4, $5, $6, $7, $8, $9
			FROM change_skill_revisions WHERE skill_name = $1 RETURNING id, revision`,
			plan.Name, component, changeID, src.Outcome, src.ClosedAt, evidence, plan, model.Name, user.ID).
			Scan(&d.ID, &d.Revision); err != nil {
			return err
		}
		validated.Plan = plan
		if err := m.savePlan(ctx, tx, &d, validated, findings); err != nil {
			return err
		}
		out, err = m.auditDraft(ctx, tx, user, d.ID, AuditExtract)
		return err
	})
	return out, err
}

const summaryColumns = `r.id, r.skill_name, r.revision, coalesce(r.plan->>'title', ''), r.component, r.status, r.executable,
	r.source_change_id, r.source_outcome, coalesce(nullif(a.display_name, ''), a.username), r.author_id,
	coalesce(nullif(b.display_name, ''), b.username, ''), r.content_digest, r.created_at, r.updated_at, r.published_at, r.archived_at,
	jsonb_array_length(jsonb_path_query_array(r.findings, '$[*] ? (@.level == "error")')),
	jsonb_array_length(jsonb_path_query_array(r.findings, '$[*] ? (@.level == "warning")'))`

const revisionUsers = ` FROM change_skill_revisions r JOIN users a ON a.id = r.author_id
	LEFT JOIN users b ON b.id = r.reviewer_id `

func (s *Summary) scanFields() []any {
	return []any{&s.ID, &s.SkillName, &s.Revision, &s.Title, &s.Component, &s.Status, &s.Executable,
		&s.SourceChangeID, &s.SourceOutcome, &s.Author, &s.AuthorID, &s.Reviewer, &s.ContentDigest,
		&s.CreatedAt, &s.UpdatedAt, &s.PublishedAt, &s.ArchivedAt, &s.ErrorCount, &s.WarningCount}
}

func (m *Module) List(ctx context.Context, status string, changeID int64) ([]Summary, error) {
	rows, err := m.pool.Query(ctx, `SELECT `+summaryColumns+revisionUsers+`
		WHERE ($1 = '' OR r.status = $1) AND ($2::bigint = 0 OR r.source_change_id = $2)
		ORDER BY r.updated_at DESC, r.id DESC LIMIT 100`, status, changeID)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Summary, error) {
		var s Summary
		err := row.Scan(s.scanFields()...)
		if s.Status == StatusDraft {
			expires := m.expiresAt(s.UpdatedAt)
			s.ExpiresAt = &expires
		}
		return s, err
	})
	if items == nil && err == nil {
		items = []Summary{}
	}
	return items, err
}

type draftRow struct {
	Draft
	closedAt time.Time
	from, to string
}

func (d draftRow) sourceID() int64 {
	if d.SourceChangeID != nil {
		return *d.SourceChangeID
	}
	var prov Provenance
	_ = json.Unmarshal([]byte(d.Files[FileProvenance]), &prov)
	return prov.SourceChangeID
}

func (m *Module) readDraft(ctx context.Context, tx pgx.Tx, user auth.User, id int64, lock bool) (draftRow, error) {
	var d draftRow
	query := `SELECT ` + summaryColumns + `, r.plan, r.evidence, r.findings, r.files, r.model, r.archive_note,
		r.source_closed_at, coalesce(c.from_version, ''), coalesce(c.to_version, '')` + revisionUsers + `
		LEFT JOIN change_records c ON c.id = r.source_change_id WHERE r.id = $1`
	if lock {
		query += ` FOR UPDATE OF r`
	}
	fields := append(d.scanFields(), &d.Plan, &d.Evidence, &d.Findings, &d.Files, &d.Model, &d.ArchiveNote,
		&d.closedAt, &d.from, &d.to)
	err := tx.QueryRow(ctx, query, id).Scan(fields...)
	author, admin, draft := user.ID == d.AuthorID, user.Can("admin"), d.Status == StatusDraft
	d.CanEdit, d.CanPublish, d.CanArchive = draft && author, draft && admin && !author, admin || draft && author
	if draft {
		expires := m.expiresAt(d.UpdatedAt)
		d.ExpiresAt = &expires
	}
	return d, err
}

func (m *Module) auditDraft(ctx context.Context, tx pgx.Tx, user auth.User, id int64, action string) (Draft, error) {
	d, err := m.readDraft(ctx, tx, user, id, false)
	if err != nil {
		return Draft{}, err
	}
	detail := map[string]any{"change_id": d.sourceID(), "skill_name": d.SkillName, "revision": d.Revision}
	if action == AuditPublish {
		detail["digest"] = d.ContentDigest
	}
	err = auth.AuditDetailIn(ctx, tx, user.Username, action, "change_skill:"+strconv.FormatInt(id, 10), detail)
	return d.Draft, err
}

func (d draftRow) render(plan Plan) (map[string][]byte, error) {
	prov := Provenance{RevisionID: d.ID, Revision: d.Revision, SourceChangeID: d.sourceID(),
		SourceOutcome: d.SourceOutcome, SourceClosedAt: d.closedAt, Model: d.Model,
		Steps: map[string][]int64{}, Gaps: map[string]int{}, OpenQuestions: plan.OpenQuestions}
	for _, s := range plan.Steps {
		prov.Steps[s.ID] = s.Evidence
	}
	for _, gap := range d.Evidence.Gaps {
		prov.Gaps[gap.Gap]++
	}
	return Render(plan, prov)
}

func (m *Module) savePlan(ctx context.Context, tx pgx.Tx, d *draftRow, v Validation, decoded []Finding) error {
	for i := range v.Plan.Steps {
		step := &v.Plan.Steps[i]
		if slices.ContainsFunc(decoded, func(f Finding) bool { return f.Level == LevelError && f.Step == step.ID }) {
			step.Executable = false
		}
	}
	files, err := d.render(v.Plan)
	if err != nil {
		return err
	}
	findings := append(append([]Finding{}, decoded...), v.Findings...)
	for _, f := range m.library.CheckPackage(d.SkillName, files) {
		if f.Level == skills.LevelError {
			findings = append(findings, Finding{Rule: RuleSchema, Level: LevelError, Field: f.File, Message: f.Message["zh-CN"]})
		}
	}
	executable := v.Executable && !slices.ContainsFunc(findings, func(f Finding) bool { return f.Level == LevelError })
	_, err = tx.Exec(ctx, `UPDATE change_skill_revisions
		SET plan = $2, findings = $3, executable = $4, files = $5, content_digest = $6, updated_at = $7 WHERE id = $1`,
		d.ID, v.Plan, findings, executable, textFiles(files), Digest(files), m.now().UTC())
	return err
}

func lockSkillName(ctx context.Context, tx pgx.Tx, name string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, name)
	return err
}

func (m *Module) Get(ctx context.Context, user auth.User, id int64) (Draft, error) {
	var out Draft
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		out, err = m.auditDraft(ctx, tx, user, id, AuditView)
		return err
	})
	return out, err
}

func (m *Module) Update(ctx context.Context, user auth.User, id int64, plan Plan, decodeFindings []Finding) (Draft, error) {
	var out Draft
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		d, err := m.readDraft(ctx, tx, user, id, true)
		if err != nil {
			return err
		}
		switch {
		case d.AuthorID == user.ID:
			if plan.ConfigEdits != nil && !maps.Equal(plan.ConfigEdits, d.Plan.ConfigEdits) {
				return ErrNotEditor
			}
			plan.ConfigEdits = d.Plan.ConfigEdits
		case user.Can("admin") && d.Status == StatusDraft && plan.ConfigEdits != nil &&
			slices.ContainsFunc(d.Plan.Steps, func(s PlanStep) bool { return s.Phase == PhaseChange && s.Action == "config.apply" }):
			original, candidate := d.Plan, plan
			original.ConfigEdits, candidate.ConfigEdits = nil, nil
			before, err := json.Marshal(original)
			if err != nil {
				return err
			}
			after, err := json.Marshal(candidate)
			if err != nil {
				return err
			}
			if !bytes.Equal(before, after) {
				return ErrNotEditor
			}
		default:
			return ErrNotEditor
		}
		if d.Status != StatusDraft {
			return ErrNotDraft
		}
		entry, ok := Current().Component(d.Component)
		if !ok {
			return ErrNoComponent
		}
		if plan.Name != d.SkillName {
			decodeFindings = append(slices.Clone(decodeFindings), Finding{Rule: RuleSchema, Level: LevelError,
				Field: "name", Message: "草稿的技能名称不能更改"})
			plan.Name = d.SkillName
		}
		validated := ValidatePlan(ValidateInput{Plan: plan, Entry: entry, Evidence: d.Evidence,
			SourceOutcome: d.SourceOutcome, FromVersion: d.from, ToVersion: d.to})
		if err := m.savePlan(ctx, tx, &d, validated, decodeFindings); err != nil {
			return err
		}
		out, err = m.auditDraft(ctx, tx, user, id, AuditUpdate)
		return err
	})
	return out, err
}

func (m *Module) Publish(ctx context.Context, user auth.User, id int64, req PublishRequest) (Draft, error) {
	var out Draft
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		d, err := m.readDraft(ctx, tx, user, id, true)
		if err != nil {
			return err
		}
		if d.Status != StatusDraft {
			return ErrNotDraft
		}
		if user.ID == d.AuthorID || !user.Can("admin") {
			return ErrSelfPublish
		}
		files, err := d.render(d.Plan)
		if err != nil {
			return err
		}
		if digest := Digest(files); digest != d.ContentDigest || digest != req.Digest {
			return ErrDigestChanged
		}
		if err := lockSkillName(ctx, tx, d.SkillName); err != nil {
			return err
		}
		now := m.now().UTC()
		if _, err := tx.Exec(ctx, `UPDATE change_skill_revisions
			SET status = 'archived', archived_by = $2, archived_at = $3, archive_note = $4, updated_at = $3
			WHERE skill_name = $1 AND status = 'published'`,
			d.SkillName, user.ID, now, fmt.Sprintf("superseded by revision %d", d.Revision)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE change_skill_revisions
			SET status = 'published', reviewer_id = $2, published_at = $3, updated_at = $3 WHERE id = $1`,
			id, user.ID, now); err != nil {
			return err
		}
		out, err = m.auditDraft(ctx, tx, user, id, AuditPublish)
		if err != nil {
			return err
		}
		err = m.library.InstallFromChange(ctx, user, d.SkillName, files)
		if errors.Is(err, skills.ErrNotFromChange) {
			return ErrNameTaken
		}
		return err
	})
	return out, err
}

func (m *Module) Archive(ctx context.Context, user auth.User, id int64, req ArchiveRequest) (Draft, error) {
	var out Draft
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		d, err := m.readDraft(ctx, tx, user, id, true)
		if err != nil {
			return err
		}
		if !d.CanArchive {
			return ErrNotArchiver
		}
		if d.Status == StatusArchived {
			return ErrNotDraft
		}
		if _, err := tx.Exec(ctx, `UPDATE change_skill_revisions
			SET status = 'archived', archived_at = $2, archived_by = $3, archive_note = $4, updated_at = $2
			WHERE id = $1`, id, m.now().UTC(), user.ID, req.Note); err != nil {
			return err
		}
		out, err = m.auditDraft(ctx, tx, user, id, AuditArchive)
		return err
	})
	return out, err
}

func (m *Module) Purge(ctx context.Context, now time.Time) error {
	_, err := m.pool.Exec(ctx, `DELETE FROM change_skill_revisions WHERE status = 'draft' AND updated_at < $1`,
		now.UTC().AddDate(0, 0, -m.opts.DraftRetentionDays))
	return err
}

// expiresAt is when a draft updated at updated is purged.
func (m *Module) expiresAt(updated time.Time) time.Time {
	return updated.UTC().AddDate(0, 0, m.opts.DraftRetentionDays)
}
