package alertrules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/llm"
)

type stubRules struct{}

func (stubRules) AlertRules(context.Context) ([]v1.RuleGroup, error) { return nil, nil }

type stubIncidents struct{}

func (stubIncidents) OpenByAlertName(context.Context) (map[string][]incidents.IncidentRef, error) {
	return map[string][]incidents.IncidentRef{}, nil
}

type fakeLLMClient struct {
	calls     atomic.Int32
	lastSys   string
	requests  []llm.Request
	responses []string
}

func (f *fakeLLMClient) Chat(_ context.Context, req llm.Request, _ func(string)) (llm.Response, error) {
	f.lastSys = req.System
	f.requests = append(f.requests, req)
	idx := int(f.calls.Add(1)) - 1
	if idx >= len(f.responses) {
		idx = len(f.responses) - 1
	}
	return llm.Response{Text: f.responses[idx], StopReason: llm.StopEnd}, nil
}

type fakeModels struct {
	client llm.Client
	err    error
}

func (m fakeModels) Default(context.Context, string) (llm.Client, llm.Model, error) {
	if m.err != nil {
		return nil, llm.Model{}, m.err
	}
	return m.client, llm.Model{ID: 1, Name: "fake-model", Enabled: true}, nil
}

type fakeCatalogEditor struct {
	applied []struct {
		dir, key, actor, note string
		value                 json.RawMessage
	}
	err error
}

func (f *fakeCatalogEditor) ConfirmEntry(ctx context.Context, executionID, dir, key string, version int, actor string) (bool, error) {
	return catalogedit.New(testPool, "", slog.Default()).ConfirmEntry(ctx, executionID, dir, key, version, actor)
}

func (f *fakeCatalogEditor) ApplyEntry(_ context.Context, dir, key string, value json.RawMessage, baseVersion int, executionID, actor, note string, dependency *catalogedit.EntryDependency) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.applied = append(f.applied, struct {
		dir, key, actor, note string
		value                 json.RawMessage
	}{dir, key, actor, note, value})
	return baseVersion + 1, nil
}

