package dslcopilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/alertpolicy"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/notify"
	"picus/internal/testdb"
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

// Rows are streamed oldest first, as in the incident service. A read
// error can follow rows already seen by the caller.
type testPolicyHistory struct {
	rows []incidents.PolicyAlert
	err  error
}

func (h *testPolicyHistory) PolicyHistory(_ context.Context, _, _ time.Time, limit int, sources bool, visit func(incidents.PolicyAlert, bool)) (int, error) {
	for i, row := range h.rows {
		target := i >= len(h.rows)-limit
		if target || sources {
			visit(row, target)
		}
	}
	return len(h.rows), h.err
}

type testPolicyChannels struct {
	view  notify.PolicyChannels
	err   error
	reads int
}

func (c *testPolicyChannels) PolicyChannels(context.Context) (notify.PolicyChannels, error) {
	c.reads++
	return c.view, c.err
}

func TestSimulatePolicy_P1SilenceHighRisk(t *testing.T) {
	svc := New(Deps{}, nil)
	svc.deps.History = &testPolicyHistory{rows: []incidents.PolicyAlert{
		{Alertname: "CheckoutDown", Severity: "P1", Service: "checkout", Labels: map[string]string{
			"alertname": "CheckoutDown", "severity": "critical", "service": "checkout", "instance": "pod-1",
		}, FiredAt: time.Now()},
		{Alertname: "HighLatency", Severity: "P3", Service: "checkout", Labels: map[string]string{
			"alertname": "HighLatency", "severity": "warning", "service": "checkout", "instance": "pod-2",
		}, FiredAt: time.Now()},
	}}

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

func TestSimulatePolicyTargetCoverage(t *testing.T) {
	const candidate = `{"name":"drop-p1","matchers":[{"label":"severity","op":"=","value":"P1"}],"channels":[]}`
	model := &fakeLLMClient{replies: []string{`{"kind":"policy","explanation":"All P1 alerts are safe","candidate":` + candidate + `}`}}
	svc := New(Deps{Models: &fakeModels{client: model}}, nil)
	end := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return end }
	start := end.AddDate(0, 0, -7)
	history := &testPolicyHistory{rows: []incidents.PolicyAlert{{Alertname: "OnlyP1", Severity: "P1", Service: "billing", FiredAt: start}}}
	svc.deps.History = history
	check := func(t *testing.T, svc *Service, n int) {
		t.Helper()
		res, err := svc.SimulatePolicy(t.Context(), SimulatePolicyRequest{Kind: "policy", Candidate: json.RawMessage(candidate)})
		if err != nil || !res.Valid || res.Coverage == nil {
			t.Fatalf("history=%d: %v, %v", n, res.Issues, err)
		}
		c := res.Coverage
		if !c.WindowStart.Equal(start) || !c.WindowEnd.Equal(end) || c.RealAlertTotal != n ||
			c.TargetsTruncated != (n > 200) || c.SourcesTruncated || c.Complete != (n <= 200) ||
			res.TotalReplayed != min(n, 200) || res.RealAlertCount != res.TotalReplayed || res.UnknownCount != 0 || len(res.Samples) != maxSampleOutput {
			t.Fatalf("history=%d, replayed=%d, coverage=%+v, unknown=%d, examples=%d", n, res.TotalReplayed, c, res.UnknownCount, len(res.Samples))
		}
		if n <= 200 {
			if res.RiskLevel != "high" || res.P1AffectedCount != 1 || res.Samples[0].Alertname != "OnlyP1" || res.Samples[0].AfterAction != "dropped" {
				t.Fatalf("oldest P1 missed with %d targets: risk=%s, sample=%+v", n, res.RiskLevel, res.Samples[0])
			}
		} else if res.P1AffectedCount != 0 || res.RiskLevel != "medium" {
			t.Fatalf("truncated replay: P1 affected=%d, risk=%s", res.P1AffectedCount, res.RiskLevel)
		}
	}
	for _, n := range []int{199, 200, 201} {
		for len(history.rows) < n {
			at := start.Add(time.Duration(len(history.rows)) * time.Minute)
			history.rows = append(history.rows, incidents.PolicyAlert{Alertname: "Noise", Severity: "P3", Service: "demo", FiredAt: at})
		}
		check(t, svc, n)
	}
	draft, err := svc.DraftPolicy(t.Context(), DraftPolicyRequest{Kind: "policy", Prompt: "check P1"})
	if err != nil || draft.Simulation == nil || !draft.Simulation.Coverage.TargetsTruncated || draft.Explanation != "" ||
		!strings.Contains(model.reqs[0].Messages[0].Text, "200/201") {
		t.Fatalf("draft lost replay scope: explanation=%q err=%v", draft.Explanation, err)
	}
	out, err := svc.simulateAlertPolicyTool().Run(t.Context(), auth.User{}, json.RawMessage(`{"kind":"policy","candidate":`+candidate+`}`))
	var result SimulatePolicyResponse
	if err != nil || json.Unmarshal([]byte(out.Content), &result) != nil || result.Coverage == nil || result.Coverage.Complete ||
		result.Coverage.RealAlertTotal != 201 || !strings.Contains(out.Summary, "200/201") || !strings.Contains(out.Summary, "证据不足") {
		t.Fatalf("tool lost replay scope: %q, %v", out.Summary, err)
	}
	t.Run("PostgreSQL", func(t *testing.T) {
		db := testdb.New("dslcopilot")
		defer db.Close()
		pool := db.Pool(t)
		sqlSvc := New(Deps{History: incidents.New(pool, nil, config.Config{}, nil)}, nil)
		sqlSvc.now = svc.now
		added := 0
		for _, n := range []int{199, 200, 201} {
			_, err := pool.Exec(t.Context(), `
				INSERT INTO incidents(group_key,title,severity,status,started_at,last_seen_at)
				SELECT 'sample-'||i, CASE WHEN i=0 THEN 'OnlyP1' ELSE 'Noise' END,
				       CASE WHEN i=0 THEN 'P1' ELSE 'P3' END, 'firing', $1::timestamptz + i*interval '1 minute', $2
				FROM generate_series($3::int, $4::int) i`, start, end, added, n-1)
			if err != nil {
				t.Fatal(err)
			}
			check(t, sqlSvc, n)
			added = n
		}
	})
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

func TestSimulatePolicyInhibitAtTargetTime(t *testing.T) {
	svc := New(Deps{History: &testPolicyHistory{}}, nil)
	at := time.Date(2026, 11, 22, 2, 0, 0, 0, time.UTC)
	stamp := func(d time.Duration) string { return at.Add(d).Format(time.RFC3339) }
	const hour = time.Hour
	for _, tc := range []struct {
		name, start, end   string
		inhibited, unknown int
	}{
		{"future", stamp(74 * hour), "", 0, 0},
		{"recovered", stamp(-3 * hour), stamp(-hour), 0, 0},
		{"exact end", stamp(-hour), stamp(0), 0, 0},
		{"same instant", stamp(0), "", 1, 0},
		{"inside maintenance", stamp(-hour), stamp(hour), 1, 0},
		{"missing end", stamp(-hour), "", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := SimulatePolicyRequest{
				Kind:      "inhibit",
				Candidate: json.RawMessage(`{"name":"maintenance","source":[{"label":"alertname","op":"=","value":"Maintenance"}],"target":[{"label":"severity","op":"=","value":"P1"}],"equal":["service"]}`),
				SyntheticAlerts: []SyntheticAlert{
					{Alertname: "Down", Service: "db", Severity: "P1", FiredAt: stamp(0)},
					{Alertname: "Maintenance", Service: "db", Severity: "P3", FiredAt: tc.start, EndsAt: tc.end},
					{Alertname: "Maintenance", Service: "other", Severity: "P3", FiredAt: stamp(-hour)},
				},
			}
			res, err := svc.SimulatePolicy(context.Background(), req)
			if err != nil || !res.Valid || res.NewlyInhibitedCount != tc.inhibited || res.P1AffectedCount != tc.inhibited ||
				res.UnknownCount != tc.unknown || res.ReroutedCount != 0 || len(res.Samples) != 3 {
				t.Fatalf("unexpected temporal replay: %+v, %v", res, err)
			}
			for _, sample := range res.Samples {
				if sample.Alertname == "Down" && (sample.Unknown != (tc.unknown != 0) || (sample.AfterAction == "unknown") != sample.Unknown || sample.Changed != (tc.inhibited != 0)) {
					t.Fatalf("unexpected target sample: %+v", sample)
				}
			}
		})
	}
}

