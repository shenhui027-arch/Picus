package investigate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/datasources"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
	"picus/internal/telemetry"
	"picus/internal/topology"
)

func TestReportPagePublicationAndBackfill(t *testing.T) {
	model := llmtest.NewScripted(
		llmtest.Tools(llmtest.Call("", "query_promql", nil)),
		submit(conclusionRootCause, "连接池已满", "E1"),
	)
	setup(t, model)
	testModule.SetPages(pages.New(testPool, testModule.log, 180, 20))
	t.Cleanup(func() { testModule.SetPages(nil) })
	ctx := context.Background()
	report := settled(t, fire(t, "critical"))
	if report.Status != StatusAwaitingReview || report.RunID == nil {
		t.Fatalf("report did not finish: %+v", report)
	}
	var pageID int64
	var ver int
	err := testPool.QueryRow(ctx, `SELECT id, current_version FROM pages
		WHERE source_type = 'report' AND source_id = $1 AND status = 'awaiting_review'`, report.ID).
		Scan(&pageID, &ver)
	if err != nil || ver != 1 {
		t.Fatalf("completion did not publish version 1: %d, %v", ver, err)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM agent_steps WHERE run_id = $1`, *report.RunID); err != nil {
		t.Fatal(err)
	}
	if status, raw := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/confirm", report.ID), map[string]string{}); status != http.StatusOK {
		t.Fatalf("confirm: %d %s", status, raw)
	}
	var frozen bool
	err = testPool.QueryRow(ctx, `SELECT initial.resolved::jsonb =
		(reviewed.resolved::jsonb #- '{header,confirmed_by}' #- '{header,confirmed_at}')
		AND reviewed.resolved->'header'->>'confirmed_by' <> ''
		AND (reviewed.resolved->'header'->>'confirmed_at')::timestamptz = r.reviewed_at
		FROM pages p JOIN page_versions initial ON initial.page_id = p.id AND initial.version = 1
		JOIN page_versions reviewed ON reviewed.page_id = p.id AND reviewed.version = p.current_version
		JOIN investigation_reports r ON r.id = p.source_id
		WHERE p.id = $1 AND reviewed.version = 2 AND reviewed.status = 'confirmed'`, pageID).Scan(&frozen)
	if err != nil || !frozen {
		t.Fatalf("review did not preserve the frozen observations: %t, %v", frozen, err)
	}

	var legacyID int64
	err = testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, refutation, finished_at)
		VALUES ($1, 'manual', 'awaiting_review', '旧结论', '旧核验原文', now()) RETURNING id`, report.IncidentID).Scan(&legacyID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := testModule.BackfillPages(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var raw []byte
	err = testPool.QueryRow(ctx, `SELECT v.doc FROM pages p JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE p.source_type = 'report' AND p.source_id = $1 AND p.current_version = 1`, legacyID).Scan(&raw)
	if err != nil {
		t.Fatalf("historical report was not backfilled once: %v", err)
	}
	doc := decode[pages.Document](t, raw)
	if !slices.ContainsFunc(doc.Blocks, func(b pages.Block) bool { return b.Key == "context" && strings.Contains(b.Body, "旧核验原文") }) {
		t.Fatalf("missing legacy details: %+v", doc.Blocks)
	}
}

func TestBackfilledReportPageUsesRecoveryKnownAtFinish(t *testing.T) {
	setup(t, nil)
	ctx := t.Context()
	testModule.SetPages(pages.New(testPool, testModule.log, 180, 20))
	t.Cleanup(func() { testModule.SetPages(nil) })
	r := seedRecordedRecovery(t)
	// Later lines with old occurrence times must not use up the limit of visible lines.
	if _, err := testPool.Exec(ctx, `INSERT INTO incident_timeline (incident_id, at, observed_at, kind, text)
		SELECT $1, $2, $3, 'human', 'later evidence' FROM generate_series(1, 120)`,
		r.incidentID, r.actual, r.received.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		minute   int
		at       time.Time
		codes    []string
		knownEnd bool
	}{
		{name: "before reconciliation", minute: 5},
		{"after reconciliation", 15, r.reconciled, []string{incidents.TimelineAutoReconciled, incidents.TimelineAlertReconciled}, false},
		{"after notification", 21, r.actual, []string{incidents.TimelineAutoResolved, incidents.TimelineAlertRecovered}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			finish := r.start.Add(time.Duration(tc.minute) * time.Minute)
			var reportID int64
			if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, finished_at)
				VALUES ($1, 'manual', 'awaiting_review', 'CPU saturation', $2) RETURNING id`, r.incidentID, finish).Scan(&reportID); err != nil {
				t.Fatal(err)
			}
			if err := testModule.BackfillPages(ctx); err != nil {
				t.Fatal(err)
			}
			var raw []byte
			if err := testPool.QueryRow(ctx, `SELECT v.resolved FROM pages p JOIN page_versions v
				ON v.page_id = p.id AND v.version = p.current_version WHERE p.source_type = 'report' AND p.source_id = $1`, reportID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			snapshot := decode[pages.Snapshot](t, raw)
			period := snapshot.Header.Period
			if (period != nil) != tc.knownEnd || period != nil && period.End != r.actual.Format(time.RFC3339Nano) {
				t.Fatalf("period at %v: %+v", finish, period)
			}
			i := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "timeline" })
			if i < 0 {
				t.Fatal("missing report timeline")
			}
			wire, err := json.Marshal(snapshot.Blocks[i].Data)
			if err != nil {
				t.Fatal(err)
			}
			data := decode[struct {
				Events []struct {
					At       int64  `json:"at"`
					Label    string `json:"label"`
					LabelKey string `json:"label_key"`
				} `json:"events"`
			}](t, wire)
			var codes []string
			var opened bool
			for _, event := range data.Events {
				if event.Label == "later evidence" {
					t.Fatalf("timeline contains evidence after %v: %+v", finish, event)
				}
				code := strings.TrimPrefix(event.LabelKey, incidentTimelineLabelPrefix)
				switch code {
				case incidents.TimelineAlertCreated:
					opened = true
				case incidents.TimelineAutoReconciled, incidents.TimelineAlertReconciled, incidents.TimelineAutoResolved, incidents.TimelineAlertRecovered:
					if event.At != tc.at.UnixMilli() {
						t.Fatalf("recovery %s in the report occurred at %d, want %v", code, event.At, tc.at)
					}
					codes = append(codes, code)
				}
			}
			if !opened || !slices.Equal(codes, tc.codes) {
				t.Fatalf("timeline at %v: opened=%t, recovery codes=%v, want %v", finish, opened, codes, tc.codes)
			}
		})
	}
}

func TestReportPageAlertValue(t *testing.T) {
	start := time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC)
	early, late, end := start.Add(time.Minute), start.Add(2*time.Minute), start.Add(3*time.Minute)
	sample := func(at time.Time, rule, metric, value, unit, threshold string) reportAlertValue {
		return reportAlertValue{At: at, Rule: rule,
			Annotations: map[string]string{"metric": metric, "peak": value, "unit": unit, "threshold": threshold}}
	}
	const (
		metric = "request_duration"
		rule   = "HighLatency"
		peak   = "pages.metrics.incident_peak"
		latest = "pages.metrics.latest_alert_value"
	)
	earlyMS := sample(early, rule, metric, "900", "ms", "800")
	lateMS := sample(late, rule, metric, "400", "ms", "300")
	type testCase struct {
		name, label, unit string
		alerts            []reportAlertValue
		value, threshold  float64
		at                time.Time
	}
	cases := []testCase{
		{"earlier value is the peak", peak, "ms", []reportAlertValue{lateMS, earlyMS}, 900, 800, early},
		{"different units", latest, "s", []reportAlertValue{sample(late, rule, metric, "0.4", "s", "0.3"), earlyMS}, 0.4, 0.3, late},
		{"different rules", latest, "ms", []reportAlertValue{sample(late, "OtherRule", metric, "400", "ms", "300"), earlyMS}, 400, 300, late},
		{"only one sample", latest, "ms", []reportAlertValue{lateMS}, 400, 300, late},
		{"metric identifies samples without a rule", peak, "ms", []reportAlertValue{sample(late, "", metric, "400", "ms", "300"), earlyMS}, 900, 800, early},
		{"invalid latest sample", latest, "ms", []reportAlertValue{sample(late, rule, metric, "NaN", "ms", "300"), earlyMS}, 900, 800, early},
	}
	checkSnapshot := func(t *testing.T, snapshot pages.Snapshot, tc testCase) {
		t.Helper()
		for _, block := range snapshot.Blocks {
			if block.Key != "metrics" {
				continue
			}
			var data struct {
				Items []pages.ResolvedField `json:"items"`
			}
			wire, err := json.Marshal(block.Data)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(wire, &data); err != nil {
				t.Fatal(err)
			}
			var got, threshold pages.ResolvedField
			for _, field := range data.Items {
				switch field.Pick {
				case "metric_peak":
					got = field
				case "metric_threshold":
					threshold = field
				}
			}
			if got.LabelKey != tc.label || got.LabelParams["at"] != tc.at.Format(time.RFC3339Nano) ||
				got.LabelParams["metric"] != " · "+metric || got.Value != tc.value || got.Unit != tc.unit ||
				threshold.Value != tc.threshold || threshold.Unit != tc.unit || got.Compare == nil ||
				got.Compare.Kind != "threshold" || got.Compare.Value != tc.threshold || got.Compare.Unit != tc.unit ||
				got.Compare.Delta != tc.value-tc.threshold {
				t.Fatalf("cover value = %+v, threshold = %+v", got, threshold)
			}
			return
		}
		t.Fatal("missing cover metrics")
	}
	t.Run("selection and rendering", func(t *testing.T) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p, threshold, isWindowMaximum := selectReportPeak(tc.alerts, reportPageRule{})
				r := Report{ID: 1, IncidentID: 1, Status: StatusAwaitingReview}
				_, snapshot, err := buildReportPage(r, nil, "请求延迟", "", "zh-CN", nil, pages.ReportPage{Peak: p, Threshold: threshold}, isWindowMaximum, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				checkSnapshot(t, snapshot, tc)
			})
		}
	})
	t.Run("database publication", func(t *testing.T) {
		setup(t, nil)
		testModule.SetPages(pages.New(testPool, testModule.log, 180, 20))
		t.Cleanup(func() { testModule.SetPages(nil) })
		ctx := context.Background()
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var incidentID, reportID int64
				err := testPool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
					VALUES ($1, '请求延迟', 'P2', 'firing', $2, $3) RETURNING id`,
					tc.name, early.Add(30*time.Second), end).Scan(&incidentID)
				if err != nil {
					t.Fatal(err)
				}
				alerts := append(slices.Clone(tc.alerts),
					sample(start.Add(-time.Second), rule, metric, "1000", "ms", "800"),
					sample(end.Add(time.Second), rule, metric, "2000", "ms", "800"))
				for i, alert := range alerts {
					_, err := testPool.Exec(ctx, `INSERT INTO incident_alerts (incident_id, fingerprint, status, labels, annotations, starts_at)
						VALUES ($1, $2, 'firing', $3, $4, $5)`, incidentID, fmt.Sprint(i),
						map[string]string{"alertname": alert.Rule}, alert.Annotations, alert.At)
					if err != nil {
						t.Fatal(err)
					}
				}
				err = testPool.QueryRow(ctx, `INSERT INTO investigation_reports
					(incident_id, trigger, status, root_cause, window_start, window_end, finished_at)
					VALUES ($1, 'manual', 'awaiting_review', '请求延迟上涨', $2, $3, $4) RETURNING id`,
					incidentID, start, end, end.Add(time.Minute)).Scan(&reportID)
				if err != nil {
					t.Fatal(err)
				}
				if err := testModule.BackfillPages(ctx); err != nil {
					t.Fatal(err)
				}
				var raw []byte
				err = testPool.QueryRow(ctx, `SELECT v.resolved FROM pages p JOIN page_versions v
					ON v.page_id = p.id AND v.version = p.current_version
					WHERE p.source_type = 'report' AND p.source_id = $1`, reportID).Scan(&raw)
				if err != nil {
					t.Fatal(err)
				}
				checkSnapshot(t, decode[pages.Snapshot](t, raw), tc)
			})
		}
	})
}

