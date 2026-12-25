package dslcopilot

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/llm"
)

type fakeLLMClient struct {
	replies []string
	reqs    []llm.Request
	idx     int
}

func (f *fakeLLMClient) Chat(_ context.Context, req llm.Request, _ func(string)) (llm.Response, error) {
	f.reqs = append(f.reqs, req)
	if f.idx >= len(f.replies) {
		return llm.Response{Text: f.replies[len(f.replies)-1], StopReason: llm.StopEnd}, nil
	}
	text := f.replies[f.idx]
	f.idx++
	return llm.Response{Text: text, StopReason: llm.StopEnd}, nil
}

type fakeModels struct {
	client llm.Client
	err    error
}

func (f *fakeModels) Default(_ context.Context, _ string) (llm.Client, llm.Model, error) {
	if f.err != nil {
		return nil, llm.Model{}, f.err
	}
	return f.client, llm.Model{ID: 1, Name: "fake-model", ModelID: "fake-model", Enabled: true}, nil
}

func TestSimulatePolicy_P1SilenceHighRisk(t *testing.T) {
	svc := New(Deps{}, nil)
	svc.alertLoader = func(_ context.Context, _ int) ([]replayedAlert, error) {
		return []replayedAlert{
			normalizeAlert("CheckoutDown", "P1", "checkout", "pod-1", map[string]string{
				"alertname": "CheckoutDown",
				"severity":  "critical",
				"service":   "checkout",
			}, time.Now(), false),
			normalizeAlert("HighLatency", "P3", "checkout", "pod-2", map[string]string{
				"alertname": "HighLatency",
				"severity":  "warning",
				"service":   "checkout",
			}, time.Now(), false),
		}, nil
	}

	res, err := svc.SimulatePolicy(context.Background(), SimulatePolicyRequest{
		Kind:         "silence",
		LookbackDays: 7,
		Candidate: json.RawMessage(`{
			"comment": "maintenance silence",
			"duration": "2h",
			"matchers": [{"label": "service", "op": "=", "value": "checkout"}]
		}`),
	})
	if err != nil {
		t.Fatalf("SimulatePolicy failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid simulation, issues=%v", res.Issues)
	}
	if res.RealAlertCount != 2 || res.TotalReplayed != 2 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if res.NewlySilencedCount != 2 {
		t.Fatalf("expected 2 newly silenced, got %d", res.NewlySilencedCount)
	}
	if res.P1AffectedCount != 1 {
		t.Fatalf("expected 1 P1 affected, got %d", res.P1AffectedCount)
	}
	if res.RiskLevel != "high" {
		t.Fatalf("expected risk_level=high for silenced P1 alert, got %q", res.RiskLevel)
	}
	if len(res.RiskWarnings) == 0 {
		t.Fatalf("expected explicit P1 risk warning")
	}
}

func TestSimulatePolicy_P1InhibitRegression(t *testing.T) {
	svc := New(Deps{}, nil)
	res, err := svc.SimulatePolicy(context.Background(), SimulatePolicyRequest{
		Kind: "inhibit",
		Candidate: json.RawMessage(`{
			"name": "bad-inhibit-p1",
			"source": [{"label": "alertname", "op": "=", "value": "NodeHighCPU"}],
			"target": [{"label": "severity", "op": "=", "value": "critical"}],
			"equal": ["service"],
			"enabled": true
		}`),
		SyntheticAlerts: []SyntheticAlert{
			{Alertname: "NodeHighCPU", Severity: "P3", Service: "payment", Labels: map[string]string{"severity": "warning"}},
			{Alertname: "PaymentDown", Severity: "P1", Service: "payment", Labels: map[string]string{"severity": "critical"}},
		},
	})
	if err != nil {
		t.Fatalf("SimulatePolicy failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid inhibit simulation, issues=%v", res.Issues)
	}
	if res.NewlyInhibitedCount != 1 {
		t.Fatalf("expected 1 newly inhibited alert, got %d", res.NewlyInhibitedCount)
	}
	if res.P1AffectedCount != 1 || res.RiskLevel != "high" {
		t.Fatalf("expected P1 high risk, got p1=%d risk=%q warnings=%v", res.P1AffectedCount, res.RiskLevel, res.RiskWarnings)
	}
	foundInhibited := false
	for _, sample := range res.Samples {
		if sample.Alertname == "PaymentDown" && sample.InhibitedBy == "bad-inhibit-p1" && sample.Changed {
			foundInhibited = true
		}
	}
	if !foundInhibited {
		t.Fatalf("expected PaymentDown sample to show inhibited_by=bad-inhibit-p1, got %+v", res.Samples)
	}
}

