package inspections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/pages"
	"picus/internal/textutil"
)

func (m *Module) SetPages(service *pages.Service) { m.pages = service }

func (m *Module) SetPageLanguage(language string) { m.pageLanguage = language }

type inspectionPageRow struct {
	DeviceName     string `json:"device_name"`
	CheckID        string `json:"check_id"`
	Status         string `json:"status"`
	PreviousStatus string `json:"previous_status"`
	Change         string `json:"change"`
}

func (m *Module) publishRunPage(ctx context.Context, tx pgx.Tx, runID int64) error {
	if m.pages == nil {
		return nil
	}
	var name, requestedBy string
	var planned, covered int
	var counts Counts
	var ownerID *int64
	err := tx.QueryRow(ctx, `SELECT t.name, r.triggered_by, r.device_total, r.pass_count, r.warn_count, r.fail_count, r.nodata_count,
		       (SELECT id FROM users WHERE username = r.triggered_by),
		       CASE WHEN r.device_completed IS NOT NULL THEN r.device_covered ELSE
		           (SELECT count(DISTINCT device_id) FROM inspection_results WHERE run_id = r.id AND status <> 'nodata') END
		FROM inspection_runs r JOIN inspection_tasks t ON t.id = r.task_id
		WHERE r.id = $1 AND r.status = 'done'`, runID).
		Scan(&name, &requestedBy, &planned, &counts.Pass, &counts.Warn, &counts.Fail, &counts.NoData, &ownerID, &covered)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `
		WITH previous AS (
		    SELECT earlier.id FROM inspection_runs earlier JOIN inspection_runs selected ON selected.task_id = earlier.task_id
		    WHERE selected.id = $1 AND earlier.status = 'done' AND earlier.id < selected.id
		    ORDER BY earlier.id DESC LIMIT 1
		)
		SELECT r.device_name, r.check_id, r.status, COALESCE(p.status,''),
		    CASE WHEN p.id IS NULL AND previous.id IS NOT NULL THEN 'new'
		         WHEN p.status <> 'pass' AND r.status = 'pass' THEN 'recovered'
		         WHEN (p.status IN ('pass','nodata') AND r.status IN ('warn','fail')) OR
		              (p.status = 'warn' AND r.status = 'fail') THEN 'worse'
		         ELSE '' END
		FROM inspection_results r LEFT JOIN previous ON true
		LEFT JOIN inspection_results p ON p.run_id = previous.id AND p.device_id = r.device_id AND p.check_id = r.check_id
		WHERE r.run_id = $1 AND (r.status <> 'pass' OR p.status <> 'pass' OR (previous.id IS NOT NULL AND p.id IS NULL))
		ORDER BY CASE r.status WHEN 'fail' THEN 0 WHEN 'warn' THEN 1 WHEN 'nodata' THEN 2 ELSE 3 END, r.device_name, r.id
		LIMIT 21`, runID)
	if err != nil {
		return err
	}
	results, err := pgx.CollectRows(rows, pgx.RowToStructByPos[inspectionPageRow])
	if err != nil {
		return err
	}
	language := m.pageLanguage
	if !agent.KnownLanguage(language) {
		language = agent.DefaultLanguage
	}
	doc, snapshot, err := buildRunPage(runID, name, language, counts, planned, covered, results)
	if err != nil {
		return fmt.Errorf("resolve inspection page %d: %w", runID, err)
	}
	// Rule-written summary (报告体系重设计 §5.8, PR-H); no model is called.
	var previous *pages.Snapshot
	if err := pgx.BeginFunc(ctx, tx, func(readTx pgx.Tx) error {
		var previousID int64
		if err := readTx.QueryRow(ctx, `SELECT COALESCE((
			SELECT earlier.id FROM inspection_runs earlier JOIN inspection_runs selected ON selected.task_id = earlier.task_id
			WHERE selected.id = $1 AND earlier.status = 'done' AND earlier.id < selected.id
			ORDER BY earlier.id DESC LIMIT 1
		), 0)`, runID).Scan(&previousID); err != nil {
			return err
		}
		var err error
		previous, err = pages.PreviousSourceSnapshot(ctx, readTx, "inspection_run", previousID)
		return err
	}); err != nil {
		previous = nil
	}
	// A removed target has no check rows. A summary based only on the checks
	// would conceal a coverage gap when all measured checks passed.
	if planned == covered || counts.NoData+counts.Warn+counts.Fail > 0 {
		pages.ApplyRuleSummary(&snapshot, pages.BuildRuleSummary("scheduled-inspection", snapshot, previous,
			pages.SummaryOptions{Language: language, Thresholds: SummaryThresholds()}))
	}
	actor := requestedBy
	if actor == "" {
		actor = "system"
	}
	return m.pages.Publish(ctx, tx, pages.Publication{
		Kind: "inspection", SourceType: "inspection_run", SourceID: runID, OwnerID: ownerID, CreatedBy: ownerID,
		Status: "done", Language: language, Object: name, TemplateKey: "scheduled-inspection", MinRole: "viewer",
		PublishKey: "finished", Actor: actor, Document: doc, Snapshot: snapshot,
	})
}

// SummaryThresholds exposes the fixed percent thresholds of the inspection catalog to the
// rule-written report summaries, so a report and an inspection never disagree on a threshold.
func SummaryThresholds() map[string]pages.SummaryThreshold {
	out := map[string]pages.SummaryThreshold{}
	for _, c := range Checks {
		if c.Unit == "percent" && c.dir == higherWorse && c.Warn != nil && c.Fail != nil {
			out[c.ID] = pages.SummaryThreshold{Warn: *c.Warn, Fail: *c.Fail, Unit: "%"}
		}
	}
	return out
}

