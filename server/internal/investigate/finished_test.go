package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
)

func TestWaivedChecks(t *testing.T) {
	problems := []draftProblem{
		{Code: "ruled_out_uncited", Params: map[string]any{"top": "C1", "top_object": "192.168.10.100"}},
		{Code: "earlier_top_root_cause"},
	}
	memory := []Gap{
		{Code: "tools_missing", Params: map[string]any{"problems": problems}},
		{Code: "check_waived", Params: map[string]any{"problems": problems}},
	}
	raw, err := json.Marshal(memory)
	if err != nil {
		t.Fatal(err)
	}
	var stored []Gap
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	want := []WaivedCheck{
		{Code: "ruled_out_uncited", TopObject: "192.168.10.100"},
		{Code: "earlier_top_root_cause"},
	}
	for _, tc := range []struct {
		name string
		gaps []Gap
	}{{"memory", memory}, {"stored", stored}} {
		t.Run(tc.name, func(t *testing.T) {
			if got := WaivedChecks(tc.gaps); !slices.Equal(got, want) {
				t.Fatalf("waived checks = %+v, want %+v", got, want)
			}
		})
	}
}

func TestEvidenceScopeGroupReplay(t *testing.T) {
	setup(t, llmtest.NewScripted())
	endEarlierIncidents(t)
	testModule.SetGrouping(time.Hour, time.Hour)
	host, service, instance := unique("web"), unique("billing"), unique("db")+":3306"
	start := time.Now().Add(-3 * time.Minute)
	other := alert(t, "ErrorRate", start, false, "service", service, "instance", instance, "severity", "critical")
	main := alert(t, "HostDown", start, false, "host", host, "severity", "error")
	group, _ := groupIDOf(t, main)
	oldGroup, _ := groupIDOf(t, other)
	report, peer := latest(t, main).Report, latest(t, other).Report
	if group == oldGroup || report == nil || peer == nil || peer.Status != StatusQueued {
		t.Fatal("expected two independently queued investigations")
	}
	run := &concurrentRun{}
	run.add(concurrentView{GroupID: group, Investigated: main, InGroup: []alertView{{ID: main}}, Outside: []alertView{{ID: other}}}, true)
	final, _ := json.Marshal(map[string]any{"related": []any{rel(other, RelationCause, "连接被拒绝", "E1")}})
	for _, tc := range []struct {
		name, service, instance string
		at                      time.Time
		attach                  bool
	}{
		{"wrong_object", service + "-copy", instance, start, false},
		{"wrong_window", service, instance, start.Add(-time.Hour), false},
		{"stale_instance", service, instance + "0", start, false},
		{"valid_control", service, instance, start, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			step := agent.Step{Kind: agent.StepTool, Name: "query_logql", Status: agent.StepOK, Ref: "E1", Result: "connection refused",
				Span:    &agent.Span{Start: tc.at, End: tc.at.Add(time.Minute)},
				Targets: []agent.Target{{Labels: map[string]string{"host": host}}, {Labels: map[string]string{"service": tc.service, "instance": tc.instance}}}}
			pending, _ := prepareRelated(final, []agent.Step{step}, run, false)
			attach := testIncidents.PrepareInvestigationAttach(ctx)
			tx, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if err := testIncidents.LockGroupsIn(ctx, tx); err != nil {
				t.Fatal(err)
			}
			guard := func(tx pgx.Tx, id, group, report int64, relation string, observed *incidents.Reason) (int64, *incidents.Reason, error) {
				if !tc.attach || observed == nil {
					t.Fatal("an unsupported citation reached the topology attachment path")
				}
				return attach(tx, id, group, report, relation, observed)
			}
			if _, err := testModule.saveRelated(ctx, tx, report.ID, pending, guard); err != nil {
				t.Fatal(err)
			}
			var effect, status string
			var membership int64
			if err := tx.QueryRow(ctx, `SELECT j.effect, gm.group_id, p.status FROM investigation_related j
				JOIN fault_group_members gm ON gm.incident_id = j.incident_id
				JOIN investigation_reports p ON p.id = $3 WHERE j.report_id = $1 AND j.incident_id = $2`, report.ID, other, peer.ID).
				Scan(&effect, &membership, &status); err != nil {
				t.Fatal(err)
			}
			if tc.attach {
				if effect != "attached" || membership != group || status != StatusSkipped {
					t.Fatalf("valid observation lost: %s, group %d, peer %s", effect, membership, status)
				}
			} else if effect != "suggest_attach" || membership != oldGroup || status != StatusQueued {
				t.Fatalf("unsupported citation changed membership: %s, group %d, peer %s", effect, membership, status)
			}
		})
	}
}