func TestSimulatePolicyGenerationHistory(t *testing.T) {
	db := testdb.New("dslcopilot")
	defer db.Close()
	pool := db.Pool(t)
	now := time.Now().UTC().Truncate(time.Second)
	// Same fingerprint in two generations. The first spans the lookback edge.
	// It is a possible source but not an extra target in the one-day report.
	_, err := pool.Exec(t.Context(), `
		WITH incident AS (
			INSERT INTO incidents (group_key,title,severity,status,service,started_at,last_seen_at)
			VALUES ('replay-maint','Maintenance','P3','resolved','db',$1::timestamptz - interval '30h',$1) RETURNING id
		), alert AS (
			INSERT INTO incident_alerts (incident_id,fingerprint,status,labels,starts_at)
			SELECT id,'maint','resolved','{"alertname":"Maintenance","service":"db"}',$1::timestamptz - interval '5h' FROM incident
			RETURNING incident_id,fingerprint
		)
		INSERT INTO incident_alert_generations (incident_id,fingerprint,starts_at,ends_at)
		SELECT incident_id,fingerprint,$1::timestamptz - interval '30h',$1::timestamptz - interval '12h' FROM alert
		UNION ALL
		SELECT incident_id,fingerprint,$1::timestamptz - interval '5h',$1::timestamptz - interval '1h' FROM alert`, now)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{History: incidents.New(pool, nil, config.Config{}, nil)}, nil)
	req := SimulatePolicyRequest{Kind: "inhibit", LookbackDays: 1,
		Candidate: json.RawMessage(`{"name":"maintenance","source":[{"label":"alertname","op":"=","value":"Maintenance"}],"target":[{"label":"severity","op":"=","value":"P1"}],"equal":["service"]}`)}
	for _, h := range []int{18, 12, 6, 3, 1} {
		req.SyntheticAlerts = append(req.SyntheticAlerts, SyntheticAlert{Alertname: "Down", Severity: "P1", Service: "db", FiredAt: now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339)})
	}
	res, err := svc.SimulatePolicy(t.Context(), req)
	if err != nil || !res.Valid || res.RealAlertCount != 1 || res.TotalReplayed != 6 || res.NewlyInhibitedCount != 2 || res.P1AffectedCount != 2 || res.UnknownCount != 0 ||
		res.Coverage.RealAlertTotal != 1 || !res.Coverage.Complete {
		t.Fatalf("generation replay: %+v, %v", res, err)
	}
	for _, sample := range res.Samples {
		want := sample.FiredAt.Equal(now.Add(-18*time.Hour)) || sample.FiredAt.Equal(now.Add(-3*time.Hour))
		if sample.Changed != want {
			t.Fatalf("wrong source generation: %+v", sample)
		}
	}
	// Sources that started before the window can overflow the index without
	// truncating targets or making any particular target's outcome unknown.
	_, err = pool.Exec(t.Context(), `
		INSERT INTO incidents(group_key,title,severity,status,started_at,last_seen_at)
		SELECT 'source-'||n,'OlderSource','P3','firing',$1::timestamptz - interval '2 days',$1
		FROM generate_series(1,$2::int) n`, now, maxSourcesPerRule+1)
	if err != nil {
		t.Fatal(err)
	}
	sourceOnly, err := svc.SimulatePolicy(t.Context(), SimulatePolicyRequest{Kind: "inhibit", LookbackDays: 1,
		Candidate: json.RawMessage(`{"source":[{"label":"alertname","op":"=","value":"OlderSource"}],"target":[{"label":"alertname","op":"=","value":"Missing"}]}`)})
	if err != nil || !sourceOnly.Valid || sourceOnly.Coverage.RealAlertTotal != 1 || sourceOnly.Coverage.TargetsTruncated ||
		!sourceOnly.Coverage.SourcesTruncated || sourceOnly.Coverage.Complete || sourceOnly.UnknownCount != 0 || sourceOnly.RiskLevel != "medium" {
		t.Fatalf("source-only truncation: %+v, %v", sourceOnly, err)
	}

	// The incident has since escalated. Its earlier warning keeps its own
	// severity, and remains a source even after the target sample fills up.
	_, err = pool.Exec(t.Context(), `
		WITH incident AS (
			INSERT INTO incidents (group_key,title,severity,status,service,started_at,last_seen_at)
			VALUES ('replay-escalated','Maintenance','P1','resolved','db',$1::timestamptz - interval '12h',$1) RETURNING id
		), alert AS (
			INSERT INTO incident_alerts (incident_id,fingerprint,status,labels,starts_at)
			SELECT id,'escalated','resolved','{"alertname":"Maintenance","service":"db","severity":"warning"}',$1::timestamptz - interval '12h' FROM incident
			RETURNING incident_id,fingerprint,starts_at
		)
		INSERT INTO incident_alert_generations (incident_id,fingerprint,starts_at,ends_at)
		SELECT incident_id,fingerprint,starts_at,$1::timestamptz - interval '1h' FROM alert`, now)
	if err != nil {
		t.Fatal(err)
	}
	silence, err := svc.SimulatePolicy(t.Context(), SimulatePolicyRequest{Kind: "silence", LookbackDays: 1,
		Candidate: json.RawMessage(`{"matchers":[{"label":"severity","op":"=","value":"warning"}]}`)})
	if err != nil || silence.P1AffectedCount != 0 || silence.NewlySilencedCount != 1 || silence.Samples[0].Severity != "warning" {
		t.Fatalf("later incident severity leaked into history: %+v, %v", silence, err)
	}
	req.SyntheticAlerts = []SyntheticAlert{{Alertname: "Down", Severity: "P1", Service: "db", FiredAt: now.Add(-10 * time.Hour).Format(time.RFC3339)}}
	check := func(wantTotal, wantInhibited, wantUnknown int) {
		t.Helper()
		got, err := svc.SimulatePolicy(t.Context(), req)
		if err != nil || got.NewlyInhibitedCount != wantInhibited || got.P1AffectedCount != wantInhibited || got.UnknownCount != wantUnknown ||
			got.RealAlertCount != min(wantTotal, maxReplayedReal) || got.Coverage.RealAlertTotal != wantTotal ||
			got.Coverage.TargetsTruncated != (wantTotal > maxReplayedReal) || got.Coverage.SourcesTruncated {
			t.Fatalf("source coverage: %+v, %v", got, err)
		}
	}
	check(2, 1, 0)
	_, err = pool.Exec(t.Context(), `
		INSERT INTO incidents(group_key,title,severity,status,service,started_at,last_seen_at)
		SELECT 'replay-noise-'||n,'Unrelated','P3','firing','cache',$1::timestamptz - interval '9h' + n*interval '1m',$1
		FROM generate_series(1,200) n`, now)
	if err != nil {
		t.Fatal(err)
	}
	check(202, 1, 0)
	// Explicit evidence may confirm the exact timestamp previously inferred by reconciliation.
	if _, err = pool.Exec(t.Context(), `UPDATE incident_alert_generations SET reconciled_at=ends_at, resolved_received_at=ends_at+interval '1m' WHERE fingerprint='escalated'`); err != nil {
		t.Fatal(err)
	}
	check(202, 1, 0)
	// An end copied from receipt time gives only an upper bound, even with no reconciliation.
	if _, err = pool.Exec(t.Context(), `UPDATE incident_alert_generations SET reconciled_at=NULL, resolved_received_at=ends_at WHERE fingerprint='escalated'`); err != nil {
		t.Fatal(err)
	}
	check(202, 0, 1)
}