func buildRunPage(id int64, task, language string, counts Counts, planned, covered int, rows []inspectionPageRow) (pages.Document, pages.Snapshot, error) {
	ref := fmt.Sprintf("inspection_run:%d", id)
	literal := strings.NewReplacer("{{", "｛｛", "}}", "｝｝")
	title := strings.TrimSpace(literal.Replace(pages.SafeText(task)))
	title = textutil.CutRunes(title, 30)
	state := "unknown"
	summaryKey := "pages.inspection.partial"
	switch {
	case counts.Warn > 0 || counts.Fail > 0:
		state = "abnormal"
		summaryKey = "pages.inspection.issues"
	case counts.NoData == 0 && counts.Pass > 0 && planned == covered:
		state = "normal"
		summaryKey = "pages.inspection.all_passed"
	case counts.Pass == 0:
		state = "empty"
		summaryKey = "pages.inspection.insufficient_data"
	}
	data, err := json.Marshal(struct {
		Counts
		Devices        int                 `json:"devices"`
		CoveredDevices int                 `json:"covered_devices"`
		Coverage       int                 `json:"coverage"`
		Rows           []inspectionPageRow `json:"rows"`
	}{counts, planned, covered, covered, rows})
	if err != nil {
		return pages.Document{}, pages.Snapshot{}, err
	}
	sources := map[string]pages.Source{ref: {
		Ref: ref, Kind: "inspection_run", SourceType: "inspection_run", SourceID: id, MinRole: "viewer",
		State: state, Result: data,
	}}
	header := pages.Header{Title: title, SummaryKey: summaryKey, Refs: []string{ref}}
	if _, _, _, err := pages.Interpolate(title, header.Refs, sources); title == "" || err != nil {
		header.Title, header.TitleKey = "", "pages.inspection.title"
	}
	blocks := []pages.Block{
		{Type: "scorecard", Key: "score", Width: "one-third", Ref: ref, Pick: "inspection"},
		{Type: "stats", Key: "counts", Width: "two-thirds", Cover: true, Items: []pages.Item{
			{LabelKey: "pages.inspection.pass", Ref: ref, Pick: "pass"},
			{LabelKey: "pages.inspection.warn", Ref: ref, Pick: "warn"},
			{LabelKey: "pages.inspection.fail", Ref: ref, Pick: "fail"},
			{LabelKey: "pages.inspection.nodata", Ref: ref, Pick: "nodata"},
		}},
		{Type: "chart", Key: "distribution", Width: "one-third", Cover: true, Ref: ref, Pick: "slices", Kind: "donut"},
	}
	var checklist []pages.Item
	if len(rows) > 0 {
		blocks = append(blocks, pages.Block{Type: "table", Key: "changes", Width: "two-thirds", Cover: true, Ref: ref, Pick: "rows", Limit: 20,
			Columns: []pages.Column{{Key: "device_name"}, {Key: "check_id"}, {Key: "status"}, {Key: "previous_status"}, {Key: "change"}}})
		for _, row := range rows[:min(len(rows), 8)] {
			result := "unknown"
			switch row.Status {
			case StatusPass:
				result = "pass"
			case StatusFail:
				result = "fail"
			}
			text := textutil.CutRunes(literal.Replace(pages.SafeText(row.DeviceName+" · "+row.CheckID)), 60)
			if _, _, _, err := pages.Interpolate(text, []string{ref}, sources); err != nil {
				text = row.CheckID
			}
			checklist = append(checklist, pages.Item{Text: text, Refs: []string{ref}, Result: result})
		}
	} else {
		switch {
		case counts.Pass == 0:
			checklist = []pages.Item{{LabelKey: "pages.inspection.no_conclusive_checks", Result: "unknown", Refs: []string{ref}}}
		case state == "normal":
			checklist = []pages.Item{{LabelKey: "pages.inspection.completed_checks_passed", Result: "pass", Refs: []string{ref}}}
		}
	}
	if len(checklist) > 0 {
		blocks = append(blocks, pages.Block{Type: "checklist", Key: "checks", TitleKey: "pages.inspection.checks", Items: checklist})
	}
	doc := pages.Document{Header: header, Blocks: blocks}
	snapshot, err := pages.Resolve(doc, language, sources)
	return doc, snapshot, err
}

// BackfillPages projects still-retained runs. The inspection run lock also serializes with retention.
func (m *Module) BackfillPages(ctx context.Context) error {
	if m.pages == nil {
		return nil
	}
	rows, err := m.pool.Query(ctx, `SELECT r.id FROM inspection_runs r WHERE r.status = 'done'
		AND NOT EXISTS (SELECT 1 FROM pages p WHERE p.source_type = 'inspection_run' AND p.source_id = r.id)
		ORDER BY r.id DESC LIMIT 20`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	var failures error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			var locked int64
			err := tx.QueryRow(ctx, `SELECT id FROM inspection_runs WHERE id = $1 FOR UPDATE`, id).Scan(&locked)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pages WHERE source_type = 'inspection_run' AND source_id = $1)`, id).Scan(&exists); err != nil || exists {
				return err
			}
			return m.publishRunPage(ctx, tx, id)
		}); err != nil {
			failures = errors.Join(failures, fmt.Errorf("backfill historical inspection %d: %w", id, err))
		}
	}
	return failures
}