func TestStructuredReportChecksAndHeadline(t *testing.T) {
	steps := []agent.Step{
		{Kind: agent.StepTool, Status: agent.StepOK, Name: candidatesTool, Ref: "E1",
			Result: `{"verdict":"candidates","candidates":[{"id":"C1","object":"db"}]}`},
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E2",
			Result: `{"mode":"instant","query":"db_connections","items":[{"value":42,"labels":{"service":"db"}}]}`},
	}
	const head = `{"conclusion":"root_cause","candidate":"C1","root_cause":"连接池已满",`
	const evidence = `"evidence":[{"ref":"E2","finding":"查到连接数"}]`
	valid := head + evidence + `,"headline":"连接数达 {{E2:value}}","refutation_checks":[{"check":"核对连接池低负载反例","result":"held","refs":["E2"]}]}`
	if err := check(json.RawMessage(valid), steps); err != nil {
		t.Fatalf("structured submission: %v", err)
	}
	r := Settle(agent.Result{Final: json.RawMessage(valid)}, steps)
	if r.Status != StatusAwaitingReview || r.Headline != "连接数达 {{E2:value}}" || len(r.RefutationChecks) != 1 {
		t.Fatalf("unexpected report: %+v", r)
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"missing verification", head + evidence + `,"headline":"连接数达 {{E2:value}}"}`, "refutation_checks"},
		{"unknown verification citation", strings.Replace(valid, `"refs":["E2"]`, `"refs":["E9"]`, 1), "有效引用"},
		{"candidate alone cannot hold", strings.Replace(valid, `"refs":["E2"]`, `"refs":["E1"]`, 1), "观测依据"},
		{"unregistered selector", strings.Replace(valid, "E2:value", "E2:arbitrary", 1), "interpolation_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := check(json.RawMessage(tc.raw), steps); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("check = %v, want %q", err, tc.want)
			}
		})
	}
	if err := check(json.RawMessage(head+evidence+`,"refutation":"历史核验原文"}`), steps); err != nil {
		t.Fatalf("legacy replay: %v", err)
	}
}

func TestReportPageUsesMaskedFactsAndRetainsLegacyCopy(t *testing.T) {
	now := time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC)
	r := Report{
		ID: 2, IncidentID: 5, Status: StatusAwaitingReview, Candidate: "C1", Agreement: AgreementTop,
		Headline: "连接数达 {{E2:value}}", RootCause: strings.Repeat("连接池已满。", 40), Refutation: "历史核验原文",
		Actions:    []Action{{Kind: "readonly", Title: "核对连接池配置"}},
		FinishedAt: &now, Evidence: []Evidence{{Ref: "E2", Tool: "query_promql", Finding: "连接数已读取"}},
	}
	steps := []agent.Step{
		{Kind: agent.StepTool, Status: agent.StepOK, Name: candidatesTool, Ref: "E1",
			Result: `{"verdict":"candidates","candidates":[{"id":"C1","object":"db","kind":"service","ranks":{"strength":1,"trace":2},"neutral_signals":["trace"]}]}`},
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E2", Concluded: true,
			Result: "工具结论", FullResult: `{"mode":"instant","query":"db_connections","items":[{"value":42}]}`},
	}
	duration, affected, threshold := int64(60), 2, 40.0
	facts := pages.ReportPage{
		DurationSeconds: &duration,
		AffectedCount:   &affected,
		Peak:            &pages.IncidentPeak{Metric: "连接数", Value: 42, At: now.Format(time.RFC3339Nano)},
		Threshold:       &pages.IncidentThreshold{Metric: "连接数", Value: threshold},
	}
	doc, snapshot, err := buildReportPage(r, steps, "数据库连接告警", "db", "zh-CN", []reportEvent{{At: now, Kind: "alert"}}, facts, true, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Header.Title != "连接数达 42" || snapshot.Header.Summary != "连接数达 42" ||
		len(snapshot.Header.Recommendations) != 1 || snapshot.Header.Impact != "故障组涉及 2 个服务。" {
		t.Fatalf("headline was not frozen: %+v", snapshot.Header)
	}
	if !slices.ContainsFunc(doc.Blocks, func(b pages.Block) bool {
		return b.Key == "context" && b.Fold && b.Body == r.RootCause+"\n"+r.Refutation
	}) {
		t.Fatalf("missing legacy refutation: %+v", doc.Blocks)
	}
	if !slices.ContainsFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool {
		return b.Key == "candidates" && slices.Contains(b.Refs, "E1") && b.State == "ok"
	}) {
		t.Fatalf("missing resolved RCA candidates: %+v", snapshot.Blocks)
	}
	got := make(map[string]float64)
	haveActions := false
	for _, block := range snapshot.Blocks {
		switch block.Key {
		case "actions":
			haveActions = block.State == "ok"
		case "metrics":
			for _, field := range block.Data.(map[string]any)["items"].([]pages.ResolvedField) {
				got[field.Pick], _ = field.Value.(float64)
			}
		}
	}
	if !haveActions || len(got) != 4 || got["incident_duration_seconds"] != 60 || got["metric_peak"] != 42 ||
		got["metric_threshold"] != 40 || got["affected_service_count"] != 2 {
		t.Fatalf("missing incident facts or actions: %+v", snapshot.Blocks)
	}
}

