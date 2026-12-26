package pages

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/jobs"
)

type Service struct {
	pool          *pgxpool.Pool
	log           *slog.Logger
	retentionDays int
	maxVersions   int
	timezone      string
	subscriptions subscriptionNotifier
}

func New(pool *pgxpool.Pool, log *slog.Logger, retentionDays, maxVersions int) *Service {
	return &Service{pool: pool, log: log, retentionDays: retentionDays, maxVersions: maxVersions}
}

func (s *Service) SetLocation(location *time.Location) { s.timezone = location.String() }

type Receipt struct {
	PageID   int64    `json:"page_id"`
	Version  int      `json:"version"`
	Path     string   `json:"path"`
	Dropped  []string `json:"dropped"`
	Warnings []Issue  `json:"warnings"`
}

// PublishWithReceipt stores an authorized page and returns the fixed version of this publication.
func (s *Service) PublishWithReceipt(ctx context.Context, tx pgx.Tx, in Publication) (Receipt, error) {
	var out Receipt
	if err := s.Publish(ctx, tx, in); err != nil {
		if errors.Is(err, errNotFound) || errors.Is(err, pgx.ErrNoRows) {
			return out, Issue{At: "page_id", Code: "page_not_found", Hint: "choose a page from this conversation"}
		}
		return out, err
	}
	err := tx.QueryRow(ctx, `SELECT p.id, v.version FROM page_publications r
		JOIN pages p ON p.id = r.page_id AND p.deleted_at IS NULL
		JOIN page_versions v ON v.page_id = p.id AND v.publish_key = r.publish_key
		WHERE r.source_type = $1 AND r.source_id = $2 AND r.publish_key = $3`,
		in.SourceType, in.SourceID, in.PublishKey).Scan(&out.PageID, &out.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, Issue{At: "page_id", Code: "page_not_found", Hint: "the page or version was removed"}
	}
	out.Path = fmt.Sprintf("/reports/%d", out.PageID)
	out.Dropped = []string{}
	out.Warnings = append([]Issue{}, in.Snapshot.Warnings...)
	return out, err
}

type Publication struct {
	PageID                                     int64
	Kind, SourceType, Status, Language, Object string
	PublishKey, Actor, TemplateKey, MinRole    string
	SourceID, WorkflowID                       int64
	OwnerID, RunID, CreatedBy                  *int64
	Snapshot                                   Snapshot
	Document                                   Document
	LayoutBindings                             map[string]SlotSource
	TemplateVersion                            int
	ReportThreshold                            *IncidentThreshold
	frozenCover                                []byte
}

var errNotFound = errors.New("page not found")
var errForbidden = errors.New("page operation forbidden")

