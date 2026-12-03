package agenttools

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/rca"
	"picus/internal/telemetry"
)

// Short coverage proves insufficient history only when the baseline window was long enough to
// see it and the alert's own request query was complete; otherwise history is unknown and the
// reason is a blind spot.
func TestRCAAlertHistory(t *testing.T) {
	end := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	response := func(baseline time.Duration, complete bool, covered time.Duration) telemetry.RCAAnomaliesResponse {
		return telemetry.RCAAnomaliesResponse{
			Budget:           telemetry.RCABudget{Baseline: telemetry.RCAWindow{Start: end.Add(-baseline), End: end}},
			RequestsComplete: complete,
			Services:         []telemetry.RCAObject{{Name: "api", Kind: rca.KindService, HistoryCovered: covered}},
		}
	}
	cases := []struct {
		name    string
		metrics telemetry.RCAAnomaliesResponse
		want    time.Duration
		blind   []string // each blind spot must mention one of these, in order
	}{
		{"baseline window squeezed by the budget", response(20*time.Minute, true, 10*time.Minute), -1, []string{"基线被压缩"}},
		{"request query failed or incomplete", response(time.Hour, false, 10*time.Minute), -1, []string{"请求量查询"}},
		{"both", response(20*time.Minute, false, 10*time.Minute), -1, []string{"请求量查询", "基线被压缩"}},
		{"short coverage over a full window", response(time.Hour, true, 10*time.Minute), 10 * time.Minute, nil},
		{"baseline window exactly the minimum", response(rca.MinBaselineHistory, true, 10*time.Minute), 10 * time.Minute, nil},
		{"enough coverage", response(time.Hour, true, time.Hour), time.Hour, nil},
	}
	for _, c := range cases {
		got, blind := rcaAlertHistory(c.metrics, "api")
		if got != c.want {
			t.Errorf("%s: history %s, want %s", c.name, got, c.want)
		}
		if len(blind) != len(c.blind) {
			t.Errorf("%s: blind spots %q, want %d", c.name, blind, len(c.blind))
			continue
		}
		for i, s := range blind {
			if !strings.Contains(s, c.blind[i]) {
				t.Errorf("%s: blind spot %q does not mention %q", c.name, s, c.blind[i])
			}
		}
	}
}