func TestReportSnapshotLinksOnlyTheCitedArchive(t *testing.T) {
	run := int64(91)
	r := Report{ID: 12, IncidentID: 5, RunID: &run, Status: StatusAwaitingReview, RootCause: "上游请求失败",
		Evidence: []Evidence{
			{Ref: "E2", StepID: 31, Tool: "query_logql", Finding: "连接超时"},
			{Ref: "E3", Tool: "query_promql", Finding: "历史摘要"},
			{Ref: "E4", StepID: 33, Tool: "read_result"},
			{Ref: "E5", StepID: 34, Tool: "read_result"},
			{Ref: "E6", StepID: 35, Tool: "read_result"},
		}}
	steps := []agent.Step{
		{ID: 31, RunID: run, Kind: agent.StepTool, Status: agent.StepOK, Name: "query_logql", Ref: "E1",
			Result: "digest", FullResult: `{"items":["archived-detail-only"]}`},
		{ID: 32, RunID: run, Kind: agent.StepTool, Status: agent.StepOK, Name: "query_logql", Ref: "E2", Origin: "E1"},
		{ID: 33, RunID: run, Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E4",
			Arguments: json.RawMessage(`{"ref":"E1"}`)},
		{ID: 34, RunID: run + 1, Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E5",
			Arguments: json.RawMessage(`{"ref":"E1"}`)},
		{ID: 35, RunID: run, Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E6",
			Arguments: json.RawMessage(`{"ref":"E7"}`), Result: "archived-detail-only"},
	}
	_, snapshot, err := buildReportPage(r, steps, "服务告警", "api", "zh-CN", nil, pages.ReportPage{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil || bytes.Contains(encoded, []byte("archived-detail-only")) {
		t.Fatalf("snapshot should carry a pointer, not the tool payload: %v", err)
	}
	var saved pages.Snapshot
	if err := json.Unmarshal(encoded, &saved); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		ref, kind string
		stepID    int64
	}{
		{"E2", "query_logql", 31},
		{"E3", "query_promql", 0},
		{"E4", "query_logql", 33},
		{"E5", "query_logql", 0},
		{"E6", "read_result", 35},
	} {
		idx := slices.IndexFunc(saved.Sources, func(s pages.Source) bool { return s.Ref == want.ref })
		if idx < 0 {
			t.Fatalf("snapshot source missing for %s: %+v", want.ref, saved.Sources)
		}
		if got := saved.Sources[idx]; got.SourceID != r.ID || got.Kind != want.kind || got.StepID != want.stepID {
			t.Fatalf("snapshot source for %s = %+v, want %s step %d", want.ref, got, want.kind, want.stepID)
		}
	}
}

func TestReportPageGapCountUsesOnlySavedReportGaps(t *testing.T) {
	r := Report{
		ID: 2, IncidentID: 5, Status: StatusInconclusive,
		Gaps: []string{"没有内存曲线"}, SystemGaps: []Gap{{Code: "tools_missing"}},
	}
	doc, snapshot, err := buildReportPage(r, nil, "数据库连接告警", "db", "zh-CN", nil, pages.ReportPage{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Header.Verdict != "inconclusive" || snapshot.Header.GapCount == nil || *snapshot.Header.GapCount != 2 {
		t.Fatalf("unexpected snapshot header: %+v", snapshot.Header)
	}
	if !slices.ContainsFunc(doc.Blocks, func(b pages.Block) bool {
		return b.Key == "gaps" && slices.ContainsFunc(b.Items, func(i pages.Item) bool {
			return i.LabelKey == "pages.gaps.topology_unavailable"
		})
	}) {
		t.Fatal("the page should still flag the missing topology")
	}
	for _, block := range snapshot.Blocks {
		if block.Key != "process" {
			continue
		}
		for _, field := range block.Data.(map[string]any)["items"].([]pages.ResolvedField) {
			if field.Pick == "gap_count" && field.Value == float64(2) {
				return
			}
		}
	}
	t.Fatalf("want two persisted report gaps: %+v", snapshot.Blocks)
}

func TestPageStepEvidenceState(t *testing.T) {
	for _, tc := range []struct {
		name string
		step agent.Step
		want string
	}{
		{"structured verdict from full result", agent.Step{Concluded: true, Result: "localized conclusion", FullResult: `{"verdict":"no_anomaly"}`}, "normal"},
		{"baseline is not a fault sample", agent.Step{Result: `{"sampling":{"normal":40}}`}, "unknown"},
		{"incomplete fault window", agent.Step{Result: `{"sampling":{"fault_known":8,"slow_threshold_ms":40},"budget":{"incomplete":["late"]}}`}, "unknown"},
		{"confirmed sample", agent.Step{Result: `{"sampling":{"fault_known":2,"slow_threshold_ms":40}}`}, "normal"},
		{"unknown request", agent.Step{Result: `{"sampling":{"fault_known":2,"fault_unknown":1,"slow_threshold_ms":40}}`}, "unknown"},
		{"confirmed error despite partial scan", agent.Step{Result: `{"sampling":{"failed":1},"incomplete":["late"]}`}, "abnormal"},
		{"old conflicting scope", agent.Step{Result: `{"ambiguous_scope":[{"service":"shop"}],"sampling":{"failed":1}}`}, "unknown"},
		{"unverified scope", agent.Step{Result: `{"scope_unverified":true,"verdict":"candidates","candidates":[{"id":"C1"}]}`}, "unknown"},
		{"candidate observations", agent.Step{Result: `{"verdict":"candidates","candidates":[{"id":"C1"}]}`}, "abnormal"},
		{"nested health status", agent.Step{Result: `{"services":[{"status":"degraded"},{"status":"ok"}]}`}, "abnormal"},
		{"service status counts", agent.Step{Result: `{"status_counts":{"ok":2,"down":0}}`}, "normal"},
		{"anomaly flag", agent.Step{Result: `{"items":[{"abnormal":true}]}`}, "abnormal"},
		{"trace failures", agent.Step{Result: `{"returned":2,"traces_with_error":1}`}, "abnormal"},
		{"sampled slow traces", agent.Step{Result: `{"sampling":{"failed":0,"slow":2,"normal":4}}`}, "abnormal"},
		{"log levels", agent.Step{Result: `{"total":3,"levels":[{"level":"info","count":2},{"level":"error","count":1}]}`}, "abnormal"},
		{"observed trace without failures", agent.Step{Result: `{"span_count":4,"error_spans":0}`}, "normal"},
		{"no sampled traces", agent.Step{Result: `{"returned":0,"traces":[],"traces_with_error":0}`}, "empty"},
		{"unavailable observation", agent.Step{Observation: agent.ObservationNoData}, "empty"},
		{"lookup missing", agent.Step{Observation: agent.ObservationNotFound}, "empty"},
		{"empty result collection", agent.Step{Result: `{"items":[]}`}, "empty"},
		{"call failed", agent.Step{Status: agent.StepError, Observation: agent.ObservationNoData}, "error"},
		{"payload failed", agent.Step{Result: `{"status":"failed","items":[]}`}, "error"},
		{"partial scan with no finding", agent.Step{Observation: agent.ObservationPartialScan, Result: `{"returned":0}`}, "unknown"},
		{"partial scan with a finding", agent.Step{Observation: agent.ObservationPartialScan, Result: `{"error_spans":1}`}, "abnormal"},
		{"unknown restart coverage", agent.Step{Result: `{"items":[],"total":0,"coverage":{"state":"unknown"}}`}, "unknown"},
		{"ambiguous scope", agent.Step{Observation: agent.ObservationAmbiguousScope, Result: `{"status":"normal"}`}, "unknown"},
		{"insufficient baseline", agent.Step{Result: `{"verdict":"insufficient_baseline","candidates":[{"id":"C1"}]}`}, "unknown"},
		{"insufficient evidence", agent.Step{Result: `{"verdict":"insufficient_evidence","candidates":[]}`}, "unknown"},
		{"successful metric query without verdict", agent.Step{Status: agent.StepOK, Result: `{"status":"ok","items":[{"value":42}]}`}, "unknown"},
		{"prose alone", agent.Step{Concluded: true, Result: "）无异常：", Summary: "没有数据"}, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.step.Name = "test_tool"
			if got := pageStep("E1", tc.step, 1).State; got != tc.want {
				t.Fatalf("state = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReportPageLogEvidenceState(t *testing.T) {
	const stream = `{service_name="checkout"}`
	const keepInfo = ` | detected_level="info"`
	const dropError = ` != "ERROR"`
	const info = `{"time":1,"line":"INFO checkout started","level":"info"}`
	const failure = `{"time":1,"line":"ERROR checkout failed","level":"error"}`
	quiet := strings.Repeat(info+",", 5) + info
	for _, tc := range []struct {
		name, filter, logs string
		limit              int
		want               string
	}{
		{"filter for INFO", keepInfo, info, 50, "unknown"},
		{"filter out ERROR", dropError, info, 50, "unknown"},
		{"filter for INFO with enough rows", keepInfo, quiet, 50, "unknown"},
		{"filter out ERROR with enough rows", dropError, quiet, 50, "unknown"},
		{"few rows", "", info, 50, "unknown"},
		{"more matching rows", "", quiet + "," + failure, 6, "unknown"},
		{"complete and judged normal", "", quiet, 50, "normal"},
		{"matched ERROR", ` |= "ERROR"`, failure, 50, "abnormal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := http.NewServeMux()
			api.HandleFunc("GET /api/v1/telemetry/logs/query", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"source":"Loki","items":[%s]}`, tc.logs)
			})
			tools := agenttools.Builtin(api, nil, nil)
			i := slices.IndexFunc(tools, func(tool agent.Tool) bool { return tool.Name == "query_logql" })
			if i < 0 {
				t.Fatal("query_logql is not registered")
			}
			tool := tools[i]
			args := fmt.Appendf(nil, `{"query":%q,"limit":%d}`, stream+tc.filter, tc.limit)
			result, err := tool.Run(t.Context(), auth.User{Role: "viewer"}, args)
			if err != nil {
				t.Fatal(err)
			}
			step := agent.Step{Ref: "E1", Kind: agent.StepTool, Name: tool.Name, Status: agent.StepOK,
				Observation: result.Observation, Summary: result.Summary, Result: result.Content}
			if result.Conclusion != "" {
				step.Concluded, step.Result, step.FullResult = true, result.Conclusion, result.Content
			}
			var payload struct {
				Lines []struct{ Line string }
			}
			if err := json.Unmarshal([]byte(result.Content), &payload); err != nil || len(payload.Lines) == 0 {
				t.Fatalf("missing log rows: %s (%v)", result.Content, err)
			}
			finding := payload.Lines[0].Line
			r := Report{ID: 1, IncidentID: 1, Status: StatusAwaitingReview, RootCause: "日志核验",
				Evidence: []Evidence{{Ref: step.Ref, Tool: tool.Name, Finding: finding}}}
			_, snapshot, err := buildReportPage(r, []agent.Step{step}, "日志核验", "checkout", "zh-CN", nil, pages.ReportPage{}, false, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			i = slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "evidence" })
			if i < 0 {
				t.Fatal("snapshot is missing evidence")
			}
			rows := snapshot.Blocks[i].Data.(map[string]any)["rows"].([]map[string]any)
			if len(rows) != 1 || rows[0]["ref"] != step.Ref || rows[0]["finding"] != finding || rows[0]["state"] != tc.want {
				t.Fatalf("evidence rows = %+v, want %s with finding %q and state %q", rows, step.Ref, finding, tc.want)
			}
		})
	}
}

func TestReportPagePreservesEvidenceStatesAndLongTextWithinDocumentBudget(t *testing.T) {
	finding := strings.Repeat("观测到异常。", 50)
	action := strings.Repeat("核对配置。", 40)
	r := Report{ID: 1, IncidentID: 1, Status: StatusAwaitingReview, RootCause: "上游请求失败"}
	var steps []agent.Step
	for i := 1; i <= 20; i++ {
		ref := fmt.Sprintf("E%d", i)
		r.Evidence = append(r.Evidence, Evidence{Ref: ref, Tool: "query_traces", Finding: finding})
		steps = append(steps, agent.Step{Ref: ref, Kind: agent.StepTool, Name: "query_traces", Status: agent.StepOK, Result: `{"returned":2,"traces_with_error":1}`})
	}
	steps[1].Status = agent.StepError
	steps = steps[:19] // The historical citation has no retained step.
	for range 8 {
		r.Actions = append(r.Actions, Action{Title: action, Kind: "readonly"})
	}
	doc, snapshot, err := buildReportPage(r, steps, "上游请求失败", "", "zh-CN", nil, pages.ReportPage{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(doc)
	if err != nil || len(wire) > pages.MaxDocumentBytes {
		t.Fatalf("encoded document: %d bytes, %v", len(wire), err)
	}
	for _, b := range snapshot.Blocks {
		switch b.Key {
		case "evidence":
			rows := b.Data.(map[string]any)["rows"].([]map[string]any)
			if len(rows) != 20 || rows[0]["state"] != "abnormal" || rows[1]["state"] != "error" || rows[19]["state"] != "unknown" {
				t.Fatalf("unexpected evidence rows: %+v", rows)
			}
			for _, row := range rows {
				if row["finding"] != finding {
					t.Fatalf("finding was shortened: %q", row["finding"])
				}
			}
		case "actions":
			items := b.Data.(map[string]any)["items"].([]map[string]any)
			if len(items) != 8 || items[0]["title"] != action {
				t.Fatalf("recommendation was shortened: %+v", items)
			}
		}
	}
	if !slices.ContainsFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "evidence" }) ||
		!slices.ContainsFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "actions" }) {
		t.Fatal("snapshot is missing evidence or actions")
	}
}

func TestReportPageFreezesVerdictAndZeroGaps(t *testing.T) {
	for _, tc := range []struct{ status, root, noFault, verdict string }{
		{StatusAwaitingReview, "连接池已满", "", "root_cause"},
		{StatusRejected, "", "主动探测流量符合预期", "no_fault"},
	} {
		_, snapshot, err := buildReportPage(Report{ID: 2, IncidentID: 5, Status: tc.status, RootCause: tc.root, NoFault: tc.noFault},
			nil, "数据库连接告警", "db", "zh-CN", nil, pages.ReportPage{}, false, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(snapshot.Header)
		if err != nil {
			t.Fatal(err)
		}
		header := decode[pages.ResolvedHeader](t, wire)
		if header.Verdict != tc.verdict || header.GapCount == nil || *header.GapCount != 0 {
			t.Fatalf("unexpected snapshot header: %s", wire)
		}
	}
}

func TestReportPageUsesWalkedTopologyWhenCentreIsNotTheObject(t *testing.T) {
	graph := `{"node":{"id":"7","name":"kafka@node-1:9092"},
		"nodes":[{"id":"7","name":"kafka@node-1:9092","kind":"middleware"},{"id":"9","name":"checkout","kind":"service"}],
		"edges":[{"from_id":"9","to_id":"7","relation":"calls"}]}`
	step := agent.Step{Ref: "E1", Kind: agent.StepTool, Name: "get_topology", Status: agent.StepOK, Result: graph}
	r := Report{ID: 1, IncidentID: 1, Status: StatusAwaitingReview, RootCause: "消息队列实例重启",
		Evidence: []Evidence{{Ref: "E1", Tool: "get_topology", Finding: "checkout 依赖该实例"}}}
	doc, snapshot, err := buildReportPage(r, []agent.Step{step}, "消息队列不可用", "node-1", "zh-CN", nil, pages.ReportPage{}, false, func() pages.Source {
		t.Fatal("a usable tool result must take precedence over the platform lookup")
		return pages.Source{}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(doc.Blocks, func(b pages.Block) bool { return b.Type == "topology" })
	if i < 0 || doc.Blocks[i].Center != "7" || !strings.Contains(string(doc.Blocks[i].Highlight), `"7"`) {
		t.Fatalf("topology block = %+v", doc.Blocks)
	}
	i = slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "topology" })
	if i < 0 || snapshot.Blocks[i].State != "ok" || !slices.Equal(snapshot.Blocks[i].Refs, []string{"E1"}) ||
		snapshot.Blocks[i].Title != "事故拓扑" {
		t.Fatalf("resolved topology = %+v", snapshot.Blocks)
	}
}

func TestReportPagePublicationTopologyProvenance(t *testing.T) {
	const ref = "topology:incident-5"
	const capture = "2026-11-26T02:00:00Z"
	graph := json.RawMessage(`{"node":{"id":1,"name":"checkout"},
		"nodes":[{"id":1,"name":"checkout","kind":"service"},{"id":2,"name":"db","kind":"service"}],
		"edges":[{"from_id":1,"to_id":2,"relation":"calls"}]}`)
	for _, tc := range []struct {
		name, kind, title, titleKey string
	}{
		{"historical", pages.TopologyHistorical, "Incident topology", ""},
		{"reference", pages.TopologyReference, "", "topology.referenceTitle"},
		{"unavailable", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Report{ID: 1, IncidentID: 5, Status: StatusAwaitingReview, RootCause: "slow database"}
			_, snapshot, err := buildReportPage(r, nil, "Checkout latency", "checkout", "en", nil, pages.ReportPage{}, false, func() pages.Source {
				if tc.kind == "" {
					return pages.Source{}
				}
				return pages.Source{Ref: ref, Kind: "topology", MinRole: "viewer", SourceType: "incident", SourceID: r.IncidentID,
					Meta: &pages.SourceMeta{Kind: tc.kind, CapturedAt: capture}, Result: graph}
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Type == "topology" })
			if tc.kind == "" {
				raw, err := json.Marshal(snapshot)
				if i >= 0 || err != nil || !bytes.Contains(raw, []byte("pages.gaps.topology_unavailable")) {
					t.Fatalf("missing topology gap: %s (%v)", raw, err)
				}
				return
			}
			if i < 0 || snapshot.Blocks[i].Title != tc.title || snapshot.Blocks[i].TitleKey != tc.titleKey ||
				!slices.ContainsFunc(snapshot.Sources, func(s pages.Source) bool {
					return s.Ref == ref && s.Meta != nil && s.Meta.Kind == tc.kind && s.Meta.CapturedAt == capture
				}) {
				t.Fatalf("incorrect topology provenance: %+v", snapshot)
			}
		})
	}
}

func TestReportPagePublishesStoredTopologyAndIncidentFacts(t *testing.T) {
	setup(t, nil)
	ctx := t.Context()
	graph := topology.New(testPool, nil, nil, nil, nil, nil, config.Config{}, testModule.log)
	testModule.SetPages(pages.New(testPool, testModule.log, 180, 20))
	testModule.SetPageVisualSources(graph.ReportSubgraph, nil)
	t.Cleanup(func() {
		graph.Stop(context.Background())
		testModule.SetPageVisualSources(nil, nil)
		testModule.SetPages(nil)
	})
	_, err := testPool.Exec(ctx, `INSERT INTO topology_nodes (kind, key, name, manual) VALUES
		('host', 'report-host', 'report-host', true), ('host', 'report-isolated', 'report-isolated', true),
		('service', 'report-db', 'report-db', true)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = testPool.Exec(ctx, `INSERT INTO topology_aliases (node_id, type, value)
		SELECT id, 'ip', '192.0.2.10' FROM topology_nodes WHERE key = 'report-host'`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = testPool.Exec(ctx, `INSERT INTO topology_edges (from_id, to_id, relation, source)
		SELECT s.id, h.id, 'runs_on', 'manual' FROM topology_nodes s, topology_nodes h
		WHERE s.key = 'report-db' AND h.key = 'report-host'`)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Hour)
	finished := start.Add(time.Minute)
	for _, tc := range []struct {
		name, object string
		found        bool
	}{
		{"host alias with neighbour", "192.0.2.10", true},
		{"single node", "report-isolated", false},
		{"unknown object", "report-missing", false},
		{"no object", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var incidentID, reportID int64
			labels := map[string]string{"job": "node-exporter"}
			if tc.found {
				labels["alertname"] = "HostHighCpuUsage"
				labels["service_name"] = "report-db"
			}
			err := testPool.QueryRow(ctx, `INSERT INTO incidents
				(group_key, title, severity, status, service, labels, object, object_kind, started_at, last_seen_at)
				VALUES ($1, '主机告警', 'P2', 'firing', 'node-exporter', $2, $3, 'host', $4, $4) RETURNING id`,
				tc.name, labels, tc.object, start).Scan(&incidentID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.found {
				_, err = testPool.Exec(ctx, `INSERT INTO incident_episodes (incident_id, group_key, started_at, ended_at, ended_by)
					VALUES ($1, $2, $3, $4, 'alert')`, incidentID, tc.name, start, start.Add(30*time.Second))
				if err != nil {
					t.Fatal(err)
				}
				_, err = testPool.Exec(ctx, `INSERT INTO incident_alerts (incident_id, fingerprint, status, annotations, starts_at)
					VALUES ($1, 'report-threshold', 'firing', '{"threshold":"0","unit":"s"}', $2)`, incidentID, start)
				if err != nil {
					t.Fatal(err)
				}
			}
			err = testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, root_cause, object, finished_at)
				VALUES ($1, 'manual', 'awaiting_review', '数据库进程退出', 'report-db', $2) RETURNING id`,
				incidentID, finished).Scan(&reportID)
			if err != nil {
				t.Fatal(err)
			}
			if err := testModule.BackfillPages(ctx); err != nil {
				t.Fatal(err)
			}
			var raw []byte
			err = testPool.QueryRow(ctx, `SELECT v.resolved FROM pages p JOIN page_versions v
				ON v.page_id = p.id AND v.version = p.current_version WHERE p.source_type = 'report' AND p.source_id = $1`,
				reportID).Scan(&raw)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := decode[pages.Snapshot](t, raw)
			found := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "topology" })
			if (found >= 0) != tc.found {
				t.Fatalf("unexpected topology for %q: %+v", tc.object, snapshot.Blocks)
			}
			i := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "metrics" })
			if !tc.found {
				if i >= 0 {
					t.Fatalf("empty metrics card or scrape job counted as service: %+v", snapshot.Blocks[i])
				}
				return
			}
			block := snapshot.Blocks[found]
			ref := fmt.Sprintf("topology:incident-%d", incidentID)
			if block.State != "ok" || block.TitleKey != "topology.referenceTitle" ||
				!slices.Equal(block.Refs, []string{ref}) || !slices.ContainsFunc(snapshot.Sources, func(s pages.Source) bool {
				if s.Ref != ref || s.Meta == nil {
					return false
				}
				captured, err := time.Parse(time.RFC3339Nano, s.Meta.CapturedAt)
				return s.Kind == "topology" && s.MinRole == "viewer" && s.SourceType == "incident" &&
					s.SourceID == incidentID && s.Meta.Datasource == "platform" && s.Meta.Kind == pages.TopologyReference &&
					err == nil && captured.After(finished)
			}) {
				t.Fatalf("platform graph was not frozen with its source: %+v", snapshot)
			}
			nodes := block.Data.(map[string]any)["nodes"].([]any)
			if len(nodes) != 2 {
				t.Fatalf("topology nodes = %v", nodes)
			}
			for _, raw := range nodes {
				if node := raw.(map[string]any); node["highlight"] != true {
					t.Fatalf("fault or root cause node was not highlighted: %v", node)
				}
			}
			if i < 0 {
				t.Fatal("missing incident facts")
			}
			items := snapshot.Blocks[i].Data.(map[string]any)["items"].([]any)
			if len(items) != 3 {
				t.Fatalf("metrics = %v", items)
			}
			want := map[string]float64{"incident_duration_seconds": 30, "metric_threshold": 0, "affected_service_count": 1}
			for _, raw := range items {
				item := raw.(map[string]any)
				value, ok := want[item["pick"].(string)]
				if !ok || item["value"] != value || item["state"] != "ok" {
					t.Fatalf("unexpected metric %v", item)
				}
			}
		})
	}
}

func TestReportTopologyUsesFaultWindowAndStaysFrozenOnRepublish(t *testing.T) {
	setup(t, nil)
	ctx := t.Context()
	graph := topology.New(testPool, nil, nil, nil, nil, nil, config.Config{}, testModule.log)
	testModule.SetPages(pages.New(testPool, testModule.log, 180, 20))
	testModule.SetPageVisualSources(graph.ReportSubgraph, nil)
	t.Cleanup(func() {
		graph.Stop(context.Background())
		testModule.SetPageVisualSources(nil, nil)
		testModule.SetPages(nil)
	})
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	end := start.Add(time.Minute)
	changed := end.Add(time.Minute)
	var checkout, oldDB, newDB int64
	for _, node := range []struct {
		id   *int64
		name string
		at   time.Time
	}{
		{&checkout, "report-checkout-505", start},
		{&oldDB, "report-db-old", start},
		{&newDB, "report-db-new", changed},
	} {
		if err := testPool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, manual, created_at)
			VALUES ('service', $1, $1, true, $2) RETURNING id`, node.name, node.at).Scan(node.id); err != nil {
			t.Fatal(err)
		}
	}
	object := fmt.Sprintf("edge:%d:%d:calls", checkout, oldDB)
	if _, err := testPool.Exec(ctx, `INSERT INTO topology_presence_changes
		(object, from_id, to_id, relation, name, from_state, to_state, at) VALUES
		($1, $2, $3, 'calls', 'report-checkout-505 → report-db-old', '', 'online', $4),
		($1, $2, $3, 'calls', 'report-checkout-505 → report-db-old', 'online', 'removed', $5)`,
		object, checkout, oldDB, start, changed); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO topology_edges (from_id, to_id, relation, source, first_seen_at, last_seen_at)
		VALUES ($1, $2, 'calls', 'manual', $3, $3)`, checkout, newDB, changed); err != nil {
		t.Fatal(err)
	}
	var incidentID, reportID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO incidents
		(group_key, title, severity, status, service, started_at, last_seen_at)
		VALUES ('report-505', 'Checkout latency', 'P2', 'firing', 'report-checkout-505', $1, $2) RETURNING id`,
		start, end).Scan(&incidentID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports
		(incident_id, trigger, status, root_cause, window_start, window_end, finished_at)
		VALUES ($1, 'manual', 'awaiting_review', 'Checkout latency', $2, $3, $3) RETURNING id`,
		incidentID, start, end).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	loadVersion := func(version int) []byte {
		t.Helper()
		var raw []byte
		if err := testPool.QueryRow(ctx, `SELECT v.resolved FROM pages p JOIN page_versions v ON v.page_id = p.id
			WHERE p.source_type = 'report' AND p.source_id = $1 AND v.version = $2`, reportID, version).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	assertTopology := func(raw []byte, kind, expected, unexpected string) {
		t.Helper()
		snapshot := decode[pages.Snapshot](t, raw)
		at := slices.IndexFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "topology" })
		if at < 0 {
			t.Fatalf("missing topology: %s", raw)
		}
		block := snapshot.Blocks[at].Data.(map[string]any)
		nodes, edges := block["nodes"].([]any), block["edges"].([]any)
		if len(nodes) != 2 || len(edges) != 1 ||
			!slices.ContainsFunc(nodes, func(n any) bool { return n.(map[string]any)["name"] == expected }) {
			t.Fatalf("expected only checkout and %q, excluding %q: %+v", expected, unexpected, block)
		}
		if !slices.ContainsFunc(snapshot.Sources, func(s pages.Source) bool {
			return s.Kind == "topology" && s.Meta != nil && s.Meta.Kind == kind && s.Meta.CapturedAt != "" &&
				(kind != pages.TopologyHistorical || s.Meta.WindowStart == start.Format(time.RFC3339) &&
					s.Meta.WindowEnd == end.Format(time.RFC3339))
		}) {
			t.Fatalf("missing %s source: %+v", kind, snapshot.Sources)
		}
	}

	if err := testModule.BackfillPages(ctx); err != nil {
		t.Fatal(err)
	}
	original := loadVersion(1)
	assertTopology(original, pages.TopologyHistorical, "report-db-old", "report-db-new")
	// The presence journal alone no longer identifies the deleted endpoint as a graph node.
	if _, err := testPool.Exec(ctx, `DELETE FROM topology_nodes WHERE id = $1`, oldDB); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/investigations/%d/republish", reportID)
	assertRepublish(t, path, false, 0)
	if !bytes.Equal(loadVersion(1), original) {
		t.Fatal("republish changed the original frozen snapshot")
	}
	var current int
	if err := testPool.QueryRow(ctx, `SELECT current_version FROM pages WHERE source_type = 'report' AND source_id = $1`,
		reportID).Scan(&current); err != nil || current != 1 {
		t.Fatalf("current version = %d, error = %v", current, err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports
		(incident_id, trigger, status, root_cause, window_start, window_end, finished_at)
		VALUES ($1, 'manual', 'awaiting_review', 'Checkout latency', $2, $3, $3) RETURNING id`,
		incidentID, start, end).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	if err := testModule.BackfillPages(ctx); err != nil {
		t.Fatal(err)
	}
	assertTopology(loadVersion(1), pages.TopologyReference, "report-db-new", "report-db-old")
}

func TestReportPageChartThresholdUsesSelectedAlertScope(t *testing.T) {
	start := time.Date(2026, 11, 26, 1, 0, 0, 0, time.UTC)
	sample := func(at time.Time, instance, value string) reportAlertValue {
		return reportAlertValue{
			At: at, Rule: "HighLoad",
			Labels:      map[string]string{"instance": instance, "job": "node", "alertname": "HighLoad", "severity": "warning"},
			Annotations: map[string]string{"metric": "node_load1", "peak": value, "threshold": "4", "unit": "count"},
		}
	}
	rule := reportPageRule{name: "HighLoad", expr: "node_load1 > 4"}
	peak, threshold, maximum := selectReportPeak([]reportAlertValue{
		sample(start.Add(time.Minute), "node-2", "5"), sample(start, "node-1", "7"),
	}, rule)
	report := Report{ID: 1, IncidentID: 1, Status: StatusAwaitingReview}
	var steps []agent.Step
	sources := make(map[string]pages.Source)
	for i, instance := range []string{"node-1", "node-2"} {
		ref := fmt.Sprintf("E%d", i+1)
		query := fmt.Sprintf(`node_load1{job="node",instance=%q}`, instance)
		steps = append(steps, agent.Step{Ref: ref, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK,
			Result: fmt.Sprintf(`{"query":%q,"mode":"range"}`, query)})
		sources["prom:"+ref] = pages.Source{Kind: "platform", MinRole: "viewer",
			Result: json.RawMessage(fmt.Sprintf(`{"series":[{"labels":{"instance":%q},"samples":[[1000,2],[2000,7]]}]}`, instance))}
		report.Evidence = append(report.Evidence, Evidence{Ref: ref, Tool: "query_promql"})
	}
	_, snapshot, err := buildReportPage(report, steps, "High load", "node-1", "en", nil,
		pages.ReportPage{Peak: peak, Threshold: threshold}, maximum, nil, sources)
	if err != nil {
		t.Fatal(err)
	}
	charts := 0
	for _, block := range snapshot.Blocks {
		if block.Type == "chart" {
			charts++
			_, hasLine := block.Data.(map[string]any)["threshold"]
			if block.State != "ok" || hasLine != (block.Key == "metric-1") {
				t.Fatalf("unexpected chart for selected alert: %+v", block)
			}
		}
	}
	if charts != 2 {
		t.Fatalf("published %d charts, want both alert and comparison curves", charts)
	}
}

func TestReportPageUsesCitedSeriesPeak(t *testing.T) {
	step := agent.Step{Ref: "E1", Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK,
		Result: `{"query":"node_memory_MemAvailable_bytes","mode":"range","series":[{"points":40,"max":100,"samples":[[1,70],[40,80]]}]}`}
	report := Report{ID: 1, IncidentID: 1, Status: StatusAwaitingReview,
		Evidence: []Evidence{{Ref: "E1", Tool: "query_promql", Finding: "已查询内存"}}}
	_, snapshot, err := buildReportPage(report, []agent.Step{step}, "内存告警", "", "en", nil, pages.ReportPage{}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range snapshot.Blocks {
		if block.Key == "metrics" {
			items := block.Data.(map[string]any)["items"].([]pages.ResolvedField)
			if !slices.Contains(block.Refs, "E1") || len(items) != 1 || items[0].Pick != "metric_peak" ||
				items[0].Value != float64(100) || items[0].Unit != "bytes" || !strings.HasPrefix(items[0].Label, "Observed peak") {
				t.Fatalf("series peak was not published with its source: %+v", block)
			}
			return
		}
	}
	t.Fatal("missing observed peak")
}

func TestReportPageFetchesAndFreezesCitedPrometheusSamples(t *testing.T) {
	start := time.Date(2026, 11, 26, 1, 0, 0, 0, time.UTC)
	end := start.Add(203 * 15 * time.Second)
	window := fmt.Sprintf(`,"window":{"start":%q,"end":%q}`, start.Format(time.RFC3339), end.Format(time.RFC3339))
	calls := make(chan url.Values, 8)
	queryP99 := `histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket[5m])))`
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/v1/query_range" || req.ParseForm() != nil {
			t.Errorf("unexpected Prometheus request: %s", req.URL)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		calls <- req.Form
		w.Header().Set("Content-Type", "application/json")
		if req.Form.Get("query") == "broken_metric" {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"status":"error","errorType":"unavailable","error":"offline"}`)
			return
		}
		var matrix []any
		if req.Form.Get("query") == queryP99 {
			points := make([][2]any, 204)
			for i := range points {
				points[i] = [2]any{start.Unix() + int64(i)*15, fmt.Sprint(i)}
			}
			matrix = append(matrix, map[string]any{"metric": map[string]string{"service": "checkout"}, "values": points})
			matrix = append(matrix, map[string]any{"metric": map[string]string{"service": "sparse"}, "values": [][2]any{points[0], points[len(points)-1]}})
		} else {
			matrix = []any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": matrix}})
	}))
	t.Cleanup(prom.Close)
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	cfg := config.Config{Components: []config.Component{{Name: "Prometheus", URL: prom.URL}}}
	sources := datasources.New(nil, nil, cfg, log)
	metrics := telemetry.New(cfg, log)
	metrics.UseSources(sources)
	m := Module{api: httpapi.ReadOnly(metrics), pageSources: sources, log: log}
	report := Report{ID: 124, IncidentID: 1, Status: StatusAwaitingReview, Headline: "Checkout latency rose"}
	var steps []agent.Step
	for i, q := range []string{`up{password="[REDACTED]"}`, "broken_metric", "broken_metric", "empty_metric", queryP99, "over_limit"} {
		ref := fmt.Sprintf("E%d", i+1)
		fields := window
		if q == "empty_metric" || q == queryP99 {
			fields = ""
		}
		source := ""
		if q == queryP99 {
			source = "retired-prometheus:9090"
		}
		span := &agent.Span{Start: start, End: end}
		if q == "broken_metric" {
			span = &agent.Span{Start: start.Add(-time.Hour), End: end}
		}
		steps = append(steps, agent.Step{Ref: ref, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Span: span,
			Result: fmt.Sprintf(`{"query":%q,"source":%q,"mode":"range","step_seconds":15,"series":[{"points":204,"first":0,"last":203,"max":203}]%s}`, q, source, fields)})
		report.Evidence = append(report.Evidence, Evidence{Ref: ref, Tool: "query_promql"})
	}
	slices.Reverse(steps)
	charts, failed := m.reportChartSources(context.Background(), report, steps, nil, "")
	if len(calls) != 3 || failed != 1 || len(charts) != 1 || charts["prom:E5"].MinRole != "viewer" ||
		charts["prom:E5"].Meta.Datasource != sources.Source("Prometheus").Label {
		t.Fatalf("Prometheus calls = %d, failed = %d, chart sources = %v", len(calls), failed, charts)
	}
	if got := logs.String(); strings.Count(got, "requery report chart") != 1 ||
		!strings.Contains(got, `level=WARN msg="requery report chart" report=124 ref=E2 datasource=`+sources.Source("Prometheus").Label) ||
		!strings.Contains(got, "offline") {
		t.Fatalf("missing report chart warning: %s", got)
	}
	for _, query := range []string{"broken_metric", "empty_metric", queryP99} {
		params := <-calls
		if params.Get("query") != query || params.Get("start") != fmt.Sprint(start.Unix()) ||
			params.Get("end") != fmt.Sprint(end.Unix()) || params.Get("step") != "15" {
			t.Fatalf("unexpected replay parameters for %s: %v", query, params)
		}
	}
	_, snapshot, err := buildReportPage(report, steps, "High latency", "checkout", "en", nil, pages.ReportPage{}, false, nil, charts)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	frozen := decode[pages.Snapshot](t, wire)
	var plotted []pages.ResolvedBlock
	for _, b := range frozen.Blocks {
		if b.Type == "chart" {
			plotted = append(plotted, b)
		}
	}
	if len(plotted) != 1 || plotted[0].State != "ok" || !slices.Contains(plotted[0].Refs, "prom:E5") {
		t.Fatalf("unexpected frozen charts: %+v", plotted)
	}
	line := plotted[0].Data.(map[string]any)["series"].([]any)[0].(map[string]any)
	points := line["points"].([]any)
	if len(points) != 204 || points[203].([]any)[1] != float64(203) {
		t.Fatalf("frozen points = %d, want 204 with last value 203", len(points))
	}
	var chart struct{ Series []telemetry.RangeSeries }
	raw, _ := json.Marshal(plotted[0].Data)
	if err := json.Unmarshal(raw, &chart); err != nil || len(chart.Series) != 2 {
		t.Fatalf("missing frozen series: %v", err)
	}
	full, sparse := chart.Series[0], chart.Series[1]
	want := [2]float64{float64(start.UnixMilli() + 15000), float64(end.UnixMilli() - 15000)}
	if full.Coverage == nil || full.Coverage.Gaps == nil || full.Coverage.Partial ||
		sparse.StepMS != 15000 || sparse.Coverage == nil || !sparse.Coverage.Partial || !slices.Equal(sparse.Coverage.Gaps, [][2]float64{want}) {
		t.Fatalf("replayed coverage: continuous=%+v, sparse=%+v", full.Coverage, sparse.Coverage)
	}
}

func TestReportChartUsesOnlyRetainedCitedStepsOfThisRun(t *testing.T) {
	run := int64(91)
	query := agent.Step{ID: 31, RunID: run, Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E1",
		Result: `{"query":"node_load1","mode":"range","window":{"start":"2026-11-26T10:00:00Z","end":"2026-11-26T10:10:00Z"},"step_seconds":15}`}
	page := agent.Step{ID: 32, RunID: run, Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E2",
		Arguments: json.RawMessage(`{"ref":"E1"}`)}
	foreign := query
	foreign.RunID++
	conflict := query
	conflict.ID, conflict.Ref = 33, "E3"
	for _, tc := range []struct {
		name     string
		evidence Evidence
		steps    []agent.Step
		want     int
	}{
		{"result page", Evidence{Ref: "E2", StepID: 32, Tool: "read_result"}, []agent.Step{page, query}, 1},
		{"purged alias", Evidence{Ref: "E3", StepID: 31, Tool: "query_promql"}, []agent.Step{query}, 1},
		{"purged original", Evidence{Ref: "E2", StepID: 32, Tool: "read_result"}, []agent.Step{page, conflict}, 0},
		{"foreign original", Evidence{Ref: "E2", StepID: 32, Tool: "read_result"}, []agent.Step{page, foreign}, 0},
		{"conflicting ref", Evidence{Ref: "E3", StepID: 31, Tool: "query_promql"}, []agent.Step{query, conflict}, 0},
		{"missing ID", Evidence{Ref: "E3", Tool: "query_promql"}, []agent.Step{query}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			m := Module{api: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls++
				if req.URL.Query().Get("query") != "node_load1" {
					t.Fatal("unexpected query")
				}
				fmt.Fprint(w, `{"items":[{"points":[[1795687200000,1],[1795687215000,2]]}]}`)
			})}
			r := Report{ID: 12, RunID: &run, Evidence: []Evidence{tc.evidence}}
			charts, failed := m.reportChartSources(context.Background(), r, tc.steps, nil, "")
			ref := "prom:" + tc.evidence.Ref
			if calls != tc.want || len(charts) != tc.want || failed != 0 || tc.want > 0 && charts[ref].Ref != ref {
				t.Fatalf("calls = %d, charts = %v, failed = %d", calls, charts, failed)
			}
			more, _ := m.reportChartSources(context.Background(), r, tc.steps, charts, "")
			if calls != tc.want || len(more) != 0 {
				t.Fatal("replayed a frozen or unavailable chart")
			}
		})
	}
}

func TestReportPageQueriesFaultWindowBeforeBaseline(t *testing.T) {
	start := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	baseline := start.Add(-15 * time.Minute)
	finish := start.Add(15 * time.Minute)
	faultStart, faultEnd := start.Add(3*time.Minute), start.Add(10*time.Minute)
	step := func(ref string, a, b time.Time, interval int) agent.Step {
		return agent.Step{Ref: ref, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK,
			Result: fmt.Sprintf(`{"query":"node_load1","mode":"range","window":{"start":%q,"end":%q},"step_seconds":%d}`,
				a.Format(time.RFC3339), b.Format(time.RFC3339), interval)}
	}
	zone := time.FixedZone("CST", 8*60*60)
	steps := []agent.Step{
		step("E1", baseline, start, 60),
		step("E2", start, finish, 60),
		step("E3", start.In(zone), finish.In(zone), 60),
		step("E4", baseline, start, 30),
		step("E5", baseline.Add(-time.Hour), baseline, 60),
	}
	for _, tc := range []struct {
		name          string
		refs          []string
		emptyBaseline bool
		wantCalls     []string
		wantCharts    int
	}{
		{"baseline cited first", []string{"E1", "E2", "E3"}, false, []string{"fault/60", "baseline/60"}, 2},
		{"fault cited first", []string{"E3", "E2", "E1"}, false, []string{"fault/60", "baseline/60"}, 2},
		{"baseline expired", []string{"E1", "E2", "E3"}, true, []string{"fault/60", "baseline/60"}, 1},
		{"fault would exceed budget", []string{"E1", "E4", "E5", "E2"}, false, []string{"fault/60", "baseline/60", "baseline/30"}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			m := Module{api: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				at, until, value, window := baseline, start, 1, "baseline"
				if q.Get("start") == fmt.Sprint(start.Unix()) {
					at, until, value, window = start, finish, 9, "fault"
				}
				if q.Get("start") != fmt.Sprint(at.Unix()) || q.Get("end") != fmt.Sprint(until.Unix()) || q.Get("query") != "node_load1" {
					t.Fatalf("wrong query replay: %v", q)
				}
				calls = append(calls, window+"/"+q.Get("step"))
				if window == "baseline" && tc.emptyBaseline {
					fmt.Fprint(w, `{"items":[]}`)
				} else {
					fmt.Fprintf(w, `{"items":[{"points":[[%d,1],[%d,%d]]}]}`, at.UnixMilli(), until.UnixMilli(), value)
				}
			})}
			r := Report{ID: 511, IncidentID: 1, Status: StatusAwaitingReview, WindowStart: &faultStart, WindowEnd: &faultEnd}
			for _, ref := range tc.refs {
				r.Evidence = append(r.Evidence, Evidence{Ref: ref, Tool: "query_promql"})
			}
			sources, failed := m.reportChartSources(context.Background(), r, steps, nil, "")
			if !slices.Equal(calls, tc.wantCalls) || len(sources) != tc.wantCharts || failed != 0 {
				t.Fatalf("requests = %v, wanted %v, usable sources = %d, failed = %d", calls, tc.wantCalls, len(sources), failed)
			}
			_, snapshot, err := buildReportPage(r, steps, "High load", "", "zh-CN", nil, pages.ReportPage{}, false, nil, sources)
			if err != nil {
				t.Fatal(err)
			}
			var charts []pages.ResolvedBlock
			for _, b := range snapshot.Blocks {
				if b.Type == "chart" {
					charts = append(charts, b)
				}
			}
			if len(charts) != tc.wantCharts || !charts[0].Cover ||
				!slices.Contains(charts[0].Refs, "prom:E2") && !slices.Contains(charts[0].Refs, "prom:E3") {
				t.Fatalf("fault chart did not lead the report: %+v", charts)
			}
			if len(charts) > 1 && (!strings.HasSuffix(charts[0].Title, "故障窗") || !strings.HasSuffix(charts[1].Title, "基线")) {
				t.Fatalf("unlabeled windows: %q, %q", charts[0].Title, charts[1].Title)
			}
		})
	}
}

func TestReportPageUsesLocalizedInconclusiveTitle(t *testing.T) {
	for _, tc := range []struct{ lang, title, alert, headline, want string }{
		{"zh-CN", "请求超时", "", "", "checkout 请求超时 · 未得出结论"},
		{"zh-TW", "", "ServiceHighLatency", "", "checkout ServiceHighLatency · 未得出結論"},
		{"en", "checkout timed out", "", "", "checkout timed out · No conclusion reached"},
		{"en", "Timeout", "", "Saved headline", "Saved headline"},
	} {
		t.Run(tc.lang+tc.headline, func(t *testing.T) {
			report := Report{ID: 125, IncidentID: 1, Status: StatusInconclusive, ReasonCode: "token_budget", Headline: tc.headline}
			_, snapshot, err := buildReportPage(report, nil, tc.title, "checkout", tc.lang, nil, pages.ReportPage{AlertName: tc.alert}, false, nil, nil)
			if err != nil || snapshot.Header.Title != tc.want {
				t.Fatalf("title = %q, error = %v, want %q", snapshot.Header.Title, err, tc.want)
			}
		})
	}
}

func TestRepublishReportPreservesReview(t *testing.T) {
	setup(t, nil)
	testModule.SetPages(pages.New(testPool, testModule.log, 180, 20))
	t.Cleanup(func() { testModule.SetPages(nil) })
	ctx := context.Background()
	queries := make(chan string, 4)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/v1/query_range" || req.ParseForm() != nil {
			t.Errorf("unexpected Prometheus request: %s", req.URL)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		queries <- req.Form.Get("query")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1795654800,"5"],[1795654860,"7"]]}]}}`)
	}))
	t.Cleanup(prom.Close)
	if _, err := testPool.Exec(ctx, `INSERT INTO datasources (kind, url) VALUES ('prometheus', $1)`, prom.URL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(ctx, `DELETE FROM datasources WHERE kind = 'prometheus'`); err != nil {
			t.Error(err)
		}
	})
	cfg := config.Config{} // The only Prometheus address is the saved row.
	sources := datasources.New(testPool, nil, cfg, testModule.log)
	if err := sources.Load(ctx); err != nil {
		t.Fatal(err)
	}
	metrics := telemetry.New(cfg, testModule.log)
	metrics.UseSources(sources)
	label := sources.Source("Prometheus").Label
	var incidentID, reportID, runID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('report-republish', 'High load', 'P2', 'firing', now() - interval '1 hour', now()) RETURNING id`).Scan(&incidentID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO agent_runs (kind, status) VALUES ('investigation', 'completed') RETURNING id`).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	for i, source := range []string{label, "retired-prometheus:9090"} {
		result := fmt.Sprintf(`{"query":"node_load%d","source":%q,"mode":"range","window":{"start":"2026-11-26T01:00:00Z","end":"2026-11-26T01:01:00Z"},"step_seconds":60,"series":[{"points":2,"max":7}]}`, i+1, source)
		if _, err := testPool.Exec(ctx, `INSERT INTO agent_steps (run_id, seq, kind, name, result, status, ref, started_at)
			VALUES ($1, $2, 'tool', 'query_promql', $3, 'ok', $4, now())`, runID, i+1, result, fmt.Sprintf("E%d", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, run_id, trigger, status, root_cause, evidence, finished_at, reviewed_at, reviewed_by_name, review_note)
		VALUES ($1, $2, 'manual', 'confirmed', 'load spike', '[{"ref":"E1","tool":"query_promql","finding":"load rose"},{"ref":"E2","tool":"query_promql","finding":"load rose"}]',
			now() - interval '10 minutes', now(), 'Original reviewer', 'review note') RETURNING id`, incidentID, runID).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	if err := testModule.BackfillPages(ctx); err != nil {
		t.Fatal(err)
	}
	oldAPI, oldSources := testModule.api, testModule.pageSources
	t.Cleanup(func() {
		testModule.api, testModule.pageSources = oldAPI, oldSources
	})
	testModule.api, testModule.pageSources = httpapi.ReadOnly(metrics), sources
	path := fmt.Sprintf("/api/v1/investigations/%d/republish", reportID)
	if status, raw := api(t, "operator", http.MethodPost, path, nil); status != http.StatusForbidden {
		t.Fatalf("operator republish: %d %s", status, raw)
	}
	assertRepublish(t, path, true, 0)
	assertRepublish(t, path, false, 0)
	if len(queries) != 2 {
		t.Fatalf("Prometheus requests = %d, want one per archived query", len(queries))
	}
	if first, second := <-queries, <-queries; first != "node_load1" || second != "node_load2" {
		t.Fatalf("unexpected Prometheus queries: %q, %q", first, second)
	}
	pub, err := pages.CurrentReportPublication(ctx, testPool, reportID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"prom:E1", "prom:E2"} {
		if meta := pub.ReportChartSources()[ref].Meta; meta == nil || meta.Datasource != label {
			t.Fatalf("chart %s source = %+v, want %s", ref, meta, label)
		}
	}
	var preserved bool
	if err := testPool.QueryRow(ctx, `SELECT p.current_version = 2 AND p.status = 'confirmed' AND old.status = 'confirmed' AND v.status = 'confirmed'
		AND r.status = 'confirmed' AND r.reviewed_by_name = 'Original reviewer' AND r.review_note = 'review note'
		AND v.resolved->'header'->>'confirmed_by' = r.reviewed_by_name
		AND (v.resolved->'header'->>'confirmed_at')::timestamptz = r.reviewed_at
		AND old.resolved::jsonb->'header' = v.resolved::jsonb->'header'
		AND NOT jsonb_path_exists(old.resolved::jsonb, '$.blocks[*] ? (@.type == "chart")')
		AND jsonb_path_exists(v.resolved::jsonb, '$.blocks[*] ? (@.type == "chart").data.series[*].points[*]')
		FROM investigation_reports r JOIN pages p ON p.source_type = 'report' AND p.source_id = r.id
		JOIN page_versions old ON old.page_id = p.id AND old.version = 1
		JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE r.id = $1`, reportID).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("republish did not preserve review or create a new version: %v, %v", preserved, err)
	}
}

func TestRepublishReportAddsChartsWithoutReplacingFrozenEvidence(t *testing.T) {
	setup(t, nil)
	testModule.SetPages(pages.New(testPool, testModule.log, 180, 20))
	oldAPI := testModule.api
	t.Cleanup(func() {
		testModule.SetPages(nil)
		testModule.api = oldAPI
	})
	ctx := context.Background()
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	end := start.Add(2 * time.Minute)
	baseline := start.Add(-2 * time.Minute)
	const query = `node_load1{job="node",instance="node-1"}`
	var incidentID, runID, reportID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO incidents
		(group_key, title, severity, status, started_at, last_seen_at)
		VALUES ('report-republish-threshold', 'High load', 'P2', 'firing', $1, $2) RETURNING id`, start, end).Scan(&incidentID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO incident_alerts (incident_id, fingerprint, status, starts_at, labels, annotations)
		VALUES ($1, 'load', 'firing', $2, '{"alertname":"HighLoad","job":"node","instance":"node-1"}',
		'{"threshold":"4","metric":"node_load1","unit":"count","peak":"9"}')`, incidentID, start); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO agent_runs (kind, status) VALUES ('investigation','completed') RETURNING id`).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	for i, window := range [][2]time.Time{{start, end}, {baseline, start}} {
		ref := fmt.Sprintf("E%d", i+1)
		wire := fmt.Sprintf(`{"query":%q,"mode":"range","window":{"start":%q,"end":%q},"step_seconds":60}`,
			query, window[0].Format(time.RFC3339), window[1].Format(time.RFC3339))
		if _, err := testPool.Exec(ctx, `INSERT INTO agent_steps (run_id, seq, kind, name, result, status, ref, started_at)
			VALUES ($1, $2, 'tool', 'query_promql', $3, 'ok', $4, now())`, runID, i+1, wire, ref); err != nil {
			t.Fatal(err)
		}
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports
		(incident_id, run_id, trigger, status, root_cause, window_start, window_end, evidence, finished_at, reviewed_at, reviewed_by_name, review_note)
		VALUES ($1, $2, 'manual', 'confirmed', 'load spike', $3, $4, '[{"ref":"E2","tool":"query_promql"},{"ref":"E1","tool":"query_promql"}]',
			$4, now(), 'Original reviewer', 'review note') RETURNING id`, incidentID, runID, start, end).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	mode := "timeout"
	var calls []string
	testModule.api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		calls = append(calls, q.Get("start"))
		if q.Get("query") != query {
			t.Errorf("unexpected replay: %v", q)
		}
		if q.Get("start") == fmt.Sprint(start.Unix()) {
			fmt.Fprintf(w, `{"items":[{"points":[[%d,2],[%d,9]]}]}`, start.UnixMilli(), end.UnixMilli())
			return
		}
		switch mode {
		case "timeout":
			w.WriteHeader(http.StatusGatewayTimeout)
		case "empty":
			fmt.Fprint(w, `{"items":[]}`)
		default:
			fmt.Fprintf(w, `{"items":[{"points":[[%d,1],[%d,1]]}]}`, baseline.UnixMilli(), start.UnixMilli())
		}
	})
	report, err := getReport(ctx, testPool, reportID)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := testModule.storedPageInputs(ctx, report)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		return testModule.publishReportPage(ctx, tx, report, inputs, "finished", "system", nil,
			reportPageRule{name: "HighLoad", expr: "node_load1 > 4"})
	}); err != nil {
		t.Fatal(err)
	}
	read := func(version, current int) ([]byte, pages.Snapshot) {
		t.Helper()
		var raw []byte
		var got int
		var status string
		err := testPool.QueryRow(ctx, `SELECT v.resolved, p.current_version, v.status
			FROM pages p JOIN page_versions v ON v.page_id = p.id WHERE p.source_type = 'report' AND p.source_id = $1 AND v.version = $2`,
			reportID, version).Scan(&raw, &got, &status)
		if err != nil || got != current || status != "confirmed" {
			t.Fatalf("read v%d: current version = %d, status = %s, error = %v", version, got, status, err)
		}
		snapshot := decode[pages.Snapshot](t, raw)
		if snapshot.Header.ConfirmedBy != "Original reviewer" || snapshot.Header.ConfirmedAt == "" {
			t.Fatalf("confirmation was lost: %+v", snapshot.Header)
		}
		return raw, snapshot
	}
	chart := func(s pages.Snapshot, ref string) map[string]any {
		t.Helper()
		for _, b := range s.Blocks {
			if b.Type == "chart" && slices.Contains(b.Refs, ref) {
				data := b.Data.(map[string]any)
				if data["threshold"] == nil {
					t.Fatalf("verified threshold missing on %s: %+v", ref, b)
				}
				return data
			}
		}
		t.Fatalf("missing chart %s", ref)
		return nil
	}
	original, v1 := read(1, 1)
	initialChart := chart(v1, "prom:E1")
	publication, err := pages.CurrentReportPublication(ctx, testPool, reportID)
	if err != nil || publication.ReportThreshold == nil || publication.ReportThreshold.RuleExpr != "node_load1 > 4" {
		t.Fatalf("could not load the frozen rule identity: %v, %v", publication.ReportThreshold, err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE incident_alerts SET annotations = '{}' WHERE incident_id = $1`, incidentID); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/investigations/%d/republish", reportID)
	for _, mode = range []string{"timeout", "empty", "success"} {
		t.Run(mode, func(t *testing.T) {
			calls = nil
			wantFailed := 0
			if mode == "timeout" {
				wantFailed = 1
			}
			assertRepublish(t, path, mode == "success", wantFailed)
			if !slices.Equal(calls, []string{fmt.Sprint(baseline.Unix())}) {
				t.Fatalf("republish calls = %v, wanted only the missing baseline", calls)
			}
			current := 1
			if mode == "success" {
				current = 2
				_, v2 := read(2, 2)
				added := chart(v2, "prom:E2")
				got, _ := json.Marshal(chart(v2, "prom:E1"))
				want, _ := json.Marshal(initialChart)
				if !bytes.Equal(got, want) || added["threshold"].(map[string]any)["value"] != float64(4) {
					t.Fatalf("frozen samples or threshold changed: %s", got)
				}
				source := func(s pages.Snapshot) pages.Source {
					return s.Sources[slices.IndexFunc(s.Sources, func(src pages.Source) bool { return src.Ref == "prom:E1" })]
				}
				if source(v1).Meta.FetchedAt != source(v2).Meta.FetchedAt {
					t.Fatal("original chart provenance changed")
				}
			}
			if got, _ := read(1, current); !bytes.Equal(got, original) {
				t.Fatal("the pinned v1 snapshot changed")
			}
		})
	}
}

func assertRepublish(t *testing.T, path string, published bool, failed int) {
	t.Helper()
	status, raw := api(t, "admin", http.MethodPost, path, nil)
	if status != http.StatusOK {
		t.Fatalf("republish: %d %s", status, raw)
	}
	response := decode[struct {
		Published     *bool  `json:"published"`
		Reason        string `json:"reason"`
		FailedQueries int    `json:"failed_queries"`
	}](t, raw)
	var reason string
	switch {
	case !published && failed > 0:
		reason = "requery_failed"
	case !published:
		reason = "no_new_charts"
	}
	if response.Published == nil || *response.Published != published || response.Reason != reason || response.FailedQueries != failed {
		t.Fatalf("republish response = %s, want published=%t reason=%q failed_queries=%d", raw, published, reason, failed)
	}
}

func TestReportChartsFallBackToTheAlertSignal(t *testing.T) {
	start := time.Date(2026, 11, 26, 1, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	rule := reportPageRule{name: "HighErrorRate", expr: `sum by (service) (rate(http_errors_total[5m])) > 3`}
	signal := reportAlertSignal(rule, map[string]string{"alertname": "HighErrorRate", "service": "checkout", "severity": "P2"})
	if signal != `sum by (service) (rate(http_errors_total{service="checkout"}[5m]))` {
		t.Fatalf("alert signal = %q", signal)
	}
	if got := reportAlertSignal(rule, map[string]string{"alertname": "OtherRule", "service": "checkout"}); got != "" {
		t.Fatalf("another rule's labels must not pick this rule: %q", got)
	}
	calls := make(chan url.Values, 4)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = req.ParseForm()
		calls <- req.Form
		points := make([][2]any, 120)
		for i := range points {
			points[i] = [2]any{start.Unix() + int64(i)*60, fmt.Sprint(i % 7)}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix",
			"result": []any{map[string]any{"metric": map[string]string{"service": "checkout"}, "values": points}}}})
	}))
	t.Cleanup(prom.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Components: []config.Component{{Name: "Prometheus", URL: prom.URL}}}
	sources := datasources.New(nil, nil, cfg, log)
	metrics := telemetry.New(cfg, log)
	metrics.UseSources(sources)
	m := Module{api: httpapi.ReadOnly(metrics), pageSources: sources, log: log}
	report := Report{ID: 7, IncidentID: 1, WindowStart: &start, WindowEnd: &end,
		Evidence: []Evidence{{Ref: "E1", Tool: "query_logql"}}}

	charts, failed := m.reportChartSources(context.Background(), report, nil, nil, signal)
	chart := charts["prom:"+pages.AlertChartRef]
	if failed != 0 || len(charts) != 1 || chart.Meta == nil || chart.Meta.Query != signal || chart.MinRole != "viewer" {
		t.Fatalf("alert signal chart = %+v, failed = %d", charts, failed)
	}
	if params := <-calls; params.Get("query") != signal || params.Get("step") != "60" ||
		params.Get("start") != fmt.Sprint(start.Unix()) || params.Get("end") != fmt.Sprint(end.Unix()) {
		t.Fatalf("unexpected alert signal request: %v", params)
	}
	if again, _ := m.reportChartSources(context.Background(), Report{ID: 7, Evidence: report.Evidence}, nil, nil, signal); len(again) != 0 {
		t.Fatalf("without a report window there is nothing to chart: %v", again)
	}
}

func TestReportAlertChartStep(t *testing.T) {
	for window, want := range map[time.Duration]int{10 * time.Minute: 15, 30 * time.Minute: 15, 2 * time.Hour: 60, 6 * time.Hour: 180, 40 * time.Minute: 30} {
		if got := reportAlertChartStep(window); got != want {
			t.Errorf("step(%s) = %d, want %d", window, got, want)
		}
	}
}

// A headline over the limit is shortened, at a clause break when one fits, never inside a reference.
func TestLongHeadlineIsShortened(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"连接数达 {{E2:value}}", "连接数达 {{E2:value}}"},
		{"hadoop103 的 kafka broker 被停止，__consumer_offsets 分区 ISR 降至 1", "hadoop103 的 kafka broker 被停止"},
		{strings.Repeat("长", 45), strings.Repeat("长", 39) + "…"},
		{strings.Repeat("长", 36) + "{{E2:value}}", strings.Repeat("长", 36) + "…"},
	} {
		if got := shortHeadline(tc.in); got != tc.want {
			t.Errorf("shortHeadline(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