// Publish is called inside the source transaction, after the publisher has authorized and
// resolved the inputs. Locking the source serializes first publication and subsequent versions.
func (s *Service) Publish(ctx context.Context, tx pgx.Tx, in Publication) error {
	if in.SourceID <= 0 || in.PublishKey == "" || in.Actor == "" {
		return errors.New("publication requires source, stable key and actor")
	}
	if in.MinRole == "" {
		in.MinRole = "viewer"
	}
	if in.Language == "" {
		in.Language = "zh-CN"
	}
	var workflowID, publishStep any
	if in.Kind == "brief" {
		if in.WorkflowID <= 0 {
			return errors.New("brief publication requires a workflow")
		}
		if err := lockBriefSeries(ctx, tx, in.WorkflowID, in.PublishKey); err != nil {
			return err
		}
		workflowID, publishStep = in.WorkflowID, in.PublishKey
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"pages:"+in.SourceType+":"+strconv.FormatInt(in.SourceID, 10)); err != nil {
		return err
	}
	var existing int64
	err := tx.QueryRow(ctx, `SELECT page_id FROM page_publications
		WHERE source_type = $1 AND source_id = $2 AND publish_key = $3`,
		in.SourceType, in.SourceID, in.PublishKey).Scan(&existing)
	switch {
	case err == nil:
		if in.PageID != 0 && in.PageID != existing {
			return errNotFound
		}
		if in.Kind == "brief" && in.SourceType == "workflow_run" {
			var version int
			err := tx.QueryRow(ctx, `SELECT v.version FROM pages p JOIN page_versions v
				ON v.page_id = p.id AND v.version = p.current_version
				WHERE p.id = $1 AND p.deleted_at IS NULL AND v.publish_key = $2 FOR UPDATE OF p`,
				existing, in.PublishKey).Scan(&version)
			if err != nil {
				return err
			}
			return s.saveVersion(ctx, tx, existing, version, in)
		}
		return nil
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}

	id, version := in.PageID, 0
	var deletedAt *time.Time
	if id != 0 || native(in.Kind) {
		err = tx.QueryRow(ctx, `SELECT id, current_version, deleted_at FROM pages
			WHERE source_type = $1 AND source_id = $2 AND ($3::bigint = 0 OR id = $3) FOR UPDATE`,
			in.SourceType, in.SourceID, id).Scan(&id, &version, &deletedAt)
		if errors.Is(err, pgx.ErrNoRows) && in.PageID == 0 {
			id = 0
		} else if err != nil {
			return err
		}
	}
	if deletedAt != nil {
		return errNotFound
	}
	if id == 0 {
		visibility := "platform"
		if in.Kind == "conversation" {
			visibility = "private"
		}
		err = tx.QueryRow(ctx, `INSERT INTO pages (kind, source_type, source_id, owner_id, visibility, language, min_role, workflow_id, publish_step)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, in.Kind, in.SourceType, in.SourceID,
			in.OwnerID, visibility, in.Language, in.MinRole, workflowID, publishStep).Scan(&id)
		if err != nil {
			return err
		}
	}
	return s.saveVersion(ctx, tx, id, version+1, in)
}

// RepublishStatus copies the frozen evidence for a review transition, even if steps are gone.
// Its caller holds the source row lock, just as when publishing the initial investigation.
func (s *Service) RepublishStatus(ctx context.Context, tx pgx.Tx, sourceType string, sourceID int64,
	status, publishKey, actor string, createdBy *int64, confirmedBy string, confirmedAt *time.Time) (bool, error) {
	in, err := currentPublication(ctx, tx, sourceType, sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	in.Status, in.PublishKey, in.Actor, in.CreatedBy = status, publishKey, actor, createdBy
	in.Snapshot.Header.ConfirmedBy, in.Snapshot.Header.ConfirmedAt = "", ""
	if status == "confirmed" && confirmedAt != nil {
		in.Snapshot.Header.ConfirmedBy = confirmedBy
		in.Snapshot.Header.ConfirmedAt = confirmedAt.UTC().Format(time.RFC3339Nano)
	}
	return true, s.Publish(ctx, tx, in)
}

func CurrentReportPublication(ctx context.Context, db pageQuerier, reportID int64) (Publication, error) {
	return currentPublication(ctx, db, "report", reportID)
}

func currentPublication(ctx context.Context, db pageQuerier, sourceType string, sourceID int64) (Publication, error) {
	return publicationByID(ctx, db, sourceType, sourceID, 0)
}

func publicationByID(ctx context.Context, db pageQuerier, sourceType string, sourceID, pageID int64) (Publication, error) {
	in := Publication{SourceType: sourceType, SourceID: sourceID}
	var doc, resolved []byte
	err := db.QueryRow(ctx, `SELECT p.id, p.kind, v.language, v.min_role, v.doc, v.resolved, v.object, v.run_id,
		v.template_key, v.template_version, v.cover, v.status, v.layout_bindings, v.report_threshold
		FROM pages p JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE p.source_type = $1 AND p.source_id = $2 AND ($3::bigint = 0 OR p.id = $3) AND p.deleted_at IS NULL`, sourceType, sourceID, pageID).
		Scan(&in.PageID, &in.Kind, &in.Language, &in.MinRole, &doc, &resolved, &in.Object, &in.RunID,
			&in.TemplateKey, &in.TemplateVersion, &in.frozenCover, &in.Status, &in.LayoutBindings, &in.ReportThreshold)
	if err != nil {
		return in, err
	}
	if err := json.Unmarshal(doc, &in.Document); err != nil {
		return in, err
	}
	if pageID != 0 {
		decoder := json.NewDecoder(bytes.NewReader(resolved))
		decoder.UseNumber()
		if err := decoder.Decode(&in.Snapshot); err != nil {
			return in, err
		}
		return in, nil
	}
	return in, json.Unmarshal(resolved, &in.Snapshot)
}

func (s *Service) saveVersion(ctx context.Context, tx pgx.Tx, id int64, version int, in Publication) error {
	if in.Snapshot.Timezone == "" {
		in.Snapshot.Timezone = s.timezone
	}
	if in.Snapshot.Header.ReportNo == "" {
		prefix := "RPT"
		switch in.Kind {
		case "investigation":
			prefix = "INC"
		case "postmortem":
			prefix = "PM"
		}
		in.Snapshot.Header.ReportNo = prefix + "-" + strconv.FormatInt(id, 10)
	}
	if in.Snapshot.Header.GeneratedBy == "" {
		in.Snapshot.Header.GeneratedBy = "Picus"
	}
	if in.Snapshot.Header.Classification == "" {
		in.Snapshot.Header.Classification = "internal"
	}
	doc, err := json.Marshal(in.Document)
	if err != nil {
		return err
	}
	resolved, err := json.Marshal(in.Snapshot)
	if err != nil {
		return err
	}
	if len(doc) > MaxDocumentBytes || len(resolved) > MaxSnapshotBytes {
		return errors.New("page document or snapshot exceeds its storage limit")
	}
	access, err := json.Marshal(accessOf(in.Snapshot))
	if err != nil {
		return err
	}
	cover := in.frozenCover
	if cover == nil {
		cover, err = json.Marshal(makeCover(in.Snapshot.Blocks, in.TemplateKey, in.TemplateVersion))
		if err != nil {
			return err
		}
	}
	versionOfTemplate := in.TemplateVersion
	if in.TemplateKey != "" {
		if IsCustomTemplate(in.TemplateKey) {
			versionOfTemplate = max(1, versionOfTemplate)
		} else {
			t, ok := templateVersion(in.TemplateKey, versionOfTemplate)
			if !ok {
				return fmt.Errorf("unknown page template %q", in.TemplateKey)
			}
			versionOfTemplate = t.Version
		}
	}
	var layoutBindings any
	if in.LayoutBindings != nil {
		layoutBindings = in.LayoutBindings
	}
	written, err := tx.Exec(ctx, `INSERT INTO page_versions
		(page_id, version, doc, resolved, run_id, created_by, publish_key, template_key, template_version, status, object, language, min_role, cover, layout_bindings, report_threshold)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT (page_id, version) DO UPDATE SET doc = EXCLUDED.doc, resolved = EXCLUDED.resolved,
			run_id = EXCLUDED.run_id, template_key = EXCLUDED.template_key, template_version = EXCLUDED.template_version,
			status = EXCLUDED.status, object = EXCLUDED.object, language = EXCLUDED.language, min_role = EXCLUDED.min_role,
			cover = EXCLUDED.cover, layout_bindings = EXCLUDED.layout_bindings, report_threshold = EXCLUDED.report_threshold
			WHERE page_versions.publish_key = EXCLUDED.publish_key`, id, version, doc, resolved, in.RunID, in.CreatedBy,
		in.PublishKey, in.TemplateKey, versionOfTemplate, in.Status, in.Object, in.Language, in.MinRole, cover, layoutBindings, in.ReportThreshold)
	if err != nil {
		return err
	}
	if written.RowsAffected() == 0 {
		return errors.New("page version belongs to another publication")
	}
	receipt, err := tx.Exec(ctx, `INSERT INTO page_publications (source_type, source_id, publish_key, page_id)
		VALUES ($1,$2,$3,$4) ON CONFLICT (source_type, source_id, publish_key) DO NOTHING`, in.SourceType, in.SourceID, in.PublishKey, id)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE pages SET current_version = $2, title = $3, summary = $4, object = $5,
		status = $6, cover = $7, access = $8, updated_at = now(), language = $9, min_role = $10
		WHERE id = $1`, id, version, in.Snapshot.Header.Title, in.Snapshot.Header.Summary, in.Object,
		in.Status, cover, access, in.Language, in.MinRole); err != nil {
		return err
	}
	if receipt.RowsAffected() == 0 {
		return nil
	}
	if err := auth.AuditDetailIn(ctx, tx, in.Actor, "pages.publish", pageTarget(id), map[string]any{
		"version": version, "source_type": in.SourceType, "source_id": in.SourceID,
	}); err != nil {
		return err
	}
	if s.subscriptions != nil {
		return s.subscriptions.QueuePagePublication(ctx, tx, id, version)
	}
	return nil
}

func native(kind string) bool {
	return kind == "investigation" || kind == "inspection" || kind == "postmortem"
}

func pageTarget(id int64) string { return fmt.Sprintf("page:%d", id) }

type maintenanceArgs struct{}

func (maintenanceArgs) Kind() string { return "page_maintenance" }

type maintenanceWorker struct {
	pages    *Service
	backfill []func(context.Context) error
}

func (s *Service) RegisterMaintenance(ctx context.Context, queue *jobs.Queue, backfill ...func(context.Context) error) {
	jobs.AddWorker[maintenanceArgs](queue, maintenanceWorker{s, backfill})
	queue.AddPeriodic(15*time.Minute, maintenanceArgs{})
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		pending, err := queue.UnfinishedArgs(ctx, tx, (maintenanceArgs{}).Kind())
		if err != nil || len(pending) > 0 {
			return err
		}
		return queue.InsertTx(ctx, tx, maintenanceArgs{}, nil)
	}); err != nil {
		s.log.Warn("queue initial page maintenance", "error", err)
	}
}