func TestSimulatePolicySourceLimitPreservesEarlierEvidence(t *testing.T) {
	svc := New(Deps{}, nil)
	start := time.Date(2026, 11, 22, 2, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return start.Add(time.Hour) }
	history := &testPolicyHistory{}
	for i := 0; i <= maxSourcesPerRule; i++ {
		at := start.Add(time.Duration(i) * time.Second)
		end := at.Add(time.Second)
		history.rows = append(history.rows, incidents.PolicyAlert{Alertname: "Maintenance", Severity: "warning", Service: "db", FiredAt: at, EndsAt: &end})
	}
	svc.deps.History = history
	res, err := svc.SimulatePolicy(t.Context(), SimulatePolicyRequest{
		Kind:      "inhibit",
		Candidate: json.RawMessage(`{"name":"maint","source":[{"label":"alertname","op":"=","value":"Maintenance"}],"target":[{"label":"severity","op":"=","value":"P1"}],"equal":["service"]}`),
		SyntheticAlerts: []SyntheticAlert{
			{Alertname: "Earlier", Severity: "P1", Service: "db", FiredAt: start.Format(time.RFC3339)},
			{Alertname: "Omitted", Severity: "P1", Service: "db", FiredAt: start.Add(maxSourcesPerRule * time.Second).Format(time.RFC3339)},
		},
	})
	if err != nil || res.RealAlertCount != maxReplayedReal || res.NewlyInhibitedCount != 1 || res.P1AffectedCount != 1 || res.UnknownCount != 1 || res.Samples[0].Alertname != "Earlier" || res.Samples[1].Alertname != "Omitted" || !res.Samples[1].Unknown ||
		!res.Coverage.TargetsTruncated || !res.Coverage.SourcesTruncated || res.Coverage.Complete || res.RiskLevel != "high" {
		t.Fatalf("incomplete source evidence: %+v, %v", res, err)
	}
}