func TestSimulatePolicy_RouteChangeAndInvalidRegex(t *testing.T) {
	svc := New(Deps{}, nil)

	// 1. Valid route rerouting warning alerts to slack-ops
	res, err := svc.SimulatePolicy(context.Background(), SimulatePolicyRequest{
		Kind: "policy",
		Candidate: json.RawMessage(`{
			"name": "warning-to-slack",
			"parent": "default",
			"order": 5,
			"matchers": [{"label": "severity", "op": "=", "value": "warning"}],
			"channels": ["slack-ops"]
		}`),
		SyntheticAlerts: []SyntheticAlert{
			{Alertname: "DiskWarn", Severity: "P3", Service: "api", Labels: map[string]string{"severity": "warning"}},
			{Alertname: "APIDown", Severity: "P1", Service: "api", Labels: map[string]string{"severity": "critical"}},
		},
	})
	if err != nil {
		t.Fatalf("SimulatePolicy failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid policy simulation, issues=%v", res.Issues)
	}
	if res.ReroutedCount != 1 || res.P1AffectedCount != 0 {
		t.Fatalf("expected 1 rerouted and 0 P1 affected, got %+v", res)
	}
	var diskSample PolicySimSample
	for _, s := range res.Samples {
		if s.Alertname == "DiskWarn" {
			diskSample = s
		}
	}
	if !diskSample.Changed || diskSample.BeforeAction != "notify:*" || diskSample.AfterAction != "notify:slack-ops" {
		t.Fatalf("unexpected DiskWarn transition: %+v", diskSample)
	}

	// 2. Invalid RE2 regex matcher rejected cleanly
	badRes, err := svc.SimulatePolicy(context.Background(), SimulatePolicyRequest{
		Kind: "policy",
		Candidate: json.RawMessage(`{
			"name": "broken-regex",
			"parent": "default",
			"matchers": [{"label": "service", "op": "=~", "value": "[unclosed("}],
			"channels": ["slack-ops"]
		}`),
	})
	if err != nil {
		t.Fatalf("SimulatePolicy unexpected error: %v", err)
	}
	if badRes.Valid || len(badRes.Issues) == 0 {
		t.Fatalf("expected invalid regex rejection, got %+v", badRes)
	}
}

func TestSimulatePolicy_IntervalMutesWindow(t *testing.T) {
	svc := New(Deps{}, nil)
	res, err := svc.SimulatePolicy(context.Background(), SimulatePolicyRequest{
		Kind: "interval",
		Candidate: json.RawMessage(`{
			"name": "nightly-window",
			"location": "Asia/Shanghai",
			"times": [{"weekdays": ["sunday"], "times": [{"start_time": "02:00", "end_time": "04:00"}]}]
		}`),
		SyntheticAlerts: []SyntheticAlert{
			{
				Alertname: "BackupSlow",
				Severity:  "P3",
				Service:   "db",
				Labels:    map[string]string{"severity": "warning"},
				FiredAt:   "2026-11-22T02:30:00+08:00", // Sunday 02:30 CST
			},
			{
				Alertname: "BackupSlowDay",
				Severity:  "P3",
				Service:   "db",
				Labels:    map[string]string{"severity": "warning"},
				FiredAt:   "2026-11-22T14:30:00+08:00", // Sunday 14:30 CST
			},
		},
	})
	if err != nil {
		t.Fatalf("SimulatePolicy interval failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid interval simulation, issues=%v", res.Issues)
	}
	if res.NewlySilencedCount != 1 {
		t.Fatalf("expected 1 muted alert in window, got %d (samples=%+v)", res.NewlySilencedCount, res.Samples)
	}
}