func (w maintenanceWorker) Work(ctx context.Context, _ *jobs.Job[maintenanceArgs]) error {
	err := w.pages.clean(ctx)
	for _, backfill := range w.backfill {
		err = errors.Join(err, backfill(ctx))
	}
	return err
}

func (s *Service) clean(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Check the deletion/retention predicate on the locked rows again if a restore or publish
		// raced this job. Native pages follow their sources through foreign keys.
		if _, err := tx.Exec(ctx, `WITH expired AS (
			SELECT id FROM pages WHERE deleted_at <= now() - interval '7 days'
				OR (kind IN ('conversation', 'brief') AND deleted_at IS NULL
				    AND updated_at <= now() - make_interval(days => $1))
			ORDER BY id LIMIT 500 FOR UPDATE SKIP LOCKED
		) DELETE FROM pages USING expired WHERE pages.id = expired.id`, s.retentionDays); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `WITH old AS (
			SELECT v.page_id, v.version FROM pages p JOIN page_versions v ON v.page_id = p.id
			WHERE v.version <= p.current_version - $1
			ORDER BY v.page_id, v.version LIMIT 500
			FOR UPDATE OF v SKIP LOCKED
		) DELETE FROM page_versions v USING old WHERE v.page_id = old.page_id AND v.version = old.version`, s.maxVersions)
		return err
	})
}
