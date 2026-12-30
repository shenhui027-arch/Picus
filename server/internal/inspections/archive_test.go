package inspections

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/pages"
)

func TestArchiveKeepsRunningAndReferencedInspectionEvidence(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, device(1, "web-01", "online"))
	e.devs.setAnswer(func(int64) (any, error) { return edgeAnswer(85), nil })
	reports := pages.New(e.pool, e.mod.log, 180, 20)
	e.mod.SetPages(reports)
	e.handler = httpapi.New(auth.NewService(e.pool), config.Config{}, "test", fstest.MapFS{}, e.mod.log, e.pool.Ping, e.mod, reports)
	viewer, operator := e.login("reader", "viewer"), e.login("operator", "operator")
	body := map[string]any{"name": "晨检", "checks": []TaskCheck{{ID: "disk"}}, "interval_minutes": 60, "enabled": false}
	task := e.createTask(body)
	path := fmt.Sprintf("/api/v1/inspections/tasks/%d", task.ID)
	var first, second Run
	// A disabled task is still available to run manually and to re-enable.
	e.call("POST", path+"/run", nil, http.StatusAccepted, &first)
	if err := e.run(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	body["enabled"] = true
	e.call("PUT", path, body, http.StatusOK, nil)
	e.call("POST", path+"/run", nil, http.StatusAccepted, &second)
	if err := e.mod.plan(ctx, second.ID); err != nil {
		t.Fatal(err)
	}

	// Another report cites the first inspection. Its next version will cite only the second.
	var owner, conversation, reportID int64
	if err := e.pool.QueryRow(ctx, `INSERT INTO assistant_conversations(user_id)
		SELECT id FROM users WHERE username = 'admin' RETURNING user_id, id`).Scan(&owner, &conversation); err != nil {
		t.Fatal(err)
	}
	cite := func(runID int64) {
		t.Helper()
		err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			ref := fmt.Sprintf("inspection_run:%d", runID)
			source, err := pages.ReadNativeSource(ctx, tx, auth.User{ID: owner, Role: "admin"}, ref)
			if err != nil {
				return err
			}
			doc := pages.Document{Header: pages.Header{Title: "巡检摘要", Refs: []string{ref}},
				Blocks: []pages.Block{{Type: "callout", Key: "finding", Title: "磁盘告警", Refs: []string{ref}}}}
			snapshot, err := pages.Resolve(doc, "zh-CN", map[string]pages.Source{ref: source})
			if err != nil {
				return err
			}
			receipt, err := reports.PublishWithReceipt(ctx, tx, pages.Publication{PageID: reportID,
				Kind: "conversation", SourceType: "conversation", SourceID: conversation, OwnerID: &owner, Actor: "admin",
				PublishKey: ref, Document: doc, Snapshot: snapshot})
			reportID = receipt.PageID
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	cite(first.ID)
	var pageID int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM pages WHERE inspection_run_id = $1`, first.ID).Scan(&pageID); err != nil {
		t.Fatal(err)
	}
	native := fmt.Sprintf("/api/v1/pages/%d/versions/1", pageID)
	if rec := e.do("DELETE", path, nil, viewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer archive: %d", rec.Code)
	}
	if rec := e.do("DELETE", path, nil, operator); rec.Code != http.StatusNoContent {
		t.Fatalf("operator archive: %d %s", rec.Code, rec.Body)
	}
	e.call("DELETE", path, nil, http.StatusNotFound, nil)
	e.call("PUT", path, body, http.StatusNotFound, nil)
	e.call("POST", path+"/run", nil, http.StatusNotFound, nil)
	var tasks struct{ Items []Task }
	e.call("GET", "/api/v1/inspections/tasks", nil, http.StatusOK, &tasks)
	var archived Task
	e.call("GET", path, nil, http.StatusOK, &archived)
	if len(tasks.Items) != 0 || archived.ArchivedAt == nil || archived.Enabled || archived.NextRunAt != nil ||
		archived.LastRun == nil || archived.LastRun.Status != "running" || e.auditCount("inspection.task.delete") != 1 {
		t.Fatalf("archive: %+v, list: %+v", archived, tasks)
	}
	if err := e.run(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	cite(second.ID)
	tick := func() {
		t.Helper()
		if err := e.mod.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	var history struct{ Total int }
	e.call("GET", path+"/runs", nil, http.StatusOK, &history)
	if history.Total != 2 || e.detail(second.ID).Run.Status != StatusDone || len(e.detail(first.ID).Results) != 1 {
		t.Fatal("archive interrupted a run, scheduled a new one or removed evidence")
	}
	stats, err := e.mod.loadStats(ctx, time.Now(), time.UTC, 14)
	if err != nil || len(stats.Tasks) != 0 {
		t.Fatalf("archive still appears in task comparisons: %+v, %v", stats.Tasks, err)
	}
	if rec := e.do("GET", native, nil, viewer); rec.Code != http.StatusOK {
		t.Fatalf("viewer cannot read the archived report: %d %s", rec.Code, rec.Body)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE inspection_tasks SET archived_at = now() - interval '91 days' WHERE id = $1`, task.ID)
	exec(`UPDATE inspection_runs SET finished_at = now() - interval '91 days' WHERE task_id = $1`, task.ID)
	tick()
	e.call("GET", native, nil, http.StatusOK, nil)
	e.call("GET", fmt.Sprintf("/api/v1/pages/%d/versions/1", reportID), nil, http.StatusOK, nil)
	// The old citing version and a page subscription both protect the first run.
	exec(`INSERT INTO page_subscriptions(page_id, user_id, start_version) VALUES ($1, $2, 1)`, pageID, owner)
	exec(`DELETE FROM page_versions WHERE page_id = $1 AND version = 1`, reportID)
	tick()
	e.call("GET", native, nil, http.StatusOK, nil)
	exec(`DELETE FROM page_subscriptions WHERE page_id = $1`, pageID)
	tick()
	e.call("GET", native, nil, http.StatusNotFound, nil)
	e.call("GET", path, nil, http.StatusOK, nil)
	if len(e.detail(second.ID).Results) != 1 {
		t.Fatal("current version lost its inspection evidence")
	}
	// A concurrent chat turn pins a specific block. Retention must skip the page while
	// the reference is uncommitted, then preserve it even when the other report is gone.
	exec(`DELETE FROM pages WHERE id = $1`, reportID)
	if err := e.pool.QueryRow(ctx, `SELECT id FROM pages WHERE inspection_run_id = $1`, second.ID).Scan(&pageID); err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		lookup, err := pages.ReadBlockLookup(ctx, tx, auth.User{ID: owner, Role: "admin"}, pageID, 1)
		if err != nil || lookup == nil {
			return fmt.Errorf("read report block: %v", err)
		}
		if _, ok := lookup("score", pages.BlockSlice{}); !ok {
			return fmt.Errorf("inspection score block is unavailable")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO assistant_messages(conversation_id, role, content, page_context)
			VALUES ($1, 'user', '查看评分', jsonb_build_object('selections', jsonb_build_array(
				jsonb_build_object('ref', jsonb_build_object('kind', 'report', 'report',
					jsonb_build_object('id', $2::bigint, 'version', 1, 'key', 'score'))))))`, conversation, pageID); err != nil {
			return err
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return e.mod.tick(wait)
	})
	if err != nil {
		t.Fatal(err)
	}
	tick()
	e.call("GET", fmt.Sprintf("/api/v1/pages/%d/versions/1", pageID), nil, http.StatusOK, nil)
	// A live incident also keeps the underlying result. A stale soft link or a
	// selection pointing at a version that no longer exists must not pin it forever.
	exec(`WITH opened AS (
		INSERT INTO incidents(group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('inspection-archive', '磁盘告警', 'P2', 'firing', now(), now()) RETURNING id
	) UPDATE inspection_results SET incident_id = opened.id FROM opened WHERE run_id = $1`, second.ID)
	exec(`UPDATE assistant_messages SET page_context = jsonb_set(page_context, '{selections,0,ref,report,version}', '99')
		WHERE conversation_id = $1`, conversation)
	tick()
	e.call("GET", path, nil, http.StatusOK, nil)
	exec(`DELETE FROM incidents WHERE id IN (SELECT incident_id FROM inspection_results WHERE run_id = $1)`, second.ID)
	tick()
	e.call("GET", path, nil, http.StatusNotFound, nil)
	if e.auditCount("inspection.purge") != 2 {
		t.Fatal("expected one committed audit record per non-empty purge")
	}
}