func newTestAlertService(t *testing.T, promURL string) *Service {
	t.Helper()
	cfg := config.Config{}
	if promURL != "" {
		cfg.Components = []config.Component{{Name: "Prometheus", URL: promURL}}
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := New(testPool, stubRules{}, stubIncidents{}, nil, cfg, log)
	// Allow loopback httptest servers in tests.
	svc.client = &http.Client{Timeout: 5 * time.Second}
	return svc
}

func fakePromServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/label/__name__/values":
			_, _ = io.WriteString(w, `{"status":"success","data":["process_resident_memory_bytes","http_requests_total","http_request_duration_seconds_bucket","node_cpu_seconds_total"]}`)
		case "/api/v1/metadata":
			_, _ = io.WriteString(w, `{"status":"success","data":{"process_resident_memory_bytes":[{"type":"gauge","help":"Resident memory size in bytes."}],"http_requests_total":[{"type":"counter","help":"Total HTTP requests."}]}}`)
		case "/api/v1/series":
			_, _ = io.WriteString(w, `{"status":"success","data":[{"__name__":"process_resident_memory_bytes","service":"checkout","instance":"10.0.0.1:8080"},{"__name__":"process_resident_memory_bytes","service":"payment","instance":"10.0.0.2:8080"}]}`)
		case "/api/v1/query_range":
			q := r.URL.Query().Get("query")
			now := time.Now().UTC().Truncate(time.Minute)
			// Enough consecutive evaluations for custom, but no prior-day history for growth.
			vals := make([][2]any, 0, 10)
			if strings.Contains(q, "process_resident_memory_bytes") {
				// Steady monotonic growth from 100MB to 350MB (memory leak pattern)
				for i := 0; i < 10; i++ {
					ts := float64(now.Add(-time.Duration(20-2*i) * time.Minute).Unix())
					v := fmt.Sprintf("%.0f", 100e6+float64(i)*30e6)
					vals = append(vals, [2]any{ts, v})
				}
			} else {
				// Custom rule firing continuously for 12 minutes
				step, err := time.ParseDuration(r.URL.Query().Get("step") + "s")
				if err != nil || step <= 0 {
					t.Errorf("invalid query step: %v", r.URL.Query().Get("step"))
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				for offset := 12 * time.Minute; offset >= 0; offset -= step {
					ts := float64(now.Add(-offset).Unix())
					vals = append(vals, [2]any{ts, "0.25"})
				}
			}
			payload := map[string]any{
				"status": "success",
				"data": map[string]any{
					"resultType": "matrix",
					"result": []map[string]any{{
						"metric": map[string]string{"service": "checkout"},
						"values": vals,
					}},
				},
			}
			_ = json.NewEncoder(w).Encode(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestDiscoverMetricsAndBacktest(t *testing.T) {
	prom := fakePromServer(t)
	defer prom.Close()

	svc := newTestAlertService(t, prom.URL)

	// 1. Discover metrics with Chinese keyword hint + labels
	disc, err := svc.DiscoverMetrics(context.Background(), DiscoverMetricsRequest{
		Query:         "内存泄漏",
		Limit:         10,
		IncludeLabels: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !disc.PrometheusAvailable || len(disc.Metrics) == 0 || disc.Metrics[0].Name != "process_resident_memory_bytes" {
		t.Fatalf("unexpected discover result: %+v", disc)
	}
	if disc.Metrics[0].SeriesCount != 2 || len(disc.Metrics[0].Labels["service"]) != 2 {
		t.Fatalf("expected sampled series and labels, got: %+v", disc.Metrics[0])
	}

	// 2. Custom rule backtest (valid)
	customRule, _ := json.Marshal(map[string]any{
		"name":     "HighErrorRate",
		"expr":     `sum by (service) (rate(http_requests_total{status=~"5.."}[5m])) > 0.1`,
		"for":      "5m",
		"severity": "error",
	})
	btCustom := svc.Backtest(context.Background(), BacktestRequest{Kind: "custom", Window: "24h", Rule: customRule})
	if !btCustom.Valid || !btCustom.PrometheusAvailable || btCustom.FiringCount < 1 || btCustom.SeriesCount != 1 ||
		!btCustom.EvaluationIntervalEstimated || btCustom.EvaluationIntervalSeconds != 15 {
		t.Fatalf("custom backtest unexpected: %+v", btCustom)
	}

	// 3. Anomaly growth + shadow mode backtest
	ratio := 1.2
	absMin := 50e6
	minRise := 0.2
	anomalyRule, _ := json.Marshal(map[string]any{
		"name":         "checkout_memory_leak",
		"title":        "服务内存持续增长",
		"category":     "growth",
		"form":         "service",
		"signal":       `sum by (service) (process_resident_memory_bytes)`,
		"by":           []string{"service"},
		"unit":         "bytes",
		"mode":         "shadow",
		"for":          "5m",
		"ratio":        ratio,
		"absolute_min": absMin,
		"growth": map[string]any{
			"window":         "6h",
			"start_window":   "15m",
			"day_window":     "1h",
			"max_gap":        "30m",
			"min_rise_ratio": minRise,
		},
	})
	btAnomaly := svc.Backtest(context.Background(), BacktestRequest{Kind: "anomaly", Window: "24h", Rule: anomalyRule})
	if !btAnomaly.Valid || !btAnomaly.PrometheusAvailable || len(btAnomaly.RecordingRules) == 0 || btAnomaly.GeneratedPromQL == "" ||
		btAnomaly.FiringCount != 0 || btAnomaly.WarmupPoints == 0 || btAnomaly.EvaluatedPoints != 0 || btAnomaly.NoiseGrade != "unknown" {
		t.Fatalf("anomaly growth backtest unexpected: %+v", btAnomaly)
	}

	// 4. Offline Prometheus reports prometheus_unavailable without faking data
	offlineSvc := newTestAlertService(t, "")
	btOffline := offlineSvc.Backtest(context.Background(), BacktestRequest{Kind: "custom", Window: "6h", Rule: customRule})
	if !btOffline.Valid || btOffline.PrometheusAvailable || !btOffline.PrometheusUnavailable || btOffline.NoiseGrade != "unknown" || btOffline.FiringCount != 0 {
		t.Fatalf("offline backtest unexpected: %+v", btOffline)
	}
}

func TestAIDraftWithAutoRepairAndNoModel503(t *testing.T) {
	prom := fakePromServer(t)
	defer prom.Close()

	svc := newTestAlertService(t, prom.URL)

	// Without LLM configured -> 503 alertrules.model_unavailable
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/alert-rules/ai-draft", strings.NewReader(`{"prompt":"检测内存泄漏"}`))
	req.Header.Set("Content-Type", "application/json")
	svc.aiDraftHandler(rec, req, auth.User{Username: "op", Role: "operator"})
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "alertrules.model_unavailable") {
		t.Fatalf("expected 503 model_unavailable, got %d %s", rec.Code, rec.Body.String())
	}

	// With mock LLM: first response has invalid snake_case / missing absolute_min; second repairs cleanly!
	fakeClient := &fakeLLMClient{
		responses: []string{
			`{"kind":"anomaly","explanation":"bad draft","recommendation":"use shadow","recommended_mode":"shadow","rule_draft":{"name":"Invalid-Name","title":"内存泄漏","category":"growth","form":"service","signal":"sum by (service) (process_resident_memory_bytes)","by":["service"],"unit":"bytes","mode":"shadow"}}`,
			"```json\n" + `{"kind":"anomaly","explanation":"基于 process_resident_memory_bytes 检测持续内存增长","recommendation":"建议先以 shadow 模式观察 24 小时","recommended_mode":"shadow","rule_draft":{"name":"service_memory_growth","title":"服务内存持续增长","category":"growth","form":"service","signal":"sum by (service) (process_resident_memory_bytes)","by":["service"],"unit":"bytes","mode":"shadow","for":"5m","ratio":1.2,"absolute_min":50000000,"growth":{"window":"6h","start_window":"15m","day_window":"1h","max_gap":"30m","min_rise_ratio":0.2}}}` + "\n```",
		},
	}
	svc.UseModels(fakeModels{client: fakeClient})

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/alert-rules/ai-draft", strings.NewReader(`{"prompt":"帮我监测内存泄漏和异常增长","preferred_kind":"auto","window":"24h"}`))
	req2.Header.Set("Content-Type", "application/json")
	svc.aiDraftHandler(rec2, req2, auth.User{Username: "op", Role: "operator"})
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec2.Code, rec2.Body.String())
	}
	var draft AIDraftResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &draft); err != nil {
		t.Fatal(err)
	}
	if fakeClient.calls.Load() != 2 {
		t.Fatalf("expected 2 LLM calls (1 initial + 1 auto-repair), got %d", fakeClient.calls.Load())
	}
	if !strings.Contains(fakeClient.lastSys, "process_resident_memory_bytes") {
		t.Fatalf("expected discovered real metrics injected into LLM prompt")
	}
	if draft.Kind != "anomaly" || !draft.Backtest.Valid || draft.RecommendedMode != "shadow" {
		t.Fatalf("unexpected repaired draft: %+v", draft)
	}
}

func TestConfigProposalsLifecycleAndPermissions(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	_, _ = testPool.Exec(ctx, `TRUNCATE config_proposals RESTART IDENTITY`)

	svc := newTestAlertService(t, "")
	cat := &fakeCatalogEditor{}
	svc.UseCatalog(cat)

	op := auth.User{Username: "op1", Role: "operator"}
	admin := auth.User{Username: "admin", Role: "admin"}

	// 1. Create alert_rule proposal
	body := `{"domain":"alert_rule","title":"高 5xx 错误率告警","summary":"AI 草稿提交","payload":{"name":"High5xxRate","expr":"sum(rate(http_requests_total{status=~\"5..\"}[5m])) > 1","for":"5m","severity":"error"}}`
	rec := httptest.NewRecorder()
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/config-proposals", strings.NewReader(body))
	createReq.Header.Set("Content-Type", "application/json")
	svc.createProposalHandler(rec, createReq, op)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create alert_rule proposal: %d %s", rec.Code, rec.Body.String())
	}
	var created ConfigProposal
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Status != ProposalStatusPending || created.EntryKey != "High5xxRate" {
		t.Fatalf("unexpected created proposal: %+v", created)
	}

	// Verify list & pending_count
	recList := httptest.NewRecorder()
	svc.listProposalsHandler(recList, httptest.NewRequest(http.MethodGet, "/api/v1/config-proposals?status=pending", nil), op)
	var listResp struct {
		Items        []ConfigProposal `json:"items"`
		PendingCount int              `json:"pending_count"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil || listResp.PendingCount != 1 || len(listResp.Items) != 1 {
		t.Fatalf("unexpected list response: %d %s", recList.Code, recList.Body.String())
	}

	// 2. Operator CANNOT approve or reject alert_rule proposal (403 alertrules.forbidden); admin CAN!
	opApproveAlert := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", created.ID), strings.NewReader(`{"review_note":"try op"}`))
	opApproveAlert.Header.Set("Content-Type", "application/json")
	opApproveAlert.SetPathValue("id", fmt.Sprint(created.ID))
	recOpAlert := httptest.NewRecorder()
	svc.approveProposalHandler(recOpAlert, opApproveAlert, op)
	if recOpAlert.Code != http.StatusForbidden || !strings.Contains(recOpAlert.Body.String(), "alertrules.forbidden") {
		t.Fatalf("expected 403 alertrules.forbidden for operator approving alert_rule, got %d %s", recOpAlert.Code, recOpAlert.Body.String())
	}

	opRejectAlert := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/reject", created.ID), strings.NewReader(`{"review_note":"try op"}`))
	opRejectAlert.Header.Set("Content-Type", "application/json")
	opRejectAlert.SetPathValue("id", fmt.Sprint(created.ID))
	recOpAlertRej := httptest.NewRecorder()
	svc.rejectProposalHandler(recOpAlertRej, opRejectAlert, op)
	if recOpAlertRej.Code != http.StatusForbidden || !strings.Contains(recOpAlertRej.Body.String(), "alertrules.forbidden") {
		t.Fatalf("expected 403 alertrules.forbidden for operator rejecting alert_rule, got %d %s", recOpAlertRej.Code, recOpAlertRej.Body.String())
	}

	// Approve alert_rule proposal as admin -> applied
	approveReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", created.ID), strings.NewReader(`{"review_note":"LGTM"}`))
	approveReq.Header.Set("Content-Type", "application/json")
	approveReq.SetPathValue("id", fmt.Sprint(created.ID))
	recApprove := httptest.NewRecorder()
	svc.approveProposalHandler(recApprove, approveReq, admin)
	if recApprove.Code != http.StatusOK {
		t.Fatalf("approve alert_rule: %d %s", recApprove.Code, recApprove.Body.String())
	}
	var approved ConfigProposal
	_ = json.Unmarshal(recApprove.Body.Bytes(), &approved)
	if approved.Status != ProposalStatusApplied || len(cat.applied) != 1 || cat.applied[0].dir != Dir || cat.applied[0].key != "High5xxRate" {
		t.Fatalf("expected applied alert_rule proposal, got %+v, applied=%+v", approved, cat.applied)
	}

	// Double approve returns 409
	recDup := httptest.NewRecorder()
	dupReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", created.ID), nil)
	dupReq.SetPathValue("id", fmt.Sprint(created.ID))
	svc.approveProposalHandler(recDup, dupReq, admin)
	if recDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on double approve, got %d", recDup.Code)
	}

	// 2b. Anomaly rule proposal: operator gets 403 alertrules.forbidden; admin approves cleanly
	anomProp, err := svc.ProposeConfig(ctx, ProposeConfigRequest{
		Domain: ProposalDomainAnomalyRule,
		Title:  "服务内存持续增长",
		Payload: json.RawMessage(`{
			"name":"checkout_memory_growth",
			"title":"结账服务内存增长",
			"category":"growth",
			"form":"service",
			"signal":"sum by (service) (process_resident_memory_bytes)",
			"by":["service"],
			"unit":"bytes",
			"mode":"shadow",
			"for":"5m",
			"ratio":1.2,
			"absolute_min":50000000,
			"baseline_window":"1d"
		}`),
		Source:     ProposalSourceCopilot,
		ProposedBy: "op1",
	})
	if err != nil {
		t.Fatal(err)
	}
	opApproveAnom := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", anomProp.ID), nil)
	opApproveAnom.SetPathValue("id", fmt.Sprint(anomProp.ID))
	recOpAnom := httptest.NewRecorder()
	svc.approveProposalHandler(recOpAnom, opApproveAnom, op)
	if recOpAnom.Code != http.StatusForbidden || !strings.Contains(recOpAnom.Body.String(), "alertrules.forbidden") {
		t.Fatalf("expected 403 alertrules.forbidden for operator approving anomaly_rule, got %d %s", recOpAnom.Code, recOpAnom.Body.String())
	}
	admApproveAnom := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", anomProp.ID), nil)
	admApproveAnom.SetPathValue("id", fmt.Sprint(anomProp.ID))
	recAdmAnom := httptest.NewRecorder()
	svc.approveProposalHandler(recAdmAnom, admApproveAnom, admin)
	if recAdmAnom.Code != http.StatusOK {
		t.Fatalf("admin approve anomaly_rule: %d %s", recAdmAnom.Code, recAdmAnom.Body.String())
	}

	// 2c. Alert policy proposal: operator CAN approve
	polProp, err := svc.ProposeConfig(ctx, ProposeConfigRequest{
		Domain:     ProposalDomainAlertPolicy,
		EntryKey:   "warn-route",
		Title:      "告警路由调整",
		Payload:    json.RawMessage(`{"name":"warn-route","parent":"default","channels":["slack"]}`),
		Source:     ProposalSourceCopilot,
		ProposedBy: "op1",
	})
	if err != nil {
		t.Fatal(err)
	}
	opApprovePol := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", polProp.ID), nil)
	opApprovePol.SetPathValue("id", fmt.Sprint(polProp.ID))
	recOpPol := httptest.NewRecorder()
	svc.approveProposalHandler(recOpPol, opApprovePol, op)
	if recOpPol.Code != http.StatusOK {
		t.Fatalf("operator approve alert_policy: %d %s", recOpPol.Code, recOpPol.Body.String())
	}

	// 3. Redaction proposal: operator CANNOT approve or reject (403 alertrules.forbidden); admin CAN!
	redProp, err := svc.ProposeConfig(ctx, ProposeConfigRequest{
		Domain:     ProposalDomainRedaction,
		EntryKey:   "internal_token",
		Title:      "新增内部令牌脱敏",
		Payload:    json.RawMessage(`{"name":"internal_token","pattern":"tok_[a-zA-Z0-9]{16}"}`),
		Source:     ProposalSourceMCP,
		ProposedBy: "mcp:bot",
	})
	if err != nil {
		t.Fatal(err)
	}
	opApprove := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", redProp.ID), nil)
	opApprove.SetPathValue("id", fmt.Sprint(redProp.ID))
	rec403 := httptest.NewRecorder()
	svc.approveProposalHandler(rec403, opApprove, op)
	if rec403.Code != http.StatusForbidden || !strings.Contains(rec403.Body.String(), "alertrules.forbidden") {
		t.Fatalf("expected 403 alertrules.forbidden for operator approving redaction, got %d %s", rec403.Code, rec403.Body.String())
	}

	opReject := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/reject", redProp.ID), strings.NewReader(`{"review_note":"no"}`))
	opReject.Header.Set("Content-Type", "application/json")
	opReject.SetPathValue("id", fmt.Sprint(redProp.ID))
	rec403Reject := httptest.NewRecorder()
	svc.rejectProposalHandler(rec403Reject, opReject, op)
	if rec403Reject.Code != http.StatusForbidden || !strings.Contains(rec403Reject.Body.String(), "alertrules.forbidden") {
		t.Fatalf("expected 403 alertrules.forbidden for operator rejecting redaction, got %d %s", rec403Reject.Code, rec403Reject.Body.String())
	}

	// Admin rejects cleanly
	admReject := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/reject", redProp.ID), strings.NewReader(`{"review_note":"正则待优化"}`))
	admReject.Header.Set("Content-Type", "application/json")
	admReject.SetPathValue("id", fmt.Sprint(redProp.ID))
	recReject := httptest.NewRecorder()
	svc.rejectProposalHandler(recReject, admReject, admin)
	if recReject.Code != http.StatusOK {
		t.Fatalf("admin reject redaction: %d %s", recReject.Code, recReject.Body.String())
	}
	var rejected ConfigProposal
	_ = json.Unmarshal(recReject.Body.Bytes(), &rejected)
	if rejected.Status != ProposalStatusRejected || rejected.ReviewNote != "正则待优化" {
		t.Fatalf("unexpected rejected proposal: %+v", rejected)
	}

	// 4. Failed apply persists status='failed' + apply_error
	cat.err = errors.New("catalog publish failed")
	failProp, err := svc.ProposeConfig(ctx, ProposeConfigRequest{
		Domain:     ProposalDomainAlertRule,
		Title:      "测试失败下发",
		Payload:    json.RawMessage(`{"name":"FailApplyRule","expr":"up == 0","severity":"warning"}`),
		Source:     ProposalSourceCopilot,
		ProposedBy: "op1",
	})
	if err != nil {
		t.Fatal(err)
	}
	failReq := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/config-proposals/%d/approve", failProp.ID), nil)
	failReq.SetPathValue("id", fmt.Sprint(failProp.ID))
	recFail := httptest.NewRecorder()
	svc.approveProposalHandler(recFail, failReq, admin)
	var failed ConfigProposal
	_ = json.Unmarshal(recFail.Body.Bytes(), &failed)
	if recFail.Code != http.StatusOK || failed.Status != ProposalStatusFailed || !strings.Contains(failed.ApplyError, "catalog publish failed") {
		t.Fatalf("expected failed status with apply_error, got %d %+v", recFail.Code, failed)
	}

	// Verify audit rows exist for create, approve, reject
	var auditCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action IN ($1,$2,$3)`,
		AuditConfigProposalCreate, AuditConfigProposalApprove, AuditConfigProposalReject).Scan(&auditCount); err != nil || auditCount < 4 {
		t.Fatalf("expected audit rows for config.proposal.*, got count=%d err=%v", auditCount, err)
	}
}

