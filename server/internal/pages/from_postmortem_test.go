package pages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func postmortemFixture() PostmortemPage {
	sec := func(n int64) *int64 { return &n }
	threshold := 2.0
	return PostmortemPage{
		PostmortemID: 7, IncidentID: 84, ReportID: 31, Status: ReviewDraft,
		IncidentTitle: "order 延迟升高", Severity: "P3", Object: "order",
		Summary:   "订单服务延迟升高 8 分钟：到数据库的往返时延多出约 300 ms。",
		RootCause: strings.Repeat("数据库所在节点的网络配置引入了固定延迟。", 40), // ~800 runes, past the 200-rune text limit
		Lessons:   "做得好：告警及时。待改进：网络变更没有灰度。侥幸：低峰期。",
		Services:  []string{"order", "gateway"},
		Timeline: []PostmortemEvent{
			{At: "2026-11-26T21:48:00Z", Phase: "onset", Text: "P99 开始升高"},
			{At: "2026-11-26T21:54:00Z", Phase: "detect", Source: "alert", Text: "告警触发"},
			{At: "2026-11-26T21:54:30Z", Phase: "", Source: "system", Text: "同组告警"},
			{At: "2026-11-26T21:55:00Z", Phase: "mitigate", Source: "approval", Text: "net.clear_netem"},
			{At: "2026-11-26T21:56:00Z", Phase: "recover", Source: "system", Text: "全部告警恢复"},
		},
		Actions: []PostmortemAction{
			{Text: "加往返时延告警", Type: "detect", Owner: "平台组", Status: "done"},
			{Text: "网络变更走灰度", Type: "prevent", Owner: "平台组", Due: "2026-12-10", Status: "open"},
		},
		Disposal: []PostmortemDisposal{
			{At: "2026-11-26T21:57:00Z", Kind: "workflow", Title: "恢复检查", Status: "succeeded"},
			{At: "2026-11-26T21:55:00Z", FinishedAt: "2026-11-26T21:58:00Z", Kind: "approval", Title: "net.clear_netem", Object: "node-2", Status: "succeeded"},
		},
		Period:          &Period{Start: "2026-11-26T21:48:00Z", End: "2026-11-26T21:56:00Z"},
		DurationSeconds: sec(480), DurationFrom: "onset", DetectSeconds: sec(360), RecoverSeconds: sec(120),
		Peak: &PostmortemPeak{Metric: "P99 延迟", Value: 7.8, Unit: "s", Threshold: &threshold},
	}
}

func TestPostmortemSources(t *testing.T) {
	t.Skip("TODO(codex)")
	p := postmortemFixture()
	sources, err := PostmortemSources(p)
	if err != nil {
		t.Fatal(err)
	}
	main, actions, disposal := PostmortemRefs(7)
	for ref, kind := range map[string]string{main: "postmortem", actions: "postmortem_actions", disposal: "postmortem_disposal"} {
		s, ok := sources[ref]
		if !ok || s.Kind != kind || s.SourceType != "postmortem" || s.SourceID != 7 || s.MinRole != "viewer" {
			t.Errorf("%s: %+v", ref, s)
		}
	}
	var facts map[string]any
	if err := json.Unmarshal(sources[main].Result, &facts); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"duration_seconds": 480.0, "detect_seconds": 360.0, "recover_seconds": 120.0, "service_count": 2.0,
		"metric_peak": 7.8, "metric_threshold": 2.0, "action_count": 2.0, "open_action_count": 1.0, "severity": "P3",
	} {
		if facts[key] != want {
			t.Errorf("%s = %v, want %v", key, facts[key], want)
		}
	}
	for key := range facts {
		if key != "events" && !slices.Contains(scalarPicks["postmortem"], key) {
			t.Errorf("unregistered key %q", key)
		}
	}
	var kinds, phases []string
	for _, raw := range list(facts["events"]) {
		e := record(raw)
		kinds, phases = append(kinds, str(e["kind"])), append(phases, str(e["phase"]))
	}
	if !slices.Equal(kinds, []string{"onset", "alert", "note", "mitigate", "recovery"}) ||
		!slices.Equal(phases, []string{"onset", "detect", "", "mitigate", "recover"}) {
		t.Errorf("events kinds %v phases %v", kinds, phases)
	}

	// Missing timings stay null, not zero.
	p.DetectSeconds, p.RecoverSeconds, p.DurationSeconds, p.Peak = nil, nil, nil, nil
	sources, _ = PostmortemSources(p)
	_ = json.Unmarshal(sources[main].Result, &facts)
	for _, key := range []string{"detect_seconds", "recover_seconds", "duration_seconds", "metric_peak", "metric_threshold"} {
		if v, ok := facts[key]; ok && v != nil {
			t.Errorf("%s = %v, want null", key, v)
		}
	}

	// Open items first, disposal oldest first.
	var rows struct {
		Rows []map[string]any `json:"rows"`
	}
	_ = json.Unmarshal(sources[actions].Result, &rows)
	if len(rows.Rows) != 2 || rows.Rows[0]["status"] != "open" || rows.Rows[0]["due"] != "2026-12-10" || rows.Rows[0]["type"] != "prevent" {
		t.Errorf("action rows %+v", rows.Rows)
	}
	_ = json.Unmarshal(sources[disposal].Result, &rows)
	if len(rows.Rows) != 2 || rows.Rows[0]["kind"] != "approval" || rows.Rows[1]["kind"] != "workflow" {
		t.Errorf("disposal rows %+v", rows.Rows)
	}
}