func TestDraftPolicy_AutoRepairPass(t *testing.T) {
	fakeClient := &fakeLLMClient{
		replies: []string{
			// Pass 1: broken regex in matcher
			`{"kind":"policy","explanation":"route staging warnings","candidate":{"name":"staging-warn","parent":"default","matchers":[{"label":"env","op":"=~","value":"(staging|dev"}],"channels":["feishu-dev"]}}`,
			// Pass 2: repaired valid RE2 regex
			`{"kind":"policy","explanation":"route staging warnings","candidate":{"name":"staging-warn","parent":"default","matchers":[{"label":"env","op":"=~","value":"^(staging|dev)$"}],"channels":["feishu-dev"]}}`,
		},
	}
	svc := New(Deps{Models: &fakeModels{client: fakeClient}}, nil)
	svc.channelLoader = func(_ context.Context) ([]string, error) { return []string{"feishu-dev", "pagerduty-p1"}, nil }
	svc.alertLoader = func(_ context.Context, _ int) ([]replayedAlert, error) {
		return []replayedAlert{
			normalizeAlert("HighMem", "P3", "orders", "", map[string]string{"env": "staging", "severity": "warning"}, time.Now(), false),
		}, nil
	}

	res, err := svc.DraftPolicy(context.Background(), DraftPolicyRequest{
		Prompt: "把 staging 和 dev 环境的告警路由到 feishu-dev",
		Kind:   "policy",
	})
	if err != nil {
		t.Fatalf("DraftPolicy failed: %v", err)
	}
	if len(fakeClient.reqs) != 2 {
		t.Fatalf("expected 2 LLM calls (initial + 1 repair pass), got %d", len(fakeClient.reqs))
	}
	if res.Simulation == nil || !res.Simulation.Valid {
		t.Fatalf("expected repaired draft simulation to be valid, got sim=%+v issues=%v", res.Simulation, res.Issues)
	}
	if res.Simulation.ReroutedCount != 1 {
		t.Fatalf("expected 1 rerouted alert, got %+v", res.Simulation)
	}
}

func TestHTTPHandlers_RBACAndRoutes(t *testing.T) {
	svc := New(Deps{}, nil)

	reqBody := bytes.NewBufferString(`{"kind":"silence","candidate":{"matchers":[{"label":"service","op":"=","value":"demo"}]}}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/dsl/alert-policy/simulate", reqBody)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	svc.handleSimulatePolicy(rec, req, auth.User{Username: "viewer1", Role: "viewer"})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"valid":true`) {
		t.Fatalf("unexpected response body: %s", rec.Body.String())
	}

	// Test redaction HTTP handler
	redReq := httptest.NewRequest(http.MethodPost, "/api/v1/dsl/redaction/test",
		bytes.NewBufferString(`{"pattern":"tok_[0-9]{6}","positive_samples":["a=tok_123456"],"negative_samples":["trace_id=abc"]}`))
	redReq.Header.Set("Content-Type", "application/json")
	redRec := httptest.NewRecorder()
	svc.handleTestRedaction(redRec, redReq, auth.User{Username: "viewer1", Role: "viewer"})
	if redRec.Code != http.StatusOK || !strings.Contains(redRec.Body.String(), `"ready_to_save":true`) {
		t.Fatalf("unexpected redaction response: %d %s", redRec.Code, redRec.Body.String())
	}

	// Test query translate HTTP handler (deterministic query_to_nl without LLM)
	trReq := httptest.NewRequest(http.MethodPost, "/api/v1/dsl/query/translate",
		bytes.NewBufferString(`{"dialect":"promql","direction":"query_to_nl","input":"rate(http_requests_total{service=\"api\"}[5m])"}`))
	trReq.Header.Set("Content-Type", "application/json")
	trRec := httptest.NewRecorder()
	svc.handleTranslateQuery(trRec, trReq, auth.User{Username: "viewer1", Role: "viewer"})
	if trRec.Code != http.StatusOK || !strings.Contains(trRec.Body.String(), `"valid":true`) {
		t.Fatalf("unexpected translate response: %d %s", trRec.Code, trRec.Body.String())
	}

	// Test draft handler returns 503 when no LLM is configured
	draftReq := httptest.NewRequest(http.MethodPost, "/api/v1/dsl/alert-policy/ai-draft",
		bytes.NewBufferString(`{"prompt":"route warnings to slack"}`))
	draftReq.Header.Set("Content-Type", "application/json")
	draftRec := httptest.NewRecorder()
	svc.handleDraftPolicy(draftRec, draftReq, auth.User{Username: "op1", Role: "operator"})
	if draftRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 without model, got %d: %s", draftRec.Code, draftRec.Body.String())
	}

	// Verify Register wires routes cleanly without panic.
	_ = httpapi.ReadOnly(svc)
}