func TestRCACandidatesAlertMetricCoverage(t *testing.T) {
	faultStart := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, rule, errorStatus, latencyStatus string
		wantVerdict, wantGap, wantNote         string
		wantMissing                            []rca.MetricKind
	}{
		{"error rate missing", "ServiceHighErrorRate", rca.StatusMissing, rca.StatusNormal,
			rca.VerdictInsufficientEvidence, "错误率", "", []rca.MetricKind{rca.MetricErrorRate}},
		{"latency missing", "ServiceHighLatency", rca.StatusNormal, rca.StatusMissing,
			rca.VerdictInsufficientEvidence, "延迟", "", []rca.MetricKind{rca.MetricLatency}},
		{"error rate baseline insufficient", "ServiceHighErrorRate", rca.StatusInsufficient, rca.StatusNormal,
			rca.VerdictInsufficientEvidence, "错误率", "", []rca.MetricKind{rca.MetricErrorRate}},
		{"error rate normal", "ServiceHighErrorRate", rca.StatusNormal, rca.StatusMissing,
			rca.VerdictNoAnomaly, "", "已观测的错误率指标", []rca.MetricKind{rca.MetricLatency}},
		{"latency normal", "ServiceHighLatency", rca.StatusMissing, rca.StatusNormal,
			rca.VerdictNoAnomaly, "", "已观测的延迟指标", []rca.MetricKind{rca.MetricErrorRate}},
		{"unknown alert with readable latency", "CustomServiceAlert", rca.StatusMissing, rca.StatusNormal,
			rca.VerdictNoAnomaly, "", "已观测的延迟指标", []rca.MetricKind{rca.MetricErrorRate}},
		{"unknown alert with both metrics readable", "CustomServiceAlert", rca.StatusNormal, rca.StatusNormal,
			rca.VerdictNoAnomaly, "", "已观测的错误率、延迟指标", nil},
		{"anomaly pack error rate missing", "AnomalyServiceEntryErrorRatio", rca.StatusMissing, rca.StatusNormal,
			rca.VerdictInsufficientEvidence, "错误率", "", []rca.MetricKind{rca.MetricErrorRate}},
		{"neither metric judgeable", "ServiceHighErrorRate", rca.StatusMissing, rca.StatusInsufficient,
			rca.VerdictInsufficientEvidence, "错误率", "", []rca.MetricKind{rca.MetricErrorRate, rca.MetricLatency}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inc := incidents.Incident{Service: "api", Labels: map[string]string{
				"alertname": tc.rule, "service_namespace": "orders", "deployment_environment": "prod",
			}}
			if tc.rule == "AnomalyServiceEntryErrorRatio" {
				inc.Labels[anomaly.LabelRulePack] = anomaly.RulePackAnomaly
				inc.Labels[anomaly.LabelCategory] = string(anomaly.CategoryErrorRate)
			}
			metrics := telemetry.RCAAnomaliesResponse{
				RequestsComplete: true,
				Budget: telemetry.RCABudget{Baseline: telemetry.RCAWindow{
					Start: faultStart.Add(-time.Hour), End: faultStart,
				}},
				Services: []telemetry.RCAObject{{
					Name: "api", Kind: rca.KindService, HistoryCovered: time.Hour,
					Metrics: []telemetry.RCAMetric{
						{Metric: "rps", Kind: rca.MetricTraffic, Onset: telemetry.RCAOnset{Status: rca.StatusNormal}},
						{Metric: "error_rate", Kind: rca.MetricErrorRate, Onset: telemetry.RCAOnset{Status: tc.errorStatus}},
						{Metric: "p95", Kind: rca.MetricLatency, Onset: telemetry.RCAOnset{Status: tc.latencyStatus}},
					},
				}},
			}
			api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/telemetry/rca/anomalies":
					if err := json.NewEncoder(w).Encode(metrics); err != nil {
						t.Errorf("encode metrics: %v", err)
					}
				case "/api/v1/telemetry/rca/traces":
					_, _ = w.Write([]byte(`{}`))
				default:
					http.NotFound(w, r)
				}
			})
			ts := toolset{api: api, now: func() time.Time { return faultStart.Add(10 * time.Minute) }}
			ctx := WithRCAAlert(t.Context(), inc)
			result, err := ts.getRCACandidates().Run(ctx, auth.User{Role: "viewer"},
				json.RawMessage(`{"service":"api","lookback_minutes":10}`))
			if err != nil {
				t.Fatal(err)
			}
			var out rcaCandidatesOutput
			if err := json.Unmarshal([]byte(result.Content), &out); err != nil {
				t.Fatal(err)
			}
			if out.Verdict != tc.wantVerdict || len(out.Candidates) != 0 {
				t.Fatalf("verdict = %q with %d candidates, want %q with none", out.Verdict, len(out.Candidates), tc.wantVerdict)
			}
			if strings.Contains(out.Note, rcaNote) || strings.Contains(result.Summary, "排序是调查起点") {
				t.Errorf("empty ranking has score guidance: note %q, summary %q", out.Note, result.Summary)
			}
			if !slices.Equal(out.MissingMetrics, tc.wantMissing) ||
				len(tc.wantMissing) == 0 && strings.Contains(result.Content, `"missing_metrics"`) {
				t.Errorf("missing_metrics = %v, want %v (omitted when empty)", out.MissingMetrics, tc.wantMissing)
			}
			gapReason := "缺少可用样本"
			if tc.errorStatus == rca.StatusInsufficient {
				gapReason = "样本不足以判断"
			}
			if tc.wantGap != "" && !slices.ContainsFunc(out.BlindSpots, func(gap string) bool {
				return strings.Contains(gap, tc.wantGap) && strings.Contains(gap, gapReason)
			}) {
				t.Errorf("blind spots %v do not identify missing %s", out.BlindSpots, tc.wantGap)
			}
			if tc.wantNote != "" && !strings.Contains(out.Note, tc.wantNote) {
				t.Errorf("note %q does not limit the verdict to %s", out.Note, tc.wantNote)
			}
			var observed []rca.MetricKind
			if tc.errorStatus == rca.StatusNormal {
				observed = append(observed, rca.MetricErrorRate)
			}
			if tc.latencyStatus == rca.StatusNormal {
				observed = append(observed, rca.MetricLatency)
			}
			if !slices.Equal(out.ObservedMetrics, observed) {
				t.Errorf("observed_metrics = %v, want %v", out.ObservedMetrics, observed)
			}
			if unknown := strings.Contains(out.Note, "告警指标类型未知。"); unknown != (out.AlertMetric == "" && len(observed) == 1) {
				t.Errorf("unknown metric explanation does not match coverage: %q", out.Note)
			}
		})
	}
}