func TestFromPostmortemLayout(t *testing.T) {
	t.Skip("TODO(codex)")
	keys := func(doc Document) []string {
		var out []string
		for _, b := range doc.Blocks {
			out = append(out, b.Key)
		}
		return out
	}
	full := []string{"summary", "metrics", "impact", "timeline", "root_cause", "disposal", "action_items", "lessons"}
	for _, c := range []struct {
		name   string
		change func(p *PostmortemPage)
		blocks []string
		title  string
	}{
		{"full postmortem", func(*PostmortemPage) {}, full, "订单服务延迟升高 8 分钟：到数据库的往返时延多出约 300 ms。"},
		{"no improvements, no disposal, no lessons", func(p *PostmortemPage) {
			p.Actions, p.Disposal, p.Lessons = nil, nil, ""
		}, []string{"summary", "metrics", "impact", "timeline", "root_cause"}, ""},
		{"title falls back to the investigation headline", func(p *PostmortemPage) {
			p.Summary, p.Headline = "", "到数据库的往返时延多出约 300 ms"
		}, slices.DeleteFunc(slices.Clone(full), func(k string) bool { return k == "summary" }), "到数据库的往返时延多出约 300 ms"},
		{"then to the incident title", func(p *PostmortemPage) { p.Summary = "" },
			slices.DeleteFunc(slices.Clone(full), func(k string) bool { return k == "summary" }), "order 延迟升高"},
		{"protocol text in the summary is dropped", func(p *PostmortemPage) {
			p.Summary = `{"tool":"query_promql"}`
		}, slices.DeleteFunc(slices.Clone(full), func(k string) bool { return k == "summary" }), "order 延迟升高"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := postmortemFixture()
			c.change(&p)
			sources, err := PostmortemSources(p)
			if err != nil {
				t.Fatal(err)
			}
			doc := FromPostmortem(p, sources, "zh-CN")
			if got := keys(doc); !slices.Equal(got, c.blocks) {
				t.Errorf("blocks %v, want %v", got, c.blocks)
			}
			if c.title != "" && doc.Header.Title != c.title {
				t.Errorf("title %q, want %q", doc.Header.Title, c.title)
			}
			checked, err := Validate(doc, "zh-CN")
			if err != nil {
				t.Fatalf("validate: %v", err)
			}
			snapshot, err := ResolveValidated(checked, sources)
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			for _, b := range snapshot.Blocks {
				if b.Key == "root_cause" && b.State != "ok" {
					t.Errorf("root cause block %+v", b)
				}
			}
		})
	}
}