func TestSimulatePolicy_SilenceRejectsRegexAndDuplicateLabels(t *testing.T) {
	svc := New(Deps{}, nil)

	cases := []struct {
		name      string
		candidate string
		wantSub   string
	}{
		{
			name:      "regex_op_eq_tilde",
			candidate: `{"comment":"maint","duration":"2h","matchers":[{"label":"service","op":"=~","value":"checkout|payment"}]}`,
			wantSub:   "精确匹配",
		},
		{
			name:      "regex_op_neq_tilde",
			candidate: `{"comment":"maint","duration":"2h","matchers":[{"label":"service","op":"=","value":"checkout"},{"label":"env","op":"!~","value":"prod.*"}]}`,
			wantSub:   "精确匹配",
		},
		{
			name:      "is_regex_true",
			candidate: `{"comment":"maint","duration":"2h","matchers":[{"name":"service","value":"checkout.*","is_regex":true,"is_equal":true}]}`,
			wantSub:   "精确匹配",
		},
		{
			name:      "duplicate_label_names",
			candidate: `{"comment":"maint","duration":"2h","matchers":[{"label":"service","op":"=","value":"checkout"},{"label":"service","op":"!=","value":"payment"}]}`,
			wantSub:   "重复",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := svc.SimulatePolicy(context.Background(), SimulatePolicyRequest{
				Kind:      "silence",
				Candidate: json.RawMessage(tc.candidate),
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Valid || len(res.Issues) == 0 {
				t.Fatalf("expected invalid silence, got %+v", res)
			}
			joined := strings.Join(res.Issues, "; ")
			if !strings.Contains(joined, tc.wantSub) {
				t.Fatalf("expected issue containing %q, got %q", tc.wantSub, joined)
			}
		})
	}

	// Exact = and != matchers with unique labels still succeed.
	okRes, err := svc.SimulatePolicy(context.Background(), SimulatePolicyRequest{
		Kind:      "silence",
		Candidate: json.RawMessage(`{"comment":"maint","duration":"2h","matchers":[{"label":"service","op":"=","value":"checkout"},{"label":"severity","op":"!=","value":"critical"}]}`),
	})
	if err != nil || !okRes.Valid {
		t.Fatalf("expected valid exact silence, got err=%v res=%+v", err, okRes)
	}
}

func TestDraftPolicy_EnforcesKindHintAndRepairsDrift(t *testing.T) {
	// 1. Pass 1 drifts from requested kind="policy" to kind="silence"; repair pass fixes to "policy".
	fakeRepair := &fakeLLMClient{
		replies: []string{
			`{"kind":"silence","explanation":"drifted to silence","candidate":{"comment":"mute","duration":"2h","matchers":[{"label":"service","op":"=","value":"checkout"}]}}`,
			`{"kind":"policy","explanation":"repaired to policy","candidate":{"name":"checkout-warn","parent":"default","matchers":[{"label":"service","op":"=","value":"checkout"}],"channels":["slack-ops"]}}`,
		},
	}
	svc := New(Deps{Models: &fakeModels{client: fakeRepair}}, nil)
	svc.alertLoader = func(_ context.Context, _ int) ([]replayedAlert, error) {
		return []replayedAlert{
			normalizeAlert("CheckoutWarn", "P3", "checkout", "", map[string]string{"service": "checkout", "severity": "warning"}, time.Now(), false),
		}, nil
	}
	res, err := svc.DraftPolicy(context.Background(), DraftPolicyRequest{
		Prompt: "把 checkout 的告警路由到 slack-ops",
		Kind:   "policy",
	})
	if err != nil {
		t.Fatalf("DraftPolicy failed: %v", err)
	}
	if len(fakeRepair.reqs) != 2 {
		t.Fatalf("expected 2 LLM calls (initial drift + repair), got %d", len(fakeRepair.reqs))
	}
	if res.Kind != "policy" || res.Simulation == nil || !res.Simulation.Valid || len(res.Issues) != 0 {
		t.Fatalf("expected repaired policy draft, got %+v", res)
	}

	// 2. If LLM still drifts on repair pass, DraftPolicy returns issues and never reports valid simulation.
	fakeStillDrifts := &fakeLLMClient{
		replies: []string{
			`{"kind":"silence","explanation":"drifted 1","candidate":{"comment":"mute","duration":"2h","matchers":[{"label":"service","op":"=","value":"checkout"}]}}`,
			`{"kind":"inhibit","explanation":"drifted 2","candidate":{"name":"inh","source":[{"label":"a","op":"=","value":"1"}],"target":[{"label":"b","op":"=","value":"2"}]}}`,
		},
	}
	svc2 := New(Deps{Models: &fakeModels{client: fakeStillDrifts}}, nil)
	res2, err := svc2.DraftPolicy(context.Background(), DraftPolicyRequest{
		Prompt: "route checkout warnings",
		Kind:   "policy",
	})
	if err != nil {
		t.Fatalf("DraftPolicy failed: %v", err)
	}
	if res2.Kind != "policy" || res2.Simulation != nil || len(res2.Issues) == 0 || !strings.Contains(res2.Issues[0], "kind 不匹配") {
		t.Fatalf("expected kind mismatch issue and nil simulation, got %+v", res2)
	}

	// 3. Silence prompt instructs exact matchers, and regex drift triggers repair pass.
	fakeSilence := &fakeLLMClient{
		replies: []string{
			`{"kind":"silence","explanation":"regex silence","candidate":{"comment":"maint","duration":"2h","matchers":[{"label":"service","op":"=~","value":"checkout.*"}]}}`,
			`{"kind":"silence","explanation":"exact silence","candidate":{"comment":"maint","duration":"2h","matchers":[{"label":"service","op":"=","value":"checkout"}]}}`,
		},
	}
	svc3 := New(Deps{Models: &fakeModels{client: fakeSilence}}, nil)
	res3, err := svc3.DraftPolicy(context.Background(), DraftPolicyRequest{
		Prompt: "静默 checkout 服务 2 小时",
		Kind:   "silence",
	})
	if err != nil {
		t.Fatalf("DraftPolicy silence failed: %v", err)
	}
	if len(fakeSilence.reqs) != 2 {
		t.Fatalf("expected repair pass when silence uses regex, got %d calls", len(fakeSilence.reqs))
	}
	if !strings.Contains(fakeSilence.reqs[0].System, "is_regex:true") {
		t.Fatalf("expected silence exact-matcher guidance in system prompt")
	}
	if res3.Simulation == nil || !res3.Simulation.Valid {
		t.Fatalf("expected repaired exact silence to be valid, got %+v", res3)
	}
}
