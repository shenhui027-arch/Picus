package postmortem

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/pages"
)

func pageFixture(status string) pageInput {
	at := func(hhmm string) time.Time {
		v, _ := time.Parse("2006-01-02 15:04", "2026-11-26 "+hhmm)
		return v
	}
	resolved, confirmedAt, finished := at("21:56"), at("23:10"), at("21:58")
	invStarted, invFinished := at("21:54"), at("21:57")
	p := Postmortem{
		ID: 7, IncidentID: 84, Status: status, Version: 3,
		Summary:   "订单服务延迟升高 8 分钟：到数据库的往返时延多出约 300 ms。",
		Services:  []string{"order", "gateway"},
		RootCause: "数据库所在节点的网络配置引入了固定延迟。",
		Lessons:   "做得好：告警及时。待改进：网络变更没有灰度。",
		Timeline: []TimelineItem{
			{At: at("21:48"), Text: "P99 开始升高", Phase: PhaseOnset},
			{At: at("21:54"), Text: "告警触发", Phase: PhaseDetect, Source: "alert"},
			{At: at("21:55"), Text: "已认领", Phase: PhaseDiagnose, Source: "human", Actor: "某位值班人"},
			{At: at("21:55"), Omitted: 12},
			{At: at("21:56"), Text: "全部告警恢复", Phase: PhaseRecover, Source: "system"},
		},
		ActionItems: []ActionItem{
			{Text: "网络变更走灰度", Owner: "平台组", Status: "open", Type: ActionPrevent, Due: "2026-12-10"},
			{Text: "加往返时延告警", Owner: "平台组", Status: "done", Type: ActionDetect},
			{Text: "旧条目", Owner: "", Status: "open"},
		},
	}
	if status == StatusConfirmed {
		p.ConfirmedByName, p.ConfirmedAt = "某位确认人", &confirmedAt
	}
	in := pageInput{
		Postmortem: p,
		Incident:   incidents.Incident{ID: 84, Title: "order 延迟升高", Severity: "P3", Service: "order", StartedAt: at("21:54"), ResolvedAt: &resolved},
		Report:     &investigate.Report{ID: 31, IncidentID: 84, Headline: "到数据库的往返时延多出约 300 ms", RootCause: "网络延迟", StartedAt: &invStarted, FinishedAt: &invFinished},
		Disposal: Disposal{
			Actions:      []DisposalAction{{ID: 5, Action: "net.clear_netem", Title: "net.clear_netem", DeviceName: "node-2", Status: "succeeded", RequestedByName: "某人", CreatedAt: at("21:55"), FinishedAt: &finished}},
			WorkflowRuns: []DisposalRun{{ID: 9, WorkflowName: "恢复检查", Status: "succeeded", TriggeredBy: "某人", CreatedAt: at("21:57")}},
		},
	}
	in.Timing = episodeDurations(p.Timeline, in.Incident, nil, -1, time.UTC)
	return in
}

