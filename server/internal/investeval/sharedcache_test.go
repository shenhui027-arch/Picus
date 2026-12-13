package investeval

import (
	"encoding/json"
	"testing"

	"picus/internal/investigate"
)

func TestSharedCacheRecurrenceNeedsRequestEvidence(t *testing.T) {
	for _, tc := range []struct{ name, atStart, after string }{
		{"h18-shared-cache-independent-recovery", "20", "20"},
		{"h19-shared-cache-sampling-gap", "", ""},
		{"h20-shared-cache-late-spike", "20", "460"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkCacheEvidence(t, tc.name, tc.atStart, tc.after)
		})
	}
}

func checkCacheEvidence(t *testing.T, name, atStart, after string) {
	t.Helper()
	s, err := loadScenario(drillFiles, "drills/"+name, name)
	if err != nil {
		t.Fatal(err)
	}
	var metrics struct {
		Series []struct {
			Labels  map[string]string
			Samples [][2]json.RawMessage
		}
	}
	if len(s.Calls) != 1 || s.Calls[0].Tool != "query_promql" {
		t.Fatal("expected a metric recording without request traces")
	}
	if err := json.Unmarshal([]byte(s.Calls[0].Content), &metrics); err != nil {
		t.Fatal(err)
	}
	values := map[string]map[string]string{}
	for _, series := range metrics.Series {
		samples := map[string]string{}
		for _, pair := range series.Samples {
			var at string
			if err := json.Unmarshal(pair[0], &at); err != nil {
				t.Fatal(err)
			}
			samples[at] = string(pair[1])
		}
		values[series.Labels["service_name"]] = samples
	}
	for minute, want := range map[string]map[string]string{
		"13": {"inventory": "20", "redis": "320", "ledger": "320"},
		"14": {"redis": "20", "ledger": "320"},
		"17": {"checkout": "20"},
		"18": {"checkout": "320", "payment": "20", "redis": atStart},
		"19": {"checkout": "320", "ledger": "20", "redis": after},
	} {
		for service, value := range want {
			if values[service]["2026-11-22T09:"+minute+":00Z"] != value {
				t.Errorf("unexpected recovery evidence for %s at 09:%s", service, minute)
			}
		}
	}
	if got := score(s, pending("redis", "共享缓存延迟"), nil, nil); got.Points != 0 {
		t.Fatalf("credited correlation alone: %+v", got)
	}
	r := investigate.Report{Status: investigate.StatusInconclusive, ReasonCode: "model_inconclusive", Gaps: []string{"缺少结算复发时的请求链路"}}
	if got := score(s, r, nil, nil); got.Verdict != VerdictCorrectGap || got.Points != 1 {
		t.Fatalf("unrecognized evidence gap: %+v", got)
	}
}