func TestMergeInvestigation(t *testing.T) {
	t.Skip("TODO(codex)")
	block := func(key string, refs ...string) ResolvedBlock {
		return ResolvedBlock{Key: key, Type: "text", State: "ok", Refs: refs, Cover: true}
	}
	own := func() Snapshot {
		return Snapshot{Blocks: []ResolvedBlock{
			block("summary", "postmortem:7"), block("metrics", "postmortem:7"), block("impact", "postmortem:7"),
			block("timeline", "postmortem:7"), block("root_cause", "postmortem:7"), block("disposal", "postmortem_disposal:7"),
			block("action_items", "postmortem_actions:7"), block("lessons", "postmortem:7"),
		}, Sources: []Source{{Ref: "postmortem:7", MinRole: "viewer"}, {Ref: "postmortem_actions:7", MinRole: "viewer"},
			{Ref: "postmortem_disposal:7", MinRole: "viewer"}}}
	}
	inv := Snapshot{
		Blocks: []ResolvedBlock{
			block("conclusion", "report:31"), block("metrics", "report:31"), block("metric-1", "E2"), block("metric-2", "E3"),
			block("topology", "E5"), block("candidates", "E6"), block("timeline", "report:31"), block("verification", "E2", "E6"),
			block("evidence", "E2", "E3"), block("gaps", "report:31"), block("actions", "report:31"), block("process", "report:31"),
		},
		Sources: []Source{{Ref: "report:31", MinRole: "viewer"}, {Ref: "E2", MinRole: "viewer"}, {Ref: "E3", MinRole: "operator"},
			{Ref: "E5", MinRole: "viewer"}, {Ref: "E6", MinRole: "viewer"}},
	}
	keys := func(s Snapshot) []string {
		var out []string
		for _, b := range s.Blocks {
			out = append(out, b.Key)
		}
		return out
	}
	for _, c := range []struct {
		name   string
		inv    func() *Snapshot
		blocks []string
	}{
		{"no investigation", func() *Snapshot { return nil }, keys(own())},
		{"spliced by section", func() *Snapshot { s := inv; return &s }, []string{
			"summary", "metrics", "metric-1", "impact", "timeline", "root_cause", "topology", "evidence",
			"candidates", "verification", "disposal", "action_items", "lessons", "gaps", "process",
		}}, // 16 would exceed the page limit: metric-2 goes first (metric-3 is absent here)
		{"hidden and unsourced blocks are skipped", func() *Snapshot {
			s := inv
			s.Blocks = slices.Clone(inv.Blocks)
			s.Blocks[4].State = "hidden"      // topology
			s.Blocks[5].Refs = []string{"E9"} // candidates cite a source the page does not have
			s.Sources = slices.Clone(inv.Sources)
			return &s
		}, []string{
			"summary", "metrics", "metric-1", "metric-2", "impact", "timeline", "root_cause", "evidence",
			"verification", "disposal", "action_items", "lessons", "gaps", "process",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := own()
			MergeInvestigation(&s, c.inv())
			if got := keys(s); !slices.Equal(got, c.blocks) {
				t.Errorf("blocks %v\nwant   %v", got, c.blocks)
			}
			if len(s.Blocks) > pageBlockLimit {
				t.Errorf("%d blocks", len(s.Blocks))
			}
			seen := map[string]int{}
			for _, src := range s.Sources {
				seen[src.Ref]++
			}
			for _, b := range s.Blocks {
				if b.Cover && !strings.Contains(strings.Join(b.Refs, ","), "postmortem") {
					t.Errorf("copied block %s keeps cover", b.Key)
				}
				for _, ref := range b.Refs {
					if seen[ref] != 1 {
						t.Errorf("block %s cites %s, present %d times in sources", b.Key, ref, seen[ref])
					}
				}
			}
		})
	}
	s := own()
	invCopy := inv
	// Counted from the copied blocks' data; the fixture blocks carry none.
	excluded, passed := MergeInvestigation(&s, &invCopy)
	if excluded != 0 || passed != 0 {
		t.Errorf("counts %d %d", excluded, passed)
	}
}

