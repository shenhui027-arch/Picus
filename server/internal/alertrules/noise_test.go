package alertrules

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"

	"picus/internal/anomaly"
)

func TestNoiseCoverageRequiresRepeatedFiringsAndCountsBeforeLimit(t *testing.T) {
	first, last := time.Now().Add(-20*24*time.Hour), time.Now().Add(-time.Hour)
	sample := func(recent, total int) noiseSample {
		return noiseSample{AnomalyNoise: AnomalyNoise{Firings7d: recent, Firings30d: total}, first: &first, last: &last}
	}
	for _, tc := range []struct {
		status                               string
		history                              map[string]noiseSample
		gaps                                 []string
		firings, observed, assessed, matched int
	}{
		{"no_data", nil, nil, 0, 0, 0, 0},
		{"not_configured", nil, []string{"rules_unconfigured"}, 0, 0, 0, 0},
		{"insufficient", map[string]noiseSample{"one": sample(2, 2), "two": sample(1, 1)}, nil, 3, 2, 0, 0},
		{"quiet", map[string]noiseSample{"one": sample(0, 3)}, nil, 3, 1, 1, 0},
		{"noisy", map[string]noiseSample{"one": sample(3, 3), "two": sample(6, 8)}, nil, 11, 2, 2, 2},
		{"partial", map[string]noiseSample{"one": sample(0, 3)}, []string{"shadow"}, 3, 1, 1, 0},
		{"partial", map[string]noiseSample{"one": sample(3, 3)}, []string{"rules"}, 3, 1, 1, 1},
	} {
		t.Run(tc.status, func(t *testing.T) {
			res := NoiseDiagnoseResponse{Coverage: NoiseCoverage{MinimumFirings: minNoiseFirings, Gaps: tc.gaps}}
			res.rankNoise(tc.history, nil, nil, 1)
			c := res.Coverage
			if c.Status != tc.status || c.Firings != tc.firings || c.ObservedRules != tc.observed || c.AssessedRules != tc.assessed ||
				res.Total != tc.matched || len(res.Items) != min(1, tc.matched) || res.Summary != "" {
				t.Fatalf("unexpected diagnosis: %+v", res)
			}
			if tc.firings == 0 && (c.FirstFiring != nil || c.LastFiring != nil) ||
				tc.firings > 0 && (c.FirstFiring == nil || c.LastFiring == nil || !c.FirstFiring.Equal(first) || !c.LastFiring.Equal(last)) {
				t.Fatalf("wrong time coverage: %+v", c)
			}
		})
	}
}

