package postmortem

import (
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
)

func TestAutoPhase(t *testing.T) {
	for _, c := range []struct {
		name string
		in   incidents.TimelineEntry
		want string
	}{
		{"opening alert", incidents.TimelineEntry{Kind: "alert", Code: incidents.TimelineAlertCreated}, PhaseDetect},
		{"opened by a module", incidents.TimelineEntry{Kind: "system", Code: incidents.TimelineCreated}, PhaseDetect},
		{"reopened", incidents.TimelineEntry{Kind: "system", Code: incidents.TimelineReopened}, PhaseDetect},
		{"later firing is context", incidents.TimelineEntry{Kind: "alert", Code: incidents.TimelineAlertFired}, ""},
		{"acknowledged", incidents.TimelineEntry{Kind: "human", Code: incidents.TimelineAcknowledged}, PhaseDiagnose},
		{"taken over", incidents.TimelineEntry{Kind: "human", Code: incidents.TimelineTakenOver}, PhaseDiagnose},
		{"all alerts recovered", incidents.TimelineEntry{Kind: "system", Code: incidents.TimelineAutoResolved}, PhaseRecover},
		{"episode reconciled", incidents.TimelineEntry{Kind: "system", Code: incidents.TimelineAutoReconciled}, PhaseRecover},
		{"marked resolved", incidents.TimelineEntry{Kind: "human", Code: incidents.TimelineMarkedResolved}, PhaseRecover},
		{"one alert recovered is context", incidents.TimelineEntry{Kind: "alert", Code: incidents.TimelineAlertRecovered}, ""},
		{"closed is context", incidents.TimelineEntry{Kind: "human", Code: incidents.TimelineClosed}, ""},
		{"a note is context", incidents.TimelineEntry{Kind: "human", Text: "看了一下数据库"}, ""},
		{"another module's code is context", incidents.TimelineEntry{Kind: "system", Code: "restart_recorded"}, ""},
		{"text never decides", incidents.TimelineEntry{Kind: "human", Text: "已恢复"}, ""},
	} {
		if got := autoPhase(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestCheckReportFields(t *testing.T) {
	at := time.Date(2026, 11, 26, 21, 48, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		in      Editable
		wantErr string // a substring of the refusal text; "" for valid
	}{
		{"old client without new fields", Editable{
			Timeline:    []TimelineItem{{At: at, Text: "告警触发"}},
			ActionItems: []ActionItem{{Text: "加连接池监控", Status: "open"}},
		}, ""},
		{"every phase and type", Editable{
			Timeline: []TimelineItem{
				{At: at, Text: "延迟开始升高", Phase: PhaseOnset}, {At: at, Text: "告警", Phase: PhaseDetect, Source: "alert"},
				{At: at, Text: "认领", Phase: PhaseDiagnose, Source: "human"}, {At: at, Text: "清理配置", Phase: PhaseMitigate},
				{At: at, Text: "恢复", Phase: PhaseRecover, Source: "system"}, {At: at, Text: "复盘", Phase: PhaseReview},
			},
			ActionItems: []ActionItem{
				{Text: "a", Status: "open", Type: ActionPrevent, Due: "2026-12-10"},
				{Text: "b", Status: "done", Type: ActionMitigate},
				{Text: "c", Status: "open", Type: ActionDetect, Due: "2025-01-31"},
				{Text: "d", Status: "open", Type: ActionProcess},
			},
		}, ""},
		{"unknown phase", Editable{Timeline: []TimelineItem{{At: at, Text: "x", Phase: "mitigation"}}}, "时间线阶段"},
		{"phase on an omitted row", Editable{Timeline: []TimelineItem{{At: at, Omitted: 3, Phase: PhaseDetect}}}, "时间线阶段"},
		{"unknown source", Editable{Timeline: []TimelineItem{{At: at, Text: "x", Source: "model"}}}, "时间线来源"},
		{"unknown type", Editable{ActionItems: []ActionItem{{Text: "x", Status: "open", Type: "fix"}}}, "改进措施类型"},
		{"due with a time", Editable{ActionItems: []ActionItem{{Text: "x", Status: "open", Due: "2026-12-10T00:00:00Z"}}}, "改进措施期限"},
		{"impossible date", Editable{ActionItems: []ActionItem{{Text: "x", Status: "open", Due: "2026-02-30"}}}, "改进措施期限"},
		{"slashes", Editable{ActionItems: []ActionItem{{Text: "x", Status: "open", Due: "2026/12/10"}}}, "改进措施期限"},
	} {
		e := c.in
		err := checkReportFields(&e)
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: %v, want a refusal about %q", c.name, err, c.wantErr)
		}
		// check runs checkReportFields first, so the same refusal comes back from it.
		e = c.in
		if err := check(&e); c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: check: %v", c.name, err)
		}
	}
}

func TestDurations(t *testing.T) {
	at := func(hhmm string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", "2026-11-26 "+hhmm)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	ptr := func(v time.Time) *time.Time { return &v }
	sec := func(n int64) *int64 { return &n }
	started := at("21:54")
	for _, c := range []struct {
		name     string
		timeline []TimelineItem
		resolved *time.Time
		want     Durations
	}{
		{"no onset, resolved: only recovery and an alert-based duration", nil, ptr(at("21:56")), Durations{
			DetectedAt: started, RecoveredAt: ptr(at("21:56")),
			DurationSeconds: sec(120), DurationFrom: "detected", RecoverSeconds: sec(120),
		}},
		{"person-marked onset", []TimelineItem{{At: at("21:48"), Text: "P99 开始升高", Phase: PhaseOnset}}, ptr(at("21:56")), Durations{
			OnsetAt: ptr(at("21:48")), DetectedAt: started, RecoveredAt: ptr(at("21:56")),
			DurationSeconds: sec(480), DurationFrom: "onset", DetectSeconds: sec(360), RecoverSeconds: sec(120),
		}},
		{"earliest onset wins", []TimelineItem{
			{At: at("21:50"), Text: "b", Phase: PhaseOnset}, {At: at("21:48"), Text: "a", Phase: PhaseOnset},
		}, ptr(at("21:56")), Durations{
			OnsetAt: ptr(at("21:48")), DetectedAt: started, RecoveredAt: ptr(at("21:56")),
			DurationSeconds: sec(480), DurationFrom: "onset", DetectSeconds: sec(360), RecoverSeconds: sec(120),
		}},
		{"onset after detection is ignored", []TimelineItem{{At: at("21:55"), Text: "x", Phase: PhaseOnset}}, ptr(at("21:56")), Durations{
			DetectedAt: started, RecoveredAt: ptr(at("21:56")),
			DurationSeconds: sec(120), DurationFrom: "detected", RecoverSeconds: sec(120),
		}},
		{"omitted rows never count", []TimelineItem{{At: at("21:40"), Omitted: 4, Phase: PhaseOnset}}, ptr(at("21:56")), Durations{
			DetectedAt: started, RecoveredAt: ptr(at("21:56")),
			DurationSeconds: sec(120), DurationFrom: "detected", RecoverSeconds: sec(120),
		}},
		{"never resolved: no duration, no recovery", []TimelineItem{{At: at("21:48"), Text: "x", Phase: PhaseOnset}}, nil, Durations{
			OnsetAt: ptr(at("21:48")), DetectedAt: started, DetectSeconds: sec(360),
		}},
		{"a recover-phase line is not a recovery time", []TimelineItem{{At: at("22:00"), Text: "恢复", Phase: PhaseRecover}}, nil, Durations{
			DetectedAt: started,
		}},
		{"sub-second differences round down", nil, ptr(started.Add(1500 * time.Millisecond)), Durations{
			DetectedAt: started, RecoveredAt: ptr(started.Add(1500 * time.Millisecond)),
			DurationSeconds: sec(1), DurationFrom: "detected", RecoverSeconds: sec(1),
		}},
	} {
		got := durations(c.timeline, started, c.resolved, time.Time{})
		if !equalDurations(got, c.want) {
			t.Errorf("%s:\n got %s\nwant %s", c.name, showDurations(got), showDurations(c.want))
		}
	}
}

func equalDurations(a, b Durations) bool {
	sameTime := func(x, y *time.Time) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	sameInt := func(x, y *int64) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	return sameTime(a.OnsetAt, b.OnsetAt) && a.DetectedAt.Equal(b.DetectedAt) && sameTime(a.RecoveredAt, b.RecoveredAt) &&
		sameInt(a.DurationSeconds, b.DurationSeconds) && a.DurationFrom == b.DurationFrom &&
		sameInt(a.DetectSeconds, b.DetectSeconds) && sameInt(a.RecoverSeconds, b.RecoverSeconds)
}

func showDurations(d Durations) string {
	n := func(v *int64) string {
		if v == nil {
			return "nil"
		}
		return time.Duration(*v * int64(time.Second)).String()
	}
	at := func(v *time.Time) string {
		if v == nil {
			return "nil"
		}
		return v.Format("15:04:05")
	}
	return "onset=" + at(d.OnsetAt) + " detected=" + d.DetectedAt.Format("15:04:05") + " recovered=" + at(d.RecoveredAt) +
		" duration=" + n(d.DurationSeconds) + "(" + d.DurationFrom + ") detect=" + n(d.DetectSeconds) + " recover=" + n(d.RecoverSeconds)
}
