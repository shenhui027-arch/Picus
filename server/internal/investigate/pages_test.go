package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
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
		{"headline length", strings.Replace(valid, "连接数达 {{E2:value}}", strings.Repeat("长", 41), 1), "最多 40 字"},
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
	facts := pages.ReportPage{DurationSeconds: &duration, AffectedCount: &affected, Peak: &pages.IncidentPeak{Metric: "连接数", Value: 42, Threshold: &threshold}}
	doc, snapshot, err := buildReportPage(r, steps, "数据库连接告警", "db", "zh-CN", []reportEvent{{At: now, Kind: "alert"}}, facts)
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

func TestReportPageGapCountUsesOnlySavedReportGaps(t *testing.T) {
	r := Report{
		ID: 2, IncidentID: 5, Status: StatusInconclusive,
		Gaps: []string{"没有内存曲线"}, SystemGaps: []Gap{{Code: "tools_missing"}},
	}
	doc, snapshot, err := buildReportPage(r, nil, "数据库连接告警", "db", "zh-CN", nil, pages.ReportPage{})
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

func TestReportPageFreezesVerdictAndZeroGaps(t *testing.T) {
	for _, tc := range []struct{ status, root, noFault, verdict string }{
		{StatusAwaitingReview, "连接池已满", "", "root_cause"},
		{StatusRejected, "", "主动探测流量符合预期", "no_fault"},
	} {
		_, snapshot, err := buildReportPage(Report{ID: 2, IncidentID: 5, Status: tc.status, RootCause: tc.root, NoFault: tc.noFault},
			nil, "数据库连接告警", "db", "zh-CN", nil, pages.ReportPage{})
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