func TestNoiseCandidatesPreserveRuleSettings(t *testing.T) {
	avg := 2.0
	stats := AnomalyNoise{Firings7d: 6, Firings30d: 6, AvgMinutes30d: &avg}
	cr := customRule{ruleSpec: ruleSpec{
		Name: "SlowQuery", Expr: "up == 0", Severity: "warning", For: "2m",
		Labels: map[string]string{"team": "ops"}, Summary: "summary", Description: "detail", Enabled: false,
	}}
	item, ok := diagnoseStandardRule(cr.Name, cr, true, v1.AlertingRule{}, false, stats)
	if !ok || len(item.Recommendations) == 0 || item.Recommendations[0].Action != "increase_for" {
		t.Fatalf("missing hold suggestion: %+v", item)
	}
	var patch alertRuleCatalogPayload
	if err := json.Unmarshal(item.Recommendations[0].CandidatePatch, &patch); err != nil || patch.For != "10m" ||
		patch.Enabled || patch.Labels["team"] != "ops" || patch.Summary != cr.Summary || patch.Description != cr.Description {
		t.Fatalf("lost custom settings: %+v, err=%v", patch, err)
	}
	cr.For = "30m"
	for _, custom := range []bool{true, false} {
		item, ok := diagnoseStandardRule(cr.Name, cr, custom, v1.AlertingRule{}, false, stats)
		if !ok || item.Recommendations == nil || len(item.Recommendations) != 0 {
			t.Fatalf("must not shorten a hold or recommend an absent rule: %+v", item)
		}
	}

	svc := newTestAlertService(t, "")
	disabled := false
	rule := anomaly.Rule{
		Name: "test_noise_latency", Title: "Latency", Category: anomaly.CategoryLatency, Form: anomaly.FormService,
		Source: &anomaly.Source{Kind: "spanmetrics"}, Enabled: &disabled, Weekly: &disabled,
		Signal: anomaly.Signal{Expr: "sum by (service) (request_latency_seconds)", By: []string{"service"}, Unit: "seconds"},
		Detect: &anomaly.Detect{For: model.Duration(5 * time.Minute), NewNormalAfter: model.Duration(24 * time.Minute)},
		Volume: &anomaly.Volume{Expr: "sum by (service) (request_rate)", Min: 8}, Summary: "keep summary",
	}
	for _, volume := range []*anomaly.Volume{rule.Volume, nil} {
		rule.Volume = volume
		resolved, err := anomaly.Active().ResolveRule(rule)
		if err != nil {
			t.Fatal(err)
		}
		item, ok := diagnoseAnomalyRule(resolved, stats)
		if !ok || len(item.Recommendations) != 2 {
			t.Fatalf("expected hold and threshold candidates only: %+v", item)
		}
		for _, rec := range item.Recommendations {
			bt := svc.Backtest(t.Context(), BacktestRequest{Kind: rec.BacktestKind, Rule: rec.CandidatePatch})
			if !bt.Valid || bt.GeneratedPromQL == "" || len(bt.RecordingRules) == 0 {
				t.Fatalf("disabled rule was not compiled for replay: %+v", bt)
			}
			var draft anomalyRuleDraft
			if err := json.Unmarshal(rec.CandidatePatch, &draft); err != nil {
				t.Fatal(err)
			}
			got, issues := buildAndValidateAnomalyDraft(draft)
			r := got.Rule
			if len(issues) != 0 || r.Mode != anomaly.ModeActive || r.Enabled == nil || *r.Enabled ||
				r.Weekly == nil || *r.Weekly || r.Source == nil || *r.Source != *rule.Source || r.Summary != rule.Summary ||
				(r.Volume == nil) != (volume == nil) || volume != nil && *r.Volume != *volume ||
				r.Detect == nil || r.Detect.NewNormalAfter != rule.Detect.NewNormalAfter ||
				rec.Action == "increase_for" && draft.For != "6m" {
				t.Fatalf("changed unrelated settings or invalid hold: %s, issues=%v", rec.CandidatePatch, issues)
			}
		}
	}
}

func TestNoiseDiagnoseMissingAndUnreadableHistory(t *testing.T) {
	svc := newTestAlertService(t, "")
	client := &fakeLLMClient{responses: []string{`{"summary":"unused"}`}}
	svc.UseModels(fakeModels{client: client})
	svc.pool = nil
	req := NoiseDiagnoseRequest{UseAI: true, ModelID: 1}
	res, err := svc.DiagnoseNoise(t.Context(), req)
	if err != nil || res.Coverage.Status != "not_configured" || len(res.Coverage.Gaps) == 0 || client.calls.Load() != 0 {
		t.Fatalf("missing history: %+v, err=%v", res, err)
	}
	if testPool == nil {
		return
	}
	svc.pool = testPool
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err = svc.DiagnoseNoise(ctx, req)
	if err != nil || res.Coverage.Status != "unavailable" || len(res.Coverage.Gaps) == 0 ||
		res.Summary != "" || res.LLMEnriched || client.calls.Load() != 0 {
		t.Fatalf("unreadable history: %+v, err=%v", res, err)
	}
}