func TestSimulatePolicySilenceBoundaries(t *testing.T) {
	svc := New(Deps{}, nil)
	req := SimulatePolicyRequest{
		Kind:      "silence",
		Candidate: json.RawMessage(`{"starts_at":"2026-11-22T01:00:00Z","duration":"1h","matchers":[{"label":"service","op":"=","value":"db"}]}`),
		SyntheticAlerts: []SyntheticAlert{
			{Alertname: "Before", Service: "db", FiredAt: "2026-11-22T00:59:59Z"},
			{Alertname: "Start", Service: "db", FiredAt: "2026-11-22T01:00:00Z"},
			{Alertname: "End", Service: "db", FiredAt: "2026-11-22T02:00:00Z"},
		},
	}
	res, err := svc.SimulatePolicy(context.Background(), req)
	if err != nil || !res.Valid || res.NewlySilencedCount != 1 || res.Samples[0].Alertname != "Start" {
		t.Fatalf("wrong maintenance interval: %+v, %v", res, err)
	}
	req.SyntheticAlerts[1].EndsAt = "2026-11-22T00:59:59Z"
	if res, err = svc.SimulatePolicy(context.Background(), req); err != nil || res.Valid || len(res.Issues) == 0 {
		t.Fatalf("invalid alert interval accepted: %+v, %v", res, err)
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
				Severity:  "P1",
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
	if res.NewlySilencedCount != 1 || res.P1AffectedCount != 1 || res.RiskLevel != "high" ||
		res.IntervalScope == nil || res.IntervalScope.Mode != "global_assumption" ||
		res.IntervalScope.ReferencedPolicies == nil || len(res.IntervalScope.ReferencedPolicies) != 0 ||
		res.Samples[0].BeforeAction != "notify:*" || res.Samples[0].AfterAction != "muted:nightly-window" {
		t.Fatalf("expected a hypothetical global mute only inside the window: %+v", res)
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
	svc.deps.Notifications = &testPolicyChannels{view: notify.PolicyChannels{EnabledCount: 2,
		Items: []notify.ChannelRef{{Name: "feishu-dev", Enabled: true}, {Name: "pagerduty-p1", Enabled: true}}}}
	svc.deps.History = &testPolicyHistory{rows: []incidents.PolicyAlert{
		{Alertname: "HighMem", Severity: "P3", Service: "orders", Labels: map[string]string{"env": "staging", "severity": "warning"}, FiredAt: time.Now()},
	}}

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
			name:      "conflicting_field_alias",
			candidate: `{"duration":"2h","matchers":[{"name":"service","label":"env","value":"checkout"}]}`,
			wantSub:   "name",
		},
		{
			name:      "conflicting_operator",
			candidate: `{"duration":"2h","matchers":[{"label":"service","op":"=","is_equal":false,"value":"checkout"}]}`,
			wantSub:   "is_equal",
		},
		{
			name:      "conflicting_window",
			candidate: `{"duration":"2h","starts_at":"2026-11-22T01:00:00Z","ends_at":"2026-11-22T02:00:00Z","matchers":[{"name":"service","value":"checkout"}]}`,
			wantSub:   "duration",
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
	svc.deps.History = &testPolicyHistory{rows: []incidents.PolicyAlert{
		{Alertname: "CheckoutWarn", Severity: "P3", Service: "checkout", Labels: map[string]string{"service": "checkout", "severity": "warning"}, FiredAt: time.Now()},
	}}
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

func TestSimulatePolicyIntervalReferences(t *testing.T) {
	original, _, issues := compileCandidateInterval(json.RawMessage(`{"name":"quiet","times":[{"times":[{"start_time":"05:00","end_time":"06:00"}]}]}`), &alertpolicy.Intervals{})
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	channels := []string{"ops"}
	policies, err := alertpolicy.Build([]alertpolicy.PolicyEntry{
		{Name: "default", Channels: &channels},
		{Name: "db", Parent: "default", Matchers: []alertpolicy.Matcher{{Label: "service", Op: "=", Value: "db"}}, MuteTimeIntervals: []string{"quiet"}},
		{Name: "cache", Parent: "default", Matchers: []alertpolicy.Matcher{{Label: "service", Op: "=", Value: "cache"}}, ActiveTimeIntervals: []string{"quiet"}},
	}, original.Entries)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(Deps{History: &testPolicyHistory{}, Notifications: &testPolicyChannels{view: notify.PolicyChannels{
		Items: []notify.ChannelRef{{Name: "ops"}, {Name: "other", Enabled: true}}, EnabledCount: 1,
	}}}, nil)
	req := SimulatePolicyRequest{Kind: "interval", Candidate: json.RawMessage(`{"name":"quiet","times":[{"times":[{"start_time":"02:00","end_time":"04:00"}]}]}`)}
	for _, name := range []string{"db", "cache", "api"} {
		req.SyntheticAlerts = append(req.SyntheticAlerts, SyntheticAlert{Service: name, FiredAt: "2026-11-22T02:30:00Z"})
	}
	res, err := svc.simulatePolicy(t.Context(), req, policySnapshot{policies: policies, intervals: original})
	if err != nil || !res.Valid || res.IntervalScope == nil || res.IntervalScope.Mode != "referenced" ||
		!slices.Equal(res.IntervalScope.ReferencedPolicies, []string{"db", "cache"}) ||
		res.NewlySilencedCount != 1 || res.ReroutedCount != 1 || len(res.Samples) != 3 {
		t.Fatalf("unexpected referenced replay: %+v, %v", res, err)
	}
	for _, sample := range res.Samples {
		switch sample.Service {
		case "db":
			if sample.BeforeAction != "notify:ops" || sample.BeforeChannelStatus != "none" || sample.AfterAction != "muted:quiet" || sample.AfterChannelStatus != "" {
				t.Fatalf("mute reference or disabled channel lost: %+v", sample)
			}
		case "cache":
			if sample.BeforeAction != "muted:outside_active_interval" || sample.AfterAction != "notify:ops" || sample.AfterChannelStatus != "none" {
				t.Fatalf("active interval lost: %+v", sample)
			}
		case "api":
			if sample.Changed || sample.AfterAction != "notify:ops" || sample.AfterChannelStatus != "none" {
				t.Fatalf("unreferenced policy was changed: %+v", sample)
			}
		}
	}
	hits := policies.Route(map[string]string{"service": "db"})
	if muted, _ := original.Mutes(hits[0], res.Samples[0].FiredAt); muted || !slices.Equal(hits[0].Channels, channels) {
		t.Fatal("simulation changed the original policy or interval")
	}
}

func TestPolicyChannelScopeSharedByReplayAndDraft(t *testing.T) {
	multiple := notify.PolicyChannels{Items: []notify.ChannelRef{
		{Name: "chat", Enabled: true}, {Name: "retired"}, {Name: "pager", Enabled: true},
	}, EnabledCount: 2}
	for _, tc := range []struct {
		name                      string
		view                      notify.PolicyChannels
		readErr                   error
		selectors, status, target string
	}{
		{"empty", notify.PolicyChannels{}, nil, `["*"]`, "empty", "none"},
		{"disabled", notify.PolicyChannels{Items: []notify.ChannelRef{{Name: "retired"}}}, nil, `["*"]`, "disabled", "none"},
		{"error", multiple, errors.New("partial read"), `["*"]`, "unknown", "unknown"},
		{"enabled", multiple, nil, `["*"]`, "enabled", "enabled"},
		{"partial", multiple, nil, `["chat","retired"]`, "enabled", "partial"},
		{"unmatched", multiple, nil, `["absent"]`, "enabled", "none"},
		{"passthrough", multiple, nil, `[],"passthrough":"relay"`, "enabled", "unknown"},
		{"conclusion", notify.PolicyChannels{Items: multiple.Items, EnabledCount: 2, ConclusionsOnly: true}, nil, `["*"]`, "conclusions_only", "conclusions_only"},
		{"truncated", notify.PolicyChannels{Items: multiple.Items, EnabledCount: 3, Truncated: true}, nil, `["outside"]`, "enabled", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := `{"name":"default","channels":` + tc.selectors + `}`
			reader := &testPolicyChannels{view: tc.view, err: tc.readErr}
			model := &fakeLLMClient{replies: []string{`{"kind":"policy","explanation":"test intent","candidate":` + candidate + `}`}}
			svc := New(Deps{Models: &fakeModels{client: model}, Notifications: reader, History: &testPolicyHistory{
				rows: []incidents.PolicyAlert{{Alertname: "Warn", Severity: "warning", FiredAt: time.Now()}},
			}}, nil)
			manual, err := svc.SimulatePolicy(t.Context(), SimulatePolicyRequest{Kind: "policy", Candidate: json.RawMessage(candidate)})
			if err != nil {
				t.Fatal(err)
			}
			draft, err := svc.DraftPolicy(t.Context(), DraftPolicyRequest{Kind: "policy", Prompt: "route warnings"})
			if err != nil || draft.Simulation == nil || len(model.reqs) != 1 || reader.reads != 2 {
				t.Fatalf("draft failed or reread channels: %+v, %v, reads=%d", draft, err, reader.reads)
			}
			for _, res := range []*SimulatePolicyResponse{&manual, draft.Simulation} {
				scope := res.ChannelScope
				if !res.Valid || !res.Coverage.HistoryAvailable || !res.Coverage.Complete || scope == nil || scope.Status != tc.status ||
					scope.DeliveryVerified || scope.Truncated != tc.view.Truncated || len(res.Samples) != 1 || res.Samples[0].AfterChannelStatus != tc.target ||
					(tc.readErr != nil && scope.EnabledCount != nil) || (tc.readErr == nil && (scope.EnabledCount == nil || *scope.EnabledCount != tc.view.EnabledCount)) {
					t.Fatalf("inconsistent channel scope: %+v, samples=%+v", scope, res.Samples)
				}
				if (res.RiskLevel == "low") != (tc.name == "enabled") || (draft.Explanation != "") != (tc.name == "enabled") {
					t.Fatalf("unexpected risk or pre-replay assurance: %s, %q", res.RiskLevel, draft.Explanation)
				}
			}
			prompt := model.reqs[0].Messages[0].Text
			if !strings.Contains(prompt, "channel scope: "+tc.status+".") || strings.Contains(prompt, "retired") ||
				strings.Contains(prompt, "all enabled channels") || strings.Contains(prompt, "partial read") ||
				strings.Contains(prompt, "pager") != (tc.readErr == nil && tc.view.EnabledCount > 0) {
				t.Fatalf("inconsistent draft environment: %q", prompt)
			}
		})
	}
}

func TestPolicyHistoryFailureDiscardsPartialEvidence(t *testing.T) {
	at := time.Date(2026, 11, 22, 2, 0, 0, 0, time.UTC)
	history := &testPolicyHistory{rows: []incidents.PolicyAlert{{Alertname: "Maintenance", FiredAt: at}}, err: errors.New("interrupted stream")}
	const candidate = `{"name":"maint","source":[{"label":"alertname","op":"=","value":"Maintenance"}],"target":[{"label":"alertname","op":"=","value":"Down"}]}`
	model := &fakeLLMClient{replies: []string{`{"kind":"inhibit","explanation":"safe","candidate":` + candidate + `}`}}
	svc := New(Deps{History: history, Models: &fakeModels{client: model}}, nil)
	req := SimulatePolicyRequest{Kind: "inhibit", Candidate: json.RawMessage(candidate),
		SyntheticAlerts: []SyntheticAlert{{Alertname: "Down", FiredAt: at.Format(time.RFC3339)}}}
	res, err := svc.SimulatePolicy(t.Context(), req)
	if err != nil || !res.Valid || res.Coverage.HistoryAvailable || res.Coverage.Complete ||
		res.RealAlertCount != 0 || res.TotalReplayed != 1 || res.UnknownCount != 1 || res.NewlyInhibitedCount != 0 ||
		res.Samples[0].AfterAction != "unknown" || res.Samples[0].Changed {
		t.Fatalf("partial history yielded a definite result: %+v, %v", res, err)
	}
	draft, err := svc.DraftPolicy(t.Context(), DraftPolicyRequest{Kind: "inhibit", Prompt: "maintenance test"})
	if err != nil || draft.Simulation == nil || draft.Simulation.Coverage.HistoryAvailable || draft.Simulation.TotalReplayed != 0 ||
		draft.Explanation != "" || !strings.Contains(model.reqs[0].Messages[0].Text, "Historical alerts unavailable") ||
		strings.Contains(model.reqs[0].Messages[0].Text, "Maintenance") {
		t.Fatalf("partial history reached the model: %+v, %v", draft, err)
	}
	raw, _ := json.Marshal(req)
	out, err := svc.simulateAlertPolicyTool().Run(t.Context(), auth.User{}, raw)
	if err != nil || !strings.Contains(out.Summary, "历史影响未知") || strings.Contains(out.Summary, "0/0") {
		t.Fatalf("missing history was reported as empty: %q, %v", out.Summary, err)
	}
	history.rows, history.err = nil, nil
	res, err = svc.SimulatePolicy(t.Context(), req)
	if err != nil || !res.Coverage.HistoryAvailable || res.Coverage.Complete || res.UnknownCount != 0 || res.Samples[0].AfterAction != "notify:*" {
		t.Fatalf("a successful empty read was treated as a failure: %+v, %v", res, err)
	}
}