func TestPageFacts(t *testing.T) {
	for _, c := range []struct {
		name   string
		status string
		check  func(t *testing.T, f pages.PostmortemPage)
	}{
		{"timings come from the incident and the person-marked onset", StatusDraft, func(t *testing.T, f pages.PostmortemPage) {
			if f.DurationSeconds == nil || *f.DurationSeconds != 480 || f.DurationFrom != "onset" ||
				f.DetectSeconds == nil || *f.DetectSeconds != 360 || f.RecoverSeconds == nil || *f.RecoverSeconds != 120 {
				t.Errorf("timings %+v", f)
			}
			if f.Period == nil || f.Period.Start != "2026-11-26T21:48:00Z" || f.Period.End != "2026-11-26T21:56:00Z" {
				t.Errorf("period %+v", f.Period)
			}
		}},
		{"timeline drops omitted rows and names, adds platform moments in order", StatusConfirmed, func(t *testing.T, f pages.PostmortemPage) {
			var sources, phases []string
			for _, e := range f.Timeline {
				if strings.Contains(e.Text, "某位") || strings.Contains(e.Text, "某人") {
					t.Errorf("a person's name reached the page: %+v", e)
				}
				sources, phases = append(sources, e.Source), append(phases, e.Phase)
			}
			if !slices.IsSortedFunc(f.Timeline, func(a, b pages.PostmortemEvent) int { return strings.Compare(a.At, b.At) }) {
				t.Errorf("timeline out of order: %+v", f.Timeline)
			}
			for _, want := range []string{"investigation", "approval", "workflow", "postmortem"} {
				if !slices.Contains(sources, want) {
					t.Errorf("no %s moment in %v", want, sources)
				}
			}
			if !slices.Contains(phases, PhaseReview) {
				t.Errorf("a confirmed postmortem has a review moment: %v", phases)
			}
			if len(f.Timeline) != 4+2+2+1+1 { // 4 saved rows, investigation start/end, approval created/finished, run, review
				t.Errorf("%d events: %+v", len(f.Timeline), f.Timeline)
			}
		}},
		{"draft carries no confirmation", StatusDraft, func(t *testing.T, f pages.PostmortemPage) {
			if f.ConfirmedBy != "" || f.ConfirmedAt != "" || f.Status != StatusDraft {
				t.Errorf("draft confirmation %q %q %q", f.Status, f.ConfirmedBy, f.ConfirmedAt)
			}
		}},
		{"confirmed carries who and when", StatusConfirmed, func(t *testing.T, f pages.PostmortemPage) {
			if f.ConfirmedBy != "某位确认人" || f.ConfirmedAt != "2026-11-26T23:10:00Z" {
				t.Errorf("confirmation %q %q", f.ConfirmedBy, f.ConfirmedAt)
			}
		}},
		{"actions keep type and due; old items stay empty", StatusDraft, func(t *testing.T, f pages.PostmortemPage) {
			want := []pages.PostmortemAction{
				{Text: "网络变更走灰度", Type: "prevent", Owner: "平台组", Due: "2026-12-10", Status: "open"},
				{Text: "加往返时延告警", Type: "detect", Owner: "平台组", Status: "done"},
				{Text: "旧条目", Status: "open"},
			}
			if !slices.Equal(f.Actions, want) {
				t.Errorf("actions %+v", f.Actions)
			}
		}},
		{"disposal has no requester names", StatusDraft, func(t *testing.T, f pages.PostmortemPage) {
			if len(f.Disposal) != 2 || f.Disposal[0].Kind != "approval" || f.Disposal[0].Object != "node-2" || f.Disposal[1].Kind != "workflow" {
				t.Errorf("disposal %+v", f.Disposal)
			}
		}},
		{"headline is a title fallback only", StatusDraft, func(t *testing.T, f pages.PostmortemPage) {
			if f.Headline != "到数据库的往返时延多出约 300 ms" || f.ReportID != 31 || f.IncidentID != 84 || f.PostmortemID != 7 {
				t.Errorf("ids and headline %+v", f)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) { c.check(t, pageFacts(pageFixture(c.status))) })
	}
}

func TestBuildPage(t *testing.T) {
	for _, c := range []struct {
		status, review, footer string
		confirmed              bool
	}{
		{StatusDraft, pages.ReviewDraft, pages.PostmortemFooterKey, false},
		{StatusConfirmed, pages.ReviewConfirmed, "", true},
	} {
		doc, snapshot, err := buildPage(pageFixture(c.status), "zh-CN")
		if err != nil {
			t.Fatalf("%s: %v", c.status, err)
		}
		h := snapshot.Header
		if h.Review != c.review || h.FooterKey != c.footer || (h.ConfirmedBy != "") != c.confirmed {
			t.Errorf("%s header: %+v", c.status, h)
		}
		var keys []string
		for _, b := range snapshot.Blocks {
			keys = append(keys, b.Key)
		}
		// No investigation page in the fixture: only the postmortem's own blocks.
		want := []string{"summary", "metrics", "impact", "timeline", "root_cause", "disposal", "action_items", "lessons"}
		if !slices.Equal(keys, want) {
			t.Errorf("%s blocks %v, want %v", c.status, keys, want)
		}
		if doc.Header.Title == "" || h.Title == "" {
			t.Errorf("%s: empty title", c.status)
		}
		if h.Period == nil || len(h.Recommendations) != 2 { // the two open action items
			t.Errorf("%s summary fields: %+v", c.status, h)
		}
	}
}

func TestPagePublishKey(t *testing.T) {
	if got := pagePublishKey(Postmortem{Version: 4}); got != "v4" {
		t.Errorf("key %q", got)
	}
}

func TestEpisodeTimingInFrozenPage(t *testing.T) {
	first := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	firstEnd, second, finalEnd := first.Add(5*time.Minute), first.Add(40*time.Minute), first.Add(45*time.Minute)
	firstOnset, secondOnset := first.Add(-2*time.Minute), second.Add(-3*time.Minute)
	firstRound := episode{ID: 1, StartedAt: first, EndedAt: &firstEnd, RecoveredAt: &firstEnd}
	secondRound := episode{ID: 2, StartedAt: second, EndedAt: &finalEnd, RecoveredAt: &finalEnd}
	closedRound := episode{ID: 2, StartedAt: second, EndedAt: &finalEnd}
	oldReport := &investigate.Report{CreatedAt: first.Add(time.Minute)}
	secondReport := &investigate.Report{CreatedAt: first.Add(time.Minute), ReasonParams: map[string]any{
		"episode_started_at": second.Format(time.RFC3339Nano),
	}}
	for _, tc := range []struct {
		name        string
		episodes    []episode
		bound       *int64
		report      *investigate.Report
		number      int
		alert       time.Time
		onset       time.Time
		recoverAt   *time.Time
		recoverSecs any
		spanSecs    any
	}{
		{"single round", []episode{firstRound}, &firstRound.ID, nil, 1, first, firstOnset, &firstEnd, 300.0, 300.0},
		{"latest round excludes resolved gap", []episode{firstRound, secondRound}, &secondRound.ID, nil, 2, second, secondOnset, &finalEnd, 300.0, 2700.0},
		{"known investigation round", []episode{firstRound, secondRound}, &firstRound.ID, oldReport, 1, first, firstOnset, &firstEnd, 300.0, 2700.0},
		{"explicit investigation round", []episode{firstRound, secondRound}, &secondRound.ID, secondReport, 2, second, secondOnset, &finalEnd, 300.0, 2700.0},
		{"saved binding wins", []episode{firstRound, secondRound}, &firstRound.ID, secondReport, 1, first, firstOnset, &firstEnd, 300.0, 2700.0},
		{"closed without recovery", []episode{firstRound, closedRound}, &closedRound.ID, nil, 2, second, secondOnset, nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Postmortem{ID: 7, IncidentID: 84, Status: StatusDraft, Timeline: []TimelineItem{
				{At: firstOnset, Phase: PhaseOnset, Text: "First onset"},
				{At: first, Phase: PhaseDetect, Text: "First alert"},
				{At: firstEnd, Phase: PhaseRecover, Text: "First recovery"},
				{At: secondOnset, Phase: PhaseOnset, Text: "Second onset"},
				{At: second, Phase: PhaseDetect, Text: "Second alert"},
				{At: finalEnd, Phase: PhaseRecover, Text: "Tagged as recovery"},
			}}
			inc := incidents.Incident{ID: p.IncidentID, StartedAt: first, ResolvedAt: tc.recoverAt, ClosedAt: &finalEnd}
			p.EpisodeID = tc.bound
			selected, report := savedEpisode(tc.episodes, p, tc.report)
			if (report != nil) != (tc.report != nil && (tc.report == oldReport && tc.number == 1 || tc.report == secondReport && tc.number == 2)) {
				t.Fatal("investigation association does not match the saved binding")
			}
			d := episodeDurations(p.Timeline, inc, tc.episodes, selected, time.UTC)
			detectSecs := tc.alert.Sub(tc.onset).Seconds()
			if d.EpisodeNumber != tc.number || d.EpisodeCount != len(tc.episodes) || !d.DetectedAt.Equal(tc.alert) ||
				d.OnsetAt == nil || !d.OnsetAt.Equal(tc.onset) || d.DetectSeconds == nil || float64(*d.DetectSeconds) != detectSecs {
				t.Fatalf("editor timings: %+v", d)
			}
			_, snapshot, err := buildPage(pageInput{Postmortem: p, Incident: inc, Report: report, Timing: d}, "zh-CN")
			if err != nil {
				t.Fatal(err)
			}
			if (d.RecoveredAt == nil) != (tc.recoverAt == nil) || (snapshot.Header.Period == nil) != (tc.recoverAt == nil) {
				t.Fatalf("recovery %v, frozen period %+v", d.RecoveredAt, snapshot.Header.Period)
			}
			fields := map[string]pages.ResolvedField{}
			for _, block := range snapshot.Blocks {
				if block.Key != "metrics" && block.Key != "impact" {
					continue
				}
				var data struct {
					Items []pages.ResolvedField
					Pairs []struct{ Field pages.ResolvedField }
				}
				raw, err := json.Marshal(block.Data)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(raw, &data); err != nil {
					t.Fatal(err)
				}
				for _, field := range data.Items {
					fields[field.Pick] = field
				}
				for _, pair := range data.Pairs {
					fields[pair.Field.Pick] = pair.Field
				}
			}
			for pick, want := range map[string]any{
				"episode_number": float64(tc.number), "episode_count": float64(len(tc.episodes)),
				"detect_seconds": detectSecs, "recover_seconds": tc.recoverSecs, "incident_span_seconds": tc.spanSecs,
			} {
				if field, ok := fields[pick]; !ok || field.Value != want || (field.State == "missing") != (want == nil) {
					t.Errorf("%s = %+v, want %v", pick, field, want)
				}
			}
			if fields["incident_span_seconds"].Unit != "s" {
				t.Errorf("overall span unit = %q", fields["incident_span_seconds"].Unit)
			}
		})
	}
}

func TestLegacyReviewCannotDriftToLaterInvestigation(t *testing.T) {
	start := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	firstEnd := start.Add(time.Minute)
	episodes := []episode{{ID: 14, StartedAt: start, EndedAt: &firstEnd}, {ID: 28, StartedAt: start.Add(time.Hour)}}
	old := Postmortem{CreatedAt: firstEnd}
	for _, report := range []*investigate.Report{{CreatedAt: start.Add(2 * time.Hour)}, {CreatedAt: firstEnd.Add(time.Minute)}} {
		if selected, attached := savedEpisode(episodes, old, report); selected != -1 || attached != nil {
			t.Fatalf("legacy review selected %d with report %+v", selected, attached)
		}
	}
	if selected, attached := savedEpisode(episodes[1:], old, &investigate.Report{CreatedAt: start.Add(2 * time.Hour)}); selected != -1 || attached != nil {
		t.Fatalf("missing round bound to %d with report %+v", selected, attached)
	}
}