func TestAnomalyNoiseCombinesModesAndCountsLatestFinishedReports(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	const activeKey, shadowKey, quietKey = "test_noise_active", "test_noise_shadow", "test_noise_quiet"
	activeName, shadowName := anomaly.AlertName(activeKey), anomaly.AlertName(shadowKey)
	var first, second, manualOnly, inconclusive int64
	for i, id := range []*int64{&first, &second, &manualOnly, &inconclusive} {
		if err := testPool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, rule)
			VALUES ($1 || $2::int::text, 'Noise test', 'P3', 'resolved', now() - interval '32 days', now(), $1) RETURNING id`, activeName, i).
			Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO incident_alert_generations (incident_id, fingerprint, starts_at, ends_at) VALUES
		($1, 'recent', now() - interval '1 day', now() - interval '1 day' + interval '4 minutes'),
		($1, 'open', now() - interval '9 days', NULL),
		($1, 'old-start', now() - interval '744 hours', now() - interval '696 hours')`, first); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, finished_at, no_fault) VALUES
		($1, 'auto', 'confirmed', now() - interval '4 days', 'older noise'),
		($1, 'auto', 'awaiting_review', now() - interval '2 days', 'noise'),
		($1, 'auto', 'investigating', NULL, ''),
		($2, 'auto', 'rejected', now() - interval '35 days', 'noise'),
		($2, 'auto', 'confirmed', now() - interval '1 day', ''),
		($3, 'auto', 'inconclusive', now() - interval '1 day', '')`, first, second, inconclusive); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, finished_at, manual_review) VALUES
		($1, 'auto', 'confirmed', now() - interval '1 day', '{"status":"inconclusive"}'),
		($2, 'auto', 'confirmed', now() - interval '1 day', '{"status":"failed"}')`, first, manualOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO anomaly_shadow_firings (fingerprint, starts_at, rule, ends_at) VALUES
		('switched', now() - interval '8 days', $1, now() - interval '8 days' + interval '10 minutes'),
		('shadow-ended', now() - interval '3 days', $2, now() - interval '3 days' + interval '6 minutes'),
		('shadow-open', now() - interval '20 days', $2, NULL)`, activeKey, shadowKey); err != nil {
		t.Fatal(err)
	}
	stats, err := anomalyNoise(ctx, testPool, map[string]string{activeKey: activeName, shadowKey: shadowName, quietKey: anomaly.AlertName(quietKey)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key         string
		want        AnomalyNoise
		meanMinutes float64
	}{
		{activeKey, AnomalyNoise{Firings7d: 1, Firings30d: 3, Investigated30d: 2, NoFault30d: 1, Confirmed30d: 1}, (4.0 + 10 + 2880) / 3},
		{shadowKey, AnomalyNoise{Firings7d: 1, Firings30d: 2}, 6},
	} {
		got := stats[tc.key]
		if got.AvgMinutes30d == nil || *got.AvgMinutes30d != tc.meanMinutes {
			t.Fatalf("%s: avg_minutes_30d = %v, want %v", tc.key, got.AvgMinutes30d, tc.meanMinutes)
		}
		got.AvgMinutes30d = nil
		if got != tc.want {
			t.Errorf("%s: stats = %+v, want %+v", tc.key, got, tc.want)
		}
	}
	if got, ok := stats[quietKey]; !ok || got != (AnomalyNoise{}) {
		t.Fatalf("quiet rule: %+v, present=%v", got, ok)
	}

	// Only the latest finding can push this rule over the recommendation threshold.
	// Rejecting it must not fall back to the older confirmed no-fault report.
	for _, tc := range []struct {
		status                           string
		investigated, noFault, confirmed int
	}{
		{"confirmed", 2, 1, 2},
		{"awaiting_review", 2, 1, 1},
		{"rejected", 1, 0, 1},
		{"awaiting_review", 2, 1, 1},
	} {
		if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET status = $2
			WHERE incident_id = $1 AND no_fault = 'noise'`, first, tc.status); err != nil {
			t.Fatal(err)
		}
		stats, err := anomalyNoise(ctx, testPool, map[string]string{activeKey: activeName})
		if err != nil {
			t.Fatal(err)
		}
		got := stats[activeKey]
		if got.Investigated30d != tc.investigated || got.NoFault30d != tc.noFault || got.Confirmed30d != tc.confirmed {
			t.Fatalf("%s: unexpected sample %+v", tc.status, got)
		}
		item, noisy := diagnoseAnomalyRule(anomaly.Resolved{Rule: anomaly.Rule{Name: activeKey}}, got)
		if noisy != (tc.noFault > 0) || noisy && (item.FalseAlarmRatio != 0.5 ||
			len(item.Recommendations) != 1 || item.Recommendations[0].Action != "shadow_mode") {
			t.Fatalf("%s: noisy=%v, diagnosis=%+v", tc.status, noisy, item)
		}
	}
}
