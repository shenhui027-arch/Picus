package agenttools

import (
	"strings"
	"testing"
	"time"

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