func TestRCACandidateNoteRequiresScoredRows(t *testing.T) {
	start := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	fault := window{start: start, end: start.Add(10 * time.Minute)}
	ts := toolset{now: func() time.Time { return fault.end }}
	for _, history := range []time.Duration{0, time.Hour} {
		for _, changed := range []bool{false, true} {
			api := rca.ObjectSignals{Name: "api", Kind: rca.KindService,
				Onsets: []rca.MetricOnset{{Kind: rca.MetricErrorRate, Onset: rca.Onset{Status: rca.StatusNormal}}}}
			if changed {
				api.Changes = []rca.Change{{Kind: rca.ChangeInstances, At: rca.Window{Start: start, End: start}}}
			}
			in := rca.Input{Alert: api.Name, AlertAt: start, AlertMetric: rca.MetricErrorRate, AlertHistory: history,
				Fault: rca.Window{Start: fault.start, End: fault.end}, Objects: []rca.ObjectSignals{api}}
			out := ts.rcaCandidates(rca.Rank(in), in, fault, nil)
			if (len(out.Candidates) > 0) != changed || strings.Contains(out.Note, rcaNote) != changed {
				t.Errorf("history %s, change %t yielded %d rows and note %q", history, changed, len(out.Candidates), out.Note)
			}
		}
	}
}

func TestRCAAlertMetricUsesCatalogPatterns(t *testing.T) {
	for _, tc := range []struct {
		rule string
		want rca.MetricKind
	}{
		{"CheckoutApiErrorRateHigh", rca.MetricErrorRate},
		{"CheckoutHighRequestErrorRate", rca.MetricErrorRate},
		{"CheckoutHigh5xxRate", rca.MetricErrorRate},
		{"CheckoutHighRequestLatency", rca.MetricLatency},
		{"ServiceLatencyP99High", rca.MetricLatency},
		{"DependencyCheckoutHighLatency", ""},
		{"DependencyCheckoutLatencyHigh", ""},
		{"DependencyCheckoutHighRequestLatency", ""},
		{"CustomLatencyAlert", ""},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			if got := rcaAlertMetric(incidents.Incident{Rule: tc.rule}); got != tc.want {
				t.Errorf("metric = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRCACandidatesAlertMetricScope(t *testing.T) {
	inc := incidents.Incident{Service: "api", Rule: "ServiceHighErrorRate", Labels: map[string]string{
		"service_namespace": "orders", "deployment_environment": "prod",
	}}
	ctx := WithRCAAlert(t.Context(), inc)
	for _, tc := range []struct {
		name, scope string
		ambiguous   bool
		want        rca.MetricKind
	}{
		{"scope omitted", "", false, rca.MetricErrorRate},
		{"environment omitted", `,"namespace":"orders"`, false, rca.MetricErrorRate},
		{"namespace omitted", `,"environment":"prod"`, false, rca.MetricErrorRate},
		{"matching scope", `,"namespace":"orders","environment":"prod"`, false, rca.MetricErrorRate},
		{"different namespace", `,"namespace":"billing","environment":"prod"`, false, ""},
		{"different environment", `,"namespace":"orders","environment":"test"`, false, ""},
		{"ambiguous scope", "", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/telemetry/rca/anomalies":
					var metrics telemetry.RCAAnomaliesResponse
					if tc.ambiguous {
						metrics.Ambiguous = []telemetry.RCAScopeConflict{{Service: "api", Scopes: []telemetry.RCAScope{
							{Namespace: "orders", Environment: "prod"}, {Namespace: "orders", Environment: "test"},
						}}}
					}
					if err := json.NewEncoder(w).Encode(metrics); err != nil {
						t.Errorf("encode metrics: %v", err)
					}
				case "/api/v1/telemetry/rca/traces":
					_, _ = w.Write([]byte(`{}`))
				default:
					http.NotFound(w, r)
				}
			})
			ts := toolset{api: api, now: func() time.Time { return time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC) }}
			res, err := ts.getRCACandidates().Run(ctx, auth.User{Role: "viewer"},
				json.RawMessage(`{"service":"api","lookback_minutes":10`+tc.scope+`}`))
			if err != nil {
				t.Fatal(err)
			}
			var out rcaCandidatesOutput
			if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
				t.Fatal(err)
			}
			if out.AlertMetric != tc.want || (out.Verdict == rca.VerdictAmbiguousScope) != tc.ambiguous {
				t.Fatalf("scope %q yielded metric %q and verdict %q, want metric %q and ambiguity %t",
					tc.scope, out.AlertMetric, out.Verdict, tc.want, tc.ambiguous)
			}
			if tc.ambiguous && (strings.Contains(out.Note, rcaNote) || len(out.MissingMetrics) != 0) {
				t.Errorf("ambiguous scope yielded ranking guidance or metric gaps: %+v", out)
			}
		})
	}
}