func TestNoiseDiagnoseDeterministicAndLLM(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	// Seed a flapping custom alert in incidents + incident_alert_generations
	var incID int64
	err := testPool.QueryRow(ctx,
		`INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, rule)
		 VALUES ('gk-flappy-noise-test', 'NoisyAlert', 'P3', 'firing', now() - interval '2 days', now(), 'FlappyCacheMiss')
		 RETURNING id`).Scan(&incID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM incident_alert_generations WHERE incident_id = $1`, incID)
		_, _ = testPool.Exec(ctx, `DELETE FROM incidents WHERE id = $1`, incID)
	})
	for i := 0; i < 6; i++ {
		start := time.Now().Add(-time.Duration(i+1) * 4 * time.Hour)
		end := start.Add(2 * time.Minute)
		if _, err := testPool.Exec(ctx,
			`INSERT INTO incident_alert_generations (incident_id, fingerprint, starts_at, ends_at) VALUES ($1, $2, $3, $4)`,
			incID, fmt.Sprintf("fp-flappy-%d", i), start, end); err != nil {
			t.Fatal(err)
		}
	}

	svc := newTestAlertService(t, "")
	previous := activeRules.Swap(&ruleCatalog{rules: []customRule{{ruleSpec: ruleSpec{Name: "FlappyCacheMiss", Expr: "cache_misses > 10", Severity: "warning", Enabled: true}}}})
	t.Cleanup(func() { activeRules.Store(previous) })
	client := &fakeLLMClient{
		responses: []string{`{"summary":"Review short spikes first.","diagnoses":{"1":"Check the firing delay."}}`},
	}
	svc.UseModels(fakeModels{client: client})
	// Opening the drawer and reopening it are local even with a default model configured.
	res, err := svc.DiagnoseNoise(ctx, NoiseDiagnoseRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.LLMEnriched || len(res.Items) == 0 || res.Summary != "" || res.Coverage.Status != "noisy" ||
		res.Coverage.Firings < 6 || res.Coverage.FirstFiring == nil || res.Coverage.LastFiring == nil ||
		!res.Coverage.FirstFiring.Before(*res.Coverage.LastFiring) {
		t.Fatalf("expected deterministic noise items, got %+v", res)
	}
	found := false
	for _, it := range res.Items {
		if it.RuleName == "FlappyCacheMiss" {
			found = true
			if it.Firings7d < 6 || len(it.Recommendations) == 0 || !bytes.Contains(it.Recommendations[0].CandidatePatch, []byte("FlappyCacheMiss")) {
				t.Fatalf("unexpected flapping rule diagnosis: %+v", it)
			}
		}
	}
	if !found {
		t.Fatalf("expected FlappyCacheMiss in noise diagnosis: %+v", res.Items)
	}

	if _, err := svc.DiagnoseNoise(ctx, NoiseDiagnoseRequest{Limit: 10, ModelID: 1, Language: "en"}); err != nil {
		t.Fatal(err)
	}
	changed, err := svc.DiagnoseNoise(ctx, NoiseDiagnoseRequest{UseAI: true, ModelID: 2})
	if err != nil || changed.LLMError != "model_changed" || client.calls.Load() != 0 {
		t.Fatalf("unexpected model access before consent to current model: %+v, err=%v, calls=%d", changed, err, client.calls.Load())
	}
	resLLM, err := svc.DiagnoseNoise(ctx, NoiseDiagnoseRequest{Limit: 10, UseAI: true, ModelID: 1, Language: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if client.calls.Load() != 1 || !resLLM.LLMEnriched || resLLM.Summary != "Review short spikes first." ||
		len(resLLM.Items) == 0 || resLLM.Items[0].Diagnosis != "Check the firing delay." {
		t.Fatalf("expected LLM enriched noise diagnosis, got %+v", resLLM)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(client.requests[0].Messages[0].Text), &rows); err != nil || len(rows) != len(resLLM.Items) {
		t.Fatalf("invalid model payload: %v", err)
	}
	for i, row := range rows {
		if len(row) != 7 || row["index"] != float64(i+1) {
			t.Fatalf("unexpected anonymous row: %v", row)
		}
		for _, field := range []string{"noise_score", "firings_7d", "firings_30d", "avg_minutes_30d", "investigated_30d", "no_fault_30d"} {
			value, ok := row[field]
			if _, number := value.(float64); !ok || (!number && !(field == "avg_minutes_30d" && value == nil)) {
				t.Fatalf("expected numeric %q in %v", field, row)
			}
		}
	}
	if _, err := svc.DiagnoseNoise(ctx, NoiseDiagnoseRequest{Limit: 10}); err != nil || client.calls.Load() != 1 {
		t.Fatalf("local refresh repeated model call: err=%v calls=%d", err, client.calls.Load())
	}
}

func TestAlertMCPToolsExported(t *testing.T) {
	svc := newTestAlertService(t, "")
	all := svc.AlertMCPTools()
	if len(all) != 5 {
		t.Fatalf("expected 5 alert MCP tools, got %d", len(all))
	}
	names := map[string]bool{}
	for _, tool := range all {
		names[tool.Name] = true
		if !json.Valid(tool.Schema) {
			t.Fatalf("tool %s has invalid JSON schema", tool.Name)
		}
	}
	for _, want := range []string{
		"discover_alert_metrics",
		"validate_and_backtest_alert_rule",
		"propose_alert_rule",
		"propose_alert_policy_change",
		"propose_redaction_rule",
	} {
		if !names[want] {
			t.Fatalf("missing expected MCP tool %q", want)
		}
	}
}

func writeJSONAsSiteYAML(t *testing.T, root, dir, key string, raw json.RawMessage) {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal normalized json: %v", err)
	}
	data, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatalf("marshal yaml: %v", err)
	}
	uiDir := filepath.Join(root, dir, "ui")
	if err := os.MkdirAll(uiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uiDir, catalog.FileName(key)+".yaml"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAnomalyRuleProposalNormalizationStrictCatalogDecode(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		wantKey string
	}{
		{
			name: "flat_draft_with_baseline_window_and_growth",
			payload: `{
				"name": "checkout_mem_leak",
				"title": "结账服务内存泄漏",
				"category": "growth",
				"form": "service",
				"signal": "sum by (service) (process_resident_memory_bytes)",
				"by": ["service"],
				"unit": "bytes",
				"mode": "shadow",
				"severity": "warning",
				"for": "5m",
				"ratio": 1.25,
				"absolute_min": 50000000,
				"baseline_window": "1d",
				"growth": {
					"window": "6h",
					"start_window": "15m",
					"day_window": "1h",
					"max_gap": "30m",
					"min_rise_ratio": 0.2
				},
				"summary": "内存持续上涨"
			}`,
			wantKey: "checkout_mem_leak",
		},
		{
			name: "nested_anomaly_rule_payload",
			payload: `{
				"name": "orders_p99_latency",
				"title": "订单服务延迟突增",
				"category": "latency",
				"form": "service",
				"signal": {
					"expr": "histogram_quantile(0.99, sum by (service, le) (rate(http_request_duration_seconds_bucket[5m])))",
					"by": ["service"],
					"unit": "seconds"
				},
				"enabled": true,
				"mode": "shadow",
				"severity": "error",
				"detect": {
					"for": "5m",
					"ratio": 2.0,
					"absolute_min": 0.5
				},
				"weekly": true,
				"volume": {
					"expr": "sum by (service) (rate(http_requests_total[5m]))",
					"min": 5
				}
			}`,
			wantKey: "orders_p99_latency",
		},
	}

	domain, ok := catalog.Lookup(anomaly.RulesDir)
	if !ok {
		t.Fatalf("catalog domain %q not registered", anomaly.RulesDir)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key, valRes := validateProposalPayload(ProposalDomainAnomalyRule, "", json.RawMessage(tc.payload))
			if !valRes.Valid || key != tc.wantKey {
				t.Fatalf("validateProposalPayload failed: key=%q res=%+v", key, valRes)
			}

			dir, gotKey, normalized, err := catalogTargetForProposal(ConfigProposal{
				Domain:   ProposalDomainAnomalyRule,
				EntryKey: key,
				Payload:  valRes.normalized,
			})
			if err != nil {
				t.Fatalf("catalogTargetForProposal failed: %v", err)
			}
			if dir != anomaly.RulesDir || gotKey != tc.wantKey {
				t.Fatalf("unexpected target: dir=%q key=%q", dir, gotKey)
			}

			// Verify forbidden flat fields are stripped and signal/detect are nested.
			var asMap map[string]any
			if err := json.Unmarshal(normalized, &asMap); err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"baseline_window", "by", "unit", "for", "ratio", "absolute_min"} {
				if _, exists := asMap[forbidden]; exists {
					t.Fatalf("normalized anomaly rule must not contain top-level %q: %s", forbidden, string(normalized))
				}
			}
			if _, ok := asMap["signal"].(map[string]any); !ok {
				t.Fatalf("normalized signal must be an object, got: %s", string(normalized))
			}

			// Pass the normalized payload through the real anomaly catalog Build (anomaly.resolve -> decodeStrict[anomaly.Rule] with KnownFields(true)).
			tmpRoot := t.TempDir()
			writeJSONAsSiteYAML(t, tmpRoot, dir, gotKey, normalized)
			if _, err := domain.Build(tmpRoot); err != nil {
				t.Fatalf("anomaly catalog strict Build failed on normalized payload: %v\npayload=%s", err, string(normalized))
			}
			// Also verify strict catalog.LoadSite[anomaly.Rule] (KnownFields(true)) directly.
			loaded, err := catalog.LoadSite[anomaly.Rule](tmpRoot, dir)
			if err != nil || len(loaded) != 1 || loaded[0].Value.Name != tc.wantKey {
				t.Fatalf("catalog.LoadSite[anomaly.Rule] failed: err=%v loaded=%+v", err, loaded)
			}
		})
	}
}

func TestAlertRuleProposalNormalizationStripsAnnotationsAndGroup(t *testing.T) {
	raw := json.RawMessage(`{
		"name": "HighPaymentErrorRate",
		"expr": "sum by (service) (rate(http_requests_total{status=~\"5..\"}[5m])) > 0.5",
		"for": "5m",
		"severity": "error",
		"labels": {"team": "payments"},
		"annotations": {
			"summary": "支付服务 5xx 异常",
			"description": "近 5 分钟支付服务 5xx 速率超过 0.5/s"
		},
		"group": "custom-payments"
	}`)

	key, valRes := validateProposalPayload(ProposalDomainAlertRule, "", raw)
	if !valRes.Valid || key != "HighPaymentErrorRate" {
		t.Fatalf("validateProposalPayload failed: key=%q res=%+v", key, valRes)
	}

	dir, gotKey, normalized, err := catalogTargetForProposal(ConfigProposal{
		Domain:   ProposalDomainAlertRule,
		EntryKey: key,
		Payload:  valRes.normalized,
	})
	if err != nil {
		t.Fatalf("catalogTargetForProposal failed: %v", err)
	}
	if dir != Dir || gotKey != "HighPaymentErrorRate" {
		t.Fatalf("unexpected target: dir=%q key=%q", dir, gotKey)
	}

	var asMap map[string]any
	if err := json.Unmarshal(normalized, &asMap); err != nil {
		t.Fatal(err)
	}
	if _, exists := asMap["annotations"]; exists {
		t.Fatalf("normalized alert_rule must strip annotations: %s", string(normalized))
	}
	if _, exists := asMap["group"]; exists {
		t.Fatalf("normalized alert_rule must strip group: %s", string(normalized))
	}
	if asMap["summary"] != "支付服务 5xx 异常" || asMap["description"] != "近 5 分钟支付服务 5xx 速率超过 0.5/s" {
		t.Fatalf("annotations not mapped to summary/description: %s", string(normalized))
	}

	// Pass normalized payload through real catalog.LoadSite[rulePatch] (KnownFields(true)) and buildRules!
	tmpRoot := t.TempDir()
	writeJSONAsSiteYAML(t, tmpRoot, dir, gotKey, normalized)
	loaded, err := catalog.LoadSite[rulePatch](tmpRoot, Dir)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("strict LoadSite[rulePatch] failed: err=%v loaded=%+v", err, loaded)
	}
	if loaded[0].Value.Summary == nil || *loaded[0].Value.Summary != "支付服务 5xx 异常" {
		t.Fatalf("unexpected loaded summary: %+v", loaded[0].Value)
	}
	if loaded[0].Value.Description == nil || *loaded[0].Value.Description != "近 5 分钟支付服务 5xx 速率超过 0.5/s" {
		t.Fatalf("unexpected loaded description: %+v", loaded[0].Value)
	}
	domain, ok := catalog.Lookup(Dir)
	if !ok {
		t.Fatalf("catalog domain %q not registered", Dir)
	}
	if _, err := domain.Build(tmpRoot); err != nil {
		t.Fatalf("alert-rules catalog Build failed: %v", err)
	}
}

func TestProposalReviewRBACDomains(t *testing.T) {
	viewer := auth.User{Username: "v1", Role: "viewer"}
	operator := auth.User{Username: "op1", Role: "operator"}
	admin := auth.User{Username: "adm1", Role: "admin"}

	for _, domain := range []string{ProposalDomainAlertRule, ProposalDomainAnomalyRule, ProposalDomainRedaction} {
		if code, _ := authorizeProposalReview(domain, operator); code != "alertrules.forbidden" {
			t.Fatalf("domain %s: expected alertrules.forbidden for operator, got %q", domain, code)
		}
		if code, _ := authorizeProposalReview(domain, viewer); code != "alertrules.forbidden" {
			t.Fatalf("domain %s: expected alertrules.forbidden for viewer, got %q", domain, code)
		}
		if code, _ := authorizeProposalReview(domain, admin); code != "" {
			t.Fatalf("domain %s: expected admin allowed, got %q", domain, code)
		}
	}
	for _, domain := range []string{ProposalDomainAlertPolicy, ProposalDomainSilence} {
		if code, _ := authorizeProposalReview(domain, viewer); code != "alertrules.forbidden" {
			t.Fatalf("domain %s: expected alertrules.forbidden for viewer, got %q", domain, code)
		}
		if code, _ := authorizeProposalReview(domain, operator); code != "" {
			t.Fatalf("domain %s: expected operator allowed, got %q", domain, code)
		}
		if code, _ := authorizeProposalReview(domain, admin); code != "" {
			t.Fatalf("domain %s: expected admin allowed, got %q", domain, code)
		}
	}
}

func TestCallDraftLLMRecoversFromTruncatedOrEmptyJSON(t *testing.T) {
	validResp := `{"kind":"custom","explanation":"磁盘空间告警","recommendation":"观察 24h","recommended_mode":"active","rule_draft":{"name":"HostDiskLow","expr":"100 * (1 - node_filesystem_avail_bytes / node_filesystem_size_bytes) > 85","for":"10m","severity":"warning"}}`

	cases := []struct {
		name      string
		firstResp string
	}{
		{
			name:      "truncated_mid_object",
			firstResp: `{"kind":"custom","explanation":"磁盘空间告警","rule_draft":{"name":"HostDiskLow","expr":"node_filesystem_avail_bytes < 100"`,
		},
		{
			name:      "empty_response",
			firstResp: "   ",
		},
		{
			name:      "unclosed_markdown_fence_truncated_json",
			firstResp: "```json\n" + `{"kind":"custom","explanation":"磁盘空间告警","rule_draft":{"name":"HostDiskLow"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeLLMClient{
				responses: []string{tc.firstResp, validResp},
			}
			initialMsgs := []llm.Message{{Role: llm.RoleUser, Text: "帮我配置磁盘空间不足告警"}}
			got, err := callDraftLLM(context.Background(), client, "system prompt", initialMsgs)
			if err != nil {
				t.Fatalf("expected recovery on retry, got error: %v", err)
			}
			if client.calls.Load() != 2 {
				t.Fatalf("expected 2 LLM calls (1 truncated + 1 retry), got %d", client.calls.Load())
			}
			if len(client.requests) != 2 || client.requests[0].MaxTokens != 4096 || client.requests[1].MaxTokens != 4096 {
				t.Fatalf("expected MaxTokens=4096 on both calls, got: %+v", client.requests)
			}
			if got.Kind != "custom" || len(got.RuleDraft) == 0 {
				t.Fatalf("unexpected recovered draft: %+v", got)
			}
			// Ensure retry prompt never sends an empty assistant message and reminds about compact JSON.
			retryMsgs := client.requests[1].Messages
			for _, m := range retryMsgs {
				if strings.TrimSpace(m.Text) == "" {
					t.Fatalf("retry request must not contain empty message: %+v", retryMsgs)
				}
			}
			lastRetry := retryMsgs[len(retryMsgs)-1]
			if lastRetry.Role != llm.RoleUser || !strings.Contains(lastRetry.Text, "JSON") {
				t.Fatalf("expected final retry user reminder mentioning JSON, got: %+v", lastRetry)
			}
		})
	}

	t.Run("non_truncated_invalid_json_fails_fast", func(t *testing.T) {
		client := &fakeLLMClient{
			responses: []string{"sorry, I cannot do that"},
		}
		if _, err := callDraftLLM(context.Background(), client, "sys", []llm.Message{{Role: llm.RoleUser, Text: "test"}}); err == nil {
			t.Fatal("expected error for non-JSON response")
		}
		if client.calls.Load() != 1 {
			t.Fatalf("expected single call without retry for non-truncated garbage, got %d", client.calls.Load())
		}
	})
}