func TestRelatedPublicationIsAtomic(t *testing.T) {
	setup(t, llmtest.NewScripted())
	endEarlierIncidents(t)
	testModule.SetGrouping(time.Hour, time.Hour)
	ctx := t.Context()
	host, service := unique("node"), unique("billing")
	now := time.Now().Add(-2 * time.Minute)
	other := alert(t, "ErrorRate", now.Add(-time.Minute), false, "service", service, "severity", "critical")
	main := alert(t, "HostDown", now, false, "host", host, "severity", "error")
	group, _ := groupIDOf(t, main)
	oldGroup, _ := groupIDOf(t, other)
	r, peer := latest(t, main).Report, latest(t, other).Report
	if group == oldGroup || r == nil || peer == nil || r.Status != StatusQueued || peer.Status != StatusQueued {
		t.Fatal("expected two independently queued investigations")
	}
	// Model a claimed report while the other job still waits for convergence.
	testModule.mu.Lock()
	testModule.active[r.ID] = true
	testModule.mu.Unlock()
	t.Cleanup(func() {
		testModule.mu.Lock()
		delete(testModule.active, r.ID)
		testModule.mu.Unlock()
	})
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET status = 'investigating', started_at = now() WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	run := &concurrentRun{}
	run.add(concurrentView{GroupID: group, Investigated: main, InGroup: []alertView{{ID: main}}, Outside: []alertView{{ID: other}}}, true)
	final, _ := json.Marshal(map[string]any{"related": []any{rel(other, RelationCause, "连接被拒绝", "E1")}})
	steps := []agent.Step{{Kind: agent.StepTool, Name: "query_logql", Status: agent.StepOK, Ref: "E1", Result: "connection refused",
		Span:    &agent.Span{Start: now, End: now.Add(time.Minute)},
		Targets: []agent.Target{{Labels: map[string]string{"host": host, "service": service}}}}}
	f := finished{outcome: outcome{status: StatusInconclusive, gaps: []string{"证据不足"}, reasonParams: map[string]any{paramSeen: []int64{main, other}}}}
	f.related, _ = prepareRelated(final, steps, run, false)
	m := &Module{pool: testPool, incidents: testIncidents, log: testModule.log, loc: time.UTC, language: "zh-CN",
		pages: pages.New(testPool, testModule.log, 180, 20)}
	save := func() error {
		return m.saveInvestigation(ctx, r.ID, f, nil, nil, reportPageInputs{}, reportPageRule{})
	}
	// Inspect the same rows before commit (inside the hook) and after every failure.
	check := func(db llm.Querier, published bool) {
		t.Helper()
		var status, otherStatus, code string
		var membership, owner int64
		var joinedInTime bool
		type effects struct{ judgments, attachAudits, pageAudits, moves, events, versions int }
		var got effects
		err := db.QueryRow(ctx, `SELECT r.status, p.status, p.reason_code, gm.group_id, r.incident_id,
			COALESCE(gm.joined_at <= r.finished_at, false),
			(SELECT count(*) FROM investigation_related WHERE report_id = r.id),
			(SELECT count(*) FROM audit_log WHERE action = 'incident.group_attach_ai' AND detail->>'report' = r.id::text),
			(SELECT count(*) FROM audit_log WHERE action = 'pages.publish' AND detail->>'source_type' = 'report' AND detail->>'source_id' = r.id::text),
			(SELECT count(*) FROM fault_group_log WHERE incident_id = $3 AND kind = 'joined' AND detail->>'source' = 'investigation'),
			(SELECT count(*) FROM incident_timeline WHERE incident_id = $3 AND code = $4 AND params->>'report' = r.id::text),
			(SELECT current_version FROM pages WHERE report_id = r.id)
			FROM investigation_reports r JOIN investigation_reports p ON p.id = $2
			JOIN fault_group_members gm ON gm.incident_id = $3 WHERE r.id = $1`, r.ID, peer.ID, other, incidents.TimelineGroupAttached).
			Scan(&status, &otherStatus, &code, &membership, &owner, &joinedInTime,
				&got.judgments, &got.attachAudits, &got.pageAudits, &got.moves, &got.events, &got.versions)
		if err != nil {
			t.Fatal(err)
		}
		if published {
			want := effects{judgments: 1, attachAudits: 1, pageAudits: 1, moves: 1, events: 1, versions: 1}
			if status != StatusInconclusive || otherStatus != StatusSkipped || code != "covered" || membership != group ||
				owner != other || !joinedInTime || got != want {
				t.Fatalf("published: %s %s/%s group %d owner %d joined in time %t effects %+v",
					status, otherStatus, code, membership, owner, joinedInTime, got)
			}
		} else if status != StatusInvestigating || otherStatus != StatusQueued || code != peer.ReasonCode || membership != oldGroup ||
			owner != main || got != (effects{}) {
			t.Fatalf("partial publication: %s %s/%s group %d owner %d effects %+v",
				status, otherStatus, code, membership, owner, got)
		}
	}
	// A deleted native page rejects publication.
	if _, err := testPool.Exec(ctx, `INSERT INTO pages (kind, source_type, source_id, visibility, language, deleted_at)
		VALUES ('investigation', 'report', $1, 'platform', 'zh-CN', now())`, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := save(); err == nil {
		t.Fatal("published a deleted page")
	}
	check(testPool, false)
	if _, err := testPool.Exec(ctx, `UPDATE pages SET deleted_at = NULL WHERE report_id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	// Reject only the change of anchor, after the group moved and the report was written.
	if _, err := testPool.Exec(ctx, fmt.Sprintf(`ALTER TABLE investigation_reports ADD CONSTRAINT fail_anchor
		CHECK (id <> %d OR incident_id <> %d) NOT VALID`, r.ID, other)); err != nil {
		t.Fatal(err)
	}
	anchorErr := save()
	if _, err := testPool.Exec(ctx, `ALTER TABLE investigation_reports DROP CONSTRAINT fail_anchor`); err != nil {
		t.Fatal(err)
	}
	var pgErr *pgconn.PgError
	if !errors.As(anchorErr, &pgErr) || pgErr.ConstraintName != "fail_anchor" {
		t.Fatalf("expected a failed change of anchor, got %v", anchorErr)
	}
	check(testPool, false)
	attempts := 0
	m.OnConcluded(func(ctx context.Context, tx pgx.Tx, _ Concluded) error {
		check(tx, true)
		attempts++
		switch attempts {
		case 1: // The statements succeed but the transaction fails during COMMIT.
			_, err := tx.Exec(ctx, `CREATE TEMP TABLE fail_commit (id int UNIQUE DEFERRABLE INITIALLY DEFERRED) ON COMMIT DROP`)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `INSERT INTO fail_commit VALUES (1), (1)`)
			return err
		case 2:
			// Simulate the worker exiting without COMMIT, ROLLBACK or a driver
			// shutdown. Drop only this transaction's disposable test socket.
			if err := tx.Conn().PgConn().Conn().Close(); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	if err := save(); !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("expected a deferred commit failure, got %v", err)
	}
	check(testPool, false)
	if err := save(); err == nil || attempts != 2 {
		t.Fatalf("connection loss did not interrupt the save: %v", err)
	}
	check(testPool, false)
	// The independent report can still be claimed. If it wins the race, the
	// investigation may suggest the move but must leave its group and job alone.
	attach := m.incidents.PrepareInvestigationAttach(ctx)
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := m.incidents.LockGroupsIn(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE investigation_reports SET retry_at = now() WHERE id = $1`, peer.ID); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := claim(ctx, tx, peer.ID); err != nil || !ok || got != other {
		t.Fatalf("independent investigation was lost: %d %t %v", got, ok, err)
	}
	if _, err := m.saveRelated(ctx, tx, r.ID, f.related, attach); err != nil {
		t.Fatal(err)
	}
	var untouched bool
	if err := tx.QueryRow(ctx, `SELECT p.status = 'investigating' AND gm.group_id = $3 AND j.effect = 'suggest_attach'
		FROM investigation_reports p JOIN fault_group_members gm ON gm.incident_id = p.incident_id
		JOIN investigation_related j ON j.incident_id = p.incident_id WHERE p.id = $1 AND j.report_id = $2`,
		peer.ID, r.ID, oldGroup).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("a claimed investigation was merged: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := save(); err != nil {
			t.Fatal(err)
		}
		check(testPool, true)
	}
	if attempts != 3 {
		t.Fatalf("publication was repeated: %d attempts", attempts)
	}
}

func TestConcludedCarriesSystemGaps(t *testing.T) {
	setup(t, nil)
	report := seedReport(t, StatusAwaitingReview)
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	const gaps = `[{"code":"tools_missing"},{"code":"check_waived","params":{"problems":[{"code":"ruled_out_uncited","params":{"top":"C1","top_object":"192.168.10.100"}}]}}]`
	if _, err := tx.Exec(ctx, `UPDATE investigation_reports SET system_gaps = $2 WHERE id = $1`, report.ID, gaps); err != nil {
		t.Fatal(err)
	}
	var got []Concluded
	var module Module
	module.OnConcluded(func(_ context.Context, _ pgx.Tx, c Concluded) error {
		got = append(got, c)
		return nil
	})
	if err := module.concluded(ctx, tx, report.ID); err != nil {
		t.Fatal(err)
	}
	want := []WaivedCheck{{Code: "ruled_out_uncited", TopObject: "192.168.10.100"}}
	if len(got) != 1 || got[0].ReportID != report.ID || len(got[0].SystemGaps) != 2 ||
		got[0].SystemGaps[0].Code != "tools_missing" || !slices.Equal(WaivedChecks(got[0].SystemGaps), want) {
		t.Fatalf("concluded hooks got %+v", got)
	}
}