func TestInvestigationPeak(t *testing.T) {
	t.Skip("TODO(codex)")
	stats := func(items ...map[string]any) Snapshot {
		raw := []any{}
		for _, item := range items {
			raw = append(raw, item)
		}
		return Snapshot{Blocks: []ResolvedBlock{{Key: "metrics", Type: "stats", State: "ok", Data: map[string]any{"items": raw}}}}
	}
	for _, c := range []struct {
		name string
		in   Snapshot
		want *PostmortemPeak
	}{
		{"peak and threshold", stats(
			map[string]any{"pick": "metric_peak", "value": 7.8, "unit": "s", "label_params": map[string]any{"metric": " · P99 延迟"}},
			map[string]any{"pick": "metric_threshold", "value": 2.0, "unit": "s"},
		), &PostmortemPeak{Metric: "P99 延迟", Value: 7.8, Unit: "s", Threshold: ptrFloat(2)}},
		{"peak without threshold", stats(map[string]any{"pick": "metric_peak", "value": 0.42, "unit": "%"}),
			&PostmortemPeak{Value: 0.42, Unit: "%"}},
		{"no value", stats(map[string]any{"pick": "metric_peak", "value": nil}), nil},
		{"text is never parsed", stats(map[string]any{"pick": "metric_peak", "value": "7.8 s"}), nil},
		{"no metrics block", Snapshot{}, nil},
	} {
		got := InvestigationPeak(c.in)
		if (got == nil) != (c.want == nil) || got != nil && (got.Value != c.want.Value || got.Unit != c.want.Unit || got.Metric != c.want.Metric ||
			(got.Threshold == nil) != (c.want.Threshold == nil) || got.Threshold != nil && *got.Threshold != *c.want.Threshold) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func ptrFloat(v float64) *float64 { return &v }

func TestApplyPostmortemHeader(t *testing.T) {
	t.Skip("TODO(codex)")
	for _, c := range []struct {
		name     string
		change   func(p *PostmortemPage)
		review   string
		footer   string
		confirm  bool
		impact   bool
		related  int
		recCount int
	}{
		{"draft", func(*PostmortemPage) {}, ReviewDraft, PostmortemFooterKey, false, true, 0, 1},
		{"confirmed with a linked investigation page", func(p *PostmortemPage) {
			p.Status, p.ConfirmedBy, p.ConfirmedAt, p.InvestigationPageID = ReviewConfirmed, "某位确认人", "2026-11-26T23:10:00Z", 12
		}, ReviewConfirmed, "", true, true, 1, 1},
		{"draft keeps no stale confirmation", func(p *PostmortemPage) {
			p.ConfirmedBy, p.ConfirmedAt = "某位确认人", "2026-11-26T23:10:00Z"
		}, ReviewDraft, PostmortemFooterKey, false, true, 0, 1},
		{"no timings and no services: no impact line", func(p *PostmortemPage) {
			p.DurationSeconds, p.Services = nil, nil
		}, ReviewDraft, PostmortemFooterKey, false, false, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := postmortemFixture()
			c.change(&p)
			s := Snapshot{Header: ResolvedHeader{Title: "t", ConfirmedBy: "旧", ConfirmedAt: "2020-01-01T00:00:00Z"}}
			ApplyPostmortemHeader(&s, p, "zh-CN", 2, 3)
			h := s.Header
			if h.Review != c.review || h.FooterKey != c.footer || (h.ConfirmedBy != "" && h.ConfirmedAt != "") != c.confirm {
				t.Errorf("review %q footer %q confirmed %q %q", h.Review, h.FooterKey, h.ConfirmedBy, h.ConfirmedAt)
			}
			if (h.Impact != "") != c.impact || len(h.Related) != c.related || len(h.Recommendations) != c.recCount {
				t.Errorf("impact %q related %+v recommendations %+v", h.Impact, h.Related, h.Recommendations)
			}
			if h.Period == nil || h.Period.Start != p.Period.Start || h.ReportNo != "" {
				t.Errorf("period %+v report no %q", h.Period, h.ReportNo)
			}
			if !slices.ContainsFunc(h.Points, func(point string) bool { return strings.Contains(point, "2") && strings.Contains(point, "3") }) {
				t.Errorf("no 排除 point in %q", h.Points)
			}
		})
	}
}

// Implemented with the skeleton: timeline events of a postmortem source carry their phase, and a
// phased event survives the 20-event cut before unphased ones.
func TestPostmortemTimelinePhases(t *testing.T) {
	events := []map[string]any{}
	for i := range 25 {
		events = append(events, map[string]any{"at": "2026-11-26T21:" + twoDigits(10+i) + ":00Z", "kind": "note", "label": "上下文"})
	}
	events = append(events, map[string]any{"at": "2026-11-26T21:59:00Z", "kind": "recovery", "phase": "recover", "label": "恢复"},
		map[string]any{"at": "2026-11-26T21:05:00Z", "kind": "note", "phase": "onset", "label": "异常开始"})
	raw, _ := json.Marshal(map[string]any{"events": events})
	other, _ := json.Marshal(map[string]any{"events": []map[string]any{{"at": "2026-11-26T21:00:00Z", "kind": "alert", "phase": "onset"}}})
	sources := map[string]Source{
		"postmortem:7": {Ref: "postmortem:7", Kind: "postmortem", SourceType: "postmortem", SourceID: 7, MinRole: "viewer", State: "ok", Result: raw},
		"incident:84":  {Ref: "incident:84", Kind: "incident", SourceType: "incident", SourceID: 84, MinRole: "viewer", State: "ok", Result: other},
	}
	doc := Document{Header: Header{Title: "复盘"}, Blocks: []Block{{Type: "timeline", Key: "timeline", Sources: []string{"postmortem:7", "incident:84"}}}}
	checked, err := Validate(doc, "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := ResolveValidated(checked, sources)
	if err != nil {
		t.Fatal(err)
	}
	data := record(snapshot.Blocks[0].Data)
	got, _ := data["events"].([]event)
	phases := map[string]string{}
	for _, e := range got {
		if e.Phase != "" {
			phases[e.Ref+" "+e.Kind] = e.Phase
		}
	}
	if phases["postmortem:7 note"] != "onset" || phases["postmortem:7 recovery"] != "recover" || len(phases) != 2 {
		t.Errorf("phases %v (an incident source must not carry one)", phases)
	}
	if len(got) != 20 {
		t.Errorf("%d events", len(got))
	}
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}