func TestNoiseDiagnoseSwitchToAnomalyExtractsValidSignal(t *testing.T) {
	serviceHighLatencyExpr := `histogram_quantile(0.99, sum by (service, le) (rate(traces_spanmetrics_latency_bucket{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m]))) > 2
and
sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m])) > 0.1`

	serviceHighErrorRateExpr := `(
    sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER", status_code="STATUS_CODE_ERROR"}[2m]))
  /
    sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[2m]))
) * 100 > 5
and
sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER", status_code="STATUS_CODE_ERROR"}[2m])) > 0.1
unless (
  sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[2m]))
    < 0.75 * avg_over_time((sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[2m])))[15m:1m] offset 2m)
  and
  sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER", status_code="STATUS_CODE_ERROR"}[2m]))
    <= 1.05 * avg_over_time((sum by (service) (rate(traces_spanmetrics_calls_total{span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER", status_code="STATUS_CODE_ERROR"}[2m])))[15m:1m] offset 2m)
)`

	svc := newTestAlertService(t, "")
	avgMins := 2.5
	noisyStats := AnomalyNoise{
		Firings7d:       6,
		Firings30d:      12,
		AvgMinutes30d:   &avgMins,
		Investigated30d: 4,
		NoFault30d:      3,
	}

	validCases := []struct {
		name          string
		ruleName      string
		custom        *customRule
		loaded        *v1.AlertingRule
		wantSubstring string
		wantCategory  string
	}{
		{
			name:     "builtin_ServiceHighLatency",
			ruleName: "ServiceHighLatency",
			loaded: &v1.AlertingRule{
				Name:     "ServiceHighLatency",
				Query:    serviceHighLatencyExpr,
				Duration: 300,
				Labels:   model.LabelSet{"severity": "warning"},
			},
			wantSubstring: "histogram_quantile",
			wantCategory:  "latency",
		},
		{
			name:     "builtin_ServiceHighErrorRate",
			ruleName: "ServiceHighErrorRate",
			loaded: &v1.AlertingRule{
				Name:     "ServiceHighErrorRate",
				Query:    serviceHighErrorRateExpr,
				Duration: 60,
				Labels:   model.LabelSet{"severity": "critical"},
			},
			wantSubstring: "traces_spanmetrics_calls_total",
			wantCategory:  "error_rate",
		},
		{
			name:     "custom_comparison_with_volume_guard",
			ruleName: "CheckoutSlowQueries",
			custom: &customRule{
				ruleSpec: ruleSpec{
					Name:     "CheckoutSlowQueries",
					Expr:     `(sum by (service) (rate(http_requests_total{status=~"5.."}[5m])) / sum by (service) (rate(http_requests_total[5m]))) > 0.05 and sum by (service) (rate(http_requests_total[5m])) > 10`,
					For:      "5m",
					Severity: "error",
				},
			},
			wantSubstring: "http_requests_total",
			wantCategory:  "saturation",
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			var cr customRule
			isCustom := false
			if tc.custom != nil {
				cr = *tc.custom
				isCustom = true
			}
			var ar v1.AlertingRule
			hasLoaded := false
			if tc.loaded != nil {
				ar = *tc.loaded
				hasLoaded = true
			}

			diag, noisy := diagnoseStandardRule(tc.ruleName, cr, isCustom, ar, hasLoaded, noisyStats)
			if !noisy {
				t.Fatalf("expected %s to be diagnosed as noisy", tc.ruleName)
			}

			var switchRec *NoiseRecommendation
			for i := range diag.Recommendations {
				if diag.Recommendations[i].Action == "switch_to_anomaly" {
					switchRec = &diag.Recommendations[i]
					break
				}
			}
			if switchRec == nil {
				t.Fatalf("expected switch_to_anomaly recommendation for %s, got: %+v", tc.ruleName, diag.Recommendations)
			}

			var patch map[string]any
			if err := json.Unmarshal(switchRec.CandidatePatch, &patch); err != nil {
				t.Fatalf("unmarshal candidate_patch: %v", err)
			}
			signal, _ := patch["signal"].(string)
			if strings.TrimSpace(signal) == "" {
				t.Fatalf("expected non-empty signal in candidate_patch, got: %s", string(switchRec.CandidatePatch))
			}
			if !strings.Contains(signal, tc.wantSubstring) {
				t.Fatalf("signal %q missing expected metric/func %q", signal, tc.wantSubstring)
			}
			if gotCat, _ := patch["category"].(string); gotCat != tc.wantCategory {
				t.Fatalf("expected category %q, got %q", tc.wantCategory, gotCat)
			}

			// Verify extracted signal parses cleanly as a comparison-free vector expression.
			parsed, err := parser.ParseExpr(signal)
			if err != nil {
				t.Fatalf("extracted signal failed PromQL parse: %v (signal=%q)", err, signal)
			}
			if parsed.Type() != parser.ValueTypeVector {
				t.Fatalf("extracted signal must be vector, got %v (signal=%q)", parsed.Type(), signal)
			}
			if bin, ok := parsed.(*parser.BinaryExpr); ok {
				if bin.Op.IsComparisonOperator() || bin.Op == parser.LAND || bin.Op == parser.LOR || bin.Op == parser.LUNLESS {
					t.Fatalf("extracted signal still has top-level comparison/logical operator %s: %q", bin.Op, signal)
				}
			}

			// Verify candidate_patch passes backtestAnomaly validation with valid: true!
			bt := svc.Backtest(context.Background(), BacktestRequest{Kind: "anomaly", Window: "24h", Rule: switchRec.CandidatePatch})
			if !bt.Valid || len(bt.Issues) > 0 {
				t.Fatalf("backtestAnomaly rejected candidate_patch for %s: valid=%v issues=%v summary=%q patch=%s",
					tc.ruleName, bt.Valid, bt.Issues, bt.Summary, string(switchRec.CandidatePatch))
			}
			if bt.GeneratedPromQL == "" || len(bt.RecordingRules) == 0 {
				t.Fatalf("expected generated anomaly PromQL and recording rules, got: %+v", bt)
			}
		})
	}

	// Negative cases: rules with no extractable / unsuitable metric signal must omit switch_to_anomaly.
	omitCases := []struct {
		name     string
		ruleName string
		expr     string
	}{
		{name: "empty_expr", ruleName: "HistoricalDeletedRule", expr: ""},
		{name: "excluded_up_metric", ruleName: "PlatformComponentDown", expr: `up{job="prometheus"} == 0`},
		{name: "scalar_only", ruleName: "ConstantAlert", expr: `1 > 0`},
	}
	for _, tc := range omitCases {
		t.Run("omit_"+tc.name, func(t *testing.T) {
			var ar v1.AlertingRule
			hasLoaded := tc.expr != ""
			if hasLoaded {
				ar = v1.AlertingRule{Name: tc.ruleName, Query: tc.expr, Labels: model.LabelSet{"severity": "warning"}}
			}
			diag, noisy := diagnoseStandardRule(tc.ruleName, customRule{}, false, ar, hasLoaded, noisyStats)
			if !noisy {
				t.Fatalf("expected %s to be diagnosed as noisy", tc.ruleName)
			}
			for _, rec := range diag.Recommendations {
				if rec.Action == "switch_to_anomaly" {
					t.Fatalf("expected switch_to_anomaly to be omitted for %s, but got patch: %s", tc.ruleName, string(rec.CandidatePatch))
				}
			}
		})
	}
}
