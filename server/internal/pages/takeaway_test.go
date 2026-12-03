package pages

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRuleTakeaway(t *testing.T) {
	peak := float64(time.Date(2026, 11, 26, 15, 22, 0, 0, time.UTC).UnixMilli())
	tests := []struct {
		name, kind string
		data       map[string]any
		want       [3][]string
	}{
		{
			name: "series", kind: "chart",
			data: map[string]any{
				"series": []map[string]any{
					{"label": "P99", "unit": "ms", "points": [][2]any{{peak - 60000, 900.0}, {peak, 7800.0}, {peak + 60000, nil}}},
					{"label": "forecast", "role": SeriesForecast, "unit": "ms", "points": [][2]any{{peak, 99999.0}}},
				},
				"threshold": ResolvedField{State: "ok", Value: 2.0, Unit: "s"},
				"highlight": map[string]any{"start": peak + 60000, "end": peak + 120000},
			},
			want: [3][]string{
				{"P99", "15:22 UTC", "7.8 s", "标记时段之前", "高于阈值 2 s"},
				{"P99", "15:22 UTC", "7.8 s", "標記時段之前", "高於門檻 2 s"},
				{"P99", "15:22 UTC", "7.8 s", "before the marked window", "above the 2 s threshold"},
			},
		},
		{
			name: "ranking", kind: "ranking",
			data: map[string]any{"items": []map[string]any{
				{"label": "checkout", "value": 75.0, "unit": "count"},
				{"label": "catalog", "value": 50.0, "unit": "count"},
			}},
			want: [3][]string{{"checkout", "领先次名 50%"}, {"checkout", "領先次名 50%"}, {"checkout", "50% ahead of second place"}},
		},
		{
			name: "timeline", kind: "timeline",
			data: map[string]any{"events": []event{
				{Kind: "onset", At: peak},
				{Kind: "alert_fired", At: peak + 60000},
				{Kind: "recovery", At: peak + 120000, sourceKind: "get_restarts"},
				{Kind: "auto_resolved", At: peak + 480000},
			}},
			want: [3][]string{{"从异常到恢复", "8 分钟", "15:30 UTC"}, {"從異常到恢復", "8 分鐘", "15:30 UTC"}, {"Recovery took 8 min from onset", "15:30 UTC"}},
		},
		{
			name: "topology", kind: "topology",
			data: map[string]any{
				"center": "db",
				"nodes": []map[string]any{
					{"id": "db", "name": "mysql", "status": "bad"},
					{"id": "api", "status": "down"},
					{"id": "worker", "status": "degraded"},
					{"id": "disk", "status": "offline"},
					{"id": "cache", "status": "offline"},
				},
				"edges": []map[string]string{
					{"from": "worker", "to": "api", "relation": "calls"},
					{"from": "api", "to": "db", "relation": "calls"},
					{"from": "db", "to": "disk", "relation": "depends_on"},
					{"from": "db", "to": "disk", "relation": "calls"},
					{"from": "db", "to": "cache", "relation": "calls", "state": "pending"},
				},
			},
			want: [3][]string{
				{"mysql 异常", "上游 2 个", "下游 1 个"},
				{"mysql 異常", "上游 2 個", "下游 1 個"},
				{"mysql is unhealthy", "2 upstream and 1 downstream"},
			},
		},
		{
			name: "candidate", kind: "ranking",
			data: map[string]any{"verdict": "candidates", "items": []map[string]any{
				{"object": "redis", "status": "excluded"},
				{"object": "mysql", "status": "adopted", "supports": []any{"one", "two"}},
			}},
			want: [3][]string{
				{"mysql", "调查采纳", "2 条支持依据", "已排除 1 个"},
				{"mysql", "調查採納", "2 條支持依據", "已排除 1 個"},
				{"mysql", "2 supporting findings", "1 ruled out"},
			},
		},
		{
			name: "stats", kind: "stats",
			data: map[string]any{"items": []ResolvedField{
				{Label: "Throughput", State: "ok", Unit: "QPS", Value: 10100.0, Compare: &ResolvedComparison{Kind: "previous", Value: 10000, Unit: "QPS", Delta: 100}},
				{LabelKey: "pages.slots.error_rate", State: "ok", Unit: "%", Value: 0.02, Compare: &ResolvedComparison{Kind: "baseline", Value: 0.01, Unit: "%", Delta: 0.01}},
			}},
			want: [3][]string{{"错误率", "0.02%", "基线 0.01%"}, {"錯誤率", "0.02%", "基線 0.01%"}, {"Error rate", "0.02%", "baseline: 0.01%"}},
		},
		{
			name: "actions", kind: "action_list",
			data: map[string]any{"items": []map[string]any{
				{"kind": "manual"}, {"kind": "approval", "status": "pending"}, {"kind": "approval", "status": "succeeded"},
			}},
			want: [3][]string{{"共 3 项行动，2 项待办"}, {"共 3 項行動，2 項待辦"}, {"3 action items, 2 pending"}},
		},
	}
	for _, tt := range tests {
		for i, lang := range [...]string{"zh-CN", "zh-TW", "en"} {
			t.Run(tt.name+"/"+lang, func(t *testing.T) {
				title := RuleTakeaway(ResolvedBlock{Type: tt.kind, State: "ok", Data: tt.data}, lang)
				for _, want := range tt.want[i] {
					if !strings.Contains(title, want) {
						t.Errorf("takeaway %q does not contain %q", title, want)
					}
				}
				if strings.Contains(title, "%!") {
					t.Errorf("takeaway has a formatting error: %q", title)
				}
				if strings.HasSuffix(title, ".") || strings.HasSuffix(title, "。") || lang != "en" && utf8.RuneCountInString(title) > 48 {
					t.Errorf("takeaway is too long or ends with a period: %q", title)
				}
				if got := RuleTakeaway(ResolvedBlock{Type: tt.kind, State: "ok"}, lang); got != "" {
					t.Errorf("expected no takeaway without observations, got %q", got)
				}
			})
		}
	}
}

func TestRuleTakeawayOmitsReconciledRecoveryTime(t *testing.T) {
	start := float64(time.Date(2026, 11, 26, 15, 22, 0, 0, time.UTC).UnixMilli())
	block := ResolvedBlock{Type: "timeline", State: "ok", Data: map[string]any{"events": []event{
		{Kind: "alert_fired", At: start},
		{Kind: "recovery", At: start + 480000, LabelKey: "incidents.detail.timeline.code.auto_reconciled"},
	}}}
	if got := RuleTakeaway(block, "en"); got != "" {
		t.Fatalf("takeaway reports a duration for an inferred recovery: %q", got)
	}
}

func TestReportChartTakeawayLocationAndObject(t *testing.T) {
	start := time.Date(2026, 11, 25, 17, 20, 0, 0, time.UTC)
	period := &Period{Start: start.Add(time.Minute).Format(time.RFC3339), End: start.Add(2 * time.Minute).Format(time.RFC3339)}
	for _, tc := range []struct {
		name, labels, wantObject string
		subject                  string
		peak                     time.Time
		relation                 [3]string
	}{
		{"host", `{"instance":"10.0.0.20:9104","host":"node-b","job":"mysql"}`, "node-b", "", start,
			[3]string{"故障窗之前", "故障窗之前", "before the fault window"}},
		{"component", `{"instance":"10.0.0.20:9104"}`, "mysql-primary", "mysql-primary", start.Add(time.Minute),
			[3]string{"在故障窗内", "在故障窗內", "within the fault window"}},
		{"instance", `{"instance":"[2001:db8::1]:9104"}`, "2001:db8::1", "", start.Add(3 * time.Minute),
			[3]string{"故障窗之后", "故障窗之後", "after the fault window"}},
	} {
		for i, lang := range [...]string{"zh-CN", "zh-TW", "en"} {
			t.Run(tc.name+"/"+lang, func(t *testing.T) {
				r := ReportPage{Title: "Incident", ReportRef: "report:1", Period: period,
					Location: time.FixedZone("site", 8*60*60), Evidence: []EvidenceRow{{Ref: "E1"}}}
				series := testSource("platform", `{"query":"mysql_global_status_threads_connected","series":[{"labels":`+tc.labels+
					`,"samples":[["`+tc.peak.Format(time.RFC3339)+`",2]]}]}`)
				series.Object = tc.subject
				sources := map[string]Source{"report:1": testSource("report", "{}"), "E1": testSource("query_promql", "{}"), "prom:E1": series}
				snapshot, err := Resolve(FromReport(r, sources, lang, false), lang, sources)
				if err != nil {
					t.Fatal(err)
				}
				for _, block := range snapshot.Blocks {
					if block.Type != "chart" {
						continue
					}
					wantTime := tc.peak.In(r.Location).Format("01-02 15:04")
					if got := block.Takeaway; !strings.HasPrefix(got, tc.wantObject+" ") ||
						!strings.Contains(got, wantTime) || !strings.Contains(got, tc.relation[i]) || strings.Contains(got, "9104") {
						t.Fatalf("takeaway = %q, want object %q, time %q and %q", got, tc.wantObject, wantTime, tc.relation[i])
					}
					return
				}
				t.Fatal("chart missing from resolved report")
			})
		}
	}
}

func TestTakeawayShortensLabelsWithoutClippingFacts(t *testing.T) {
	name := strings.Repeat("结", 80)
	block := ResolvedBlock{Type: "ranking", State: "ok", Data: map[string]any{"items": []map[string]any{
		{"label": name, "value": 75.0}, {"value": 50.0},
	}}}
	got := RuleTakeaway(block, "zh-CN")
	if !strings.Contains(got, "…") || !strings.HasSuffix(got, "领先次名 50%") || utf8.RuneCountInString(got) != 48 {
		t.Fatalf("expected complete facts with a shortened label, got %q", got)
	}
}

func TestTakeawayRequiresObservedFacts(t *testing.T) {
	for _, block := range []ResolvedBlock{
		{Type: "chart", State: "missing"},
		{Type: "chart", State: "ok", Data: map[string]any{"series": []map[string]any{
			{"label": "capacity", "role": SeriesForecast, "points": [][2]any{{1000.0, 90.0}}},
		}}},
		{Type: "timeline", State: "ok", Data: map[string]any{"events": []event{
			{Kind: "alert", At: 1000},
			{Kind: "recovery", At: 2000, sourceKind: "get_restarts"},
			{Kind: "window_end", At: 3000},
		}}},
		{Type: "stats", State: "ok", Data: map[string]any{"items": []ResolvedField{
			{Label: "Errors", State: "ok", Value: 0.0},
		}}},
	} {
		if got := RuleTakeaway(block, "en"); got != "" {
			t.Errorf("%s produced an unsupported claim: %q", block.Type, got)
		}
	}
}

func TestResolveFillsAndFreezesTakeawayOnlyWhenEmpty(t *testing.T) {
	sources := map[string]Source{"E1": testSource("query_promql", `{"mode":"instant","items":[{"labels":{"service":"checkout"},"value":75},{"labels":{"service":"catalog"},"value":50}]}`)}
	draft := Draft{TemplateKey: "top-n-ranking", Refs: []string{"E1"}}
	_, doc, _, _, issues := ExpandDraft(draft, sources, false)
	if len(issues) != 0 {
		t.Fatalf("expand template: %+v", issues)
	}
	checked, err := Validate(doc, "en")
	if err != nil {
		t.Fatal(err)
	}
	for _, author := range []string{"", "The author chose a different finding."} {
		draft.Takeaways = map[string]string{"ranking": author}
		snapshot, err := ResolveValidated(checked, sources, draft)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		var frozen Snapshot
		if err := json.Unmarshal(wire, &frozen); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, block := range frozen.Blocks {
			if block.Key == "ranking" {
				found = true
				if author != "" && block.Takeaway != author || author == "" && !strings.Contains(block.Takeaway, "checkout ranks first") {
					t.Fatalf("author title %q produced %q", author, block.Takeaway)
				}
			}
		}
		if !found {
			t.Fatal("ranking block is missing")
		}
	}
}

func TestInvestigationTakeawaysUseResolvedEventsAndRecommendations(t *testing.T) {
	sources := map[string]Source{
		"report:1":   testSource("report", `{"events":[{"kind":"onset","at":"2026-11-26T15:22:00Z"},{"kind":"window_end","at":"2026-11-26T15:25:00Z"}]}`),
		"incident:1": testSource("incident", `{"events":[{"kind":"alert","at":"2026-11-26T15:23:00Z"},{"kind":"recovery","at":"2026-11-26T15:30:00Z"}]}`),
	}
	doc := FromReport(ReportPage{
		Headline:  "Database requests slowed",
		ReportRef: "report:1", IncidentRef: "incident:1",
		Actions: []Recommendation{{Text: "Check the database connections"}},
	}, sources, "en", false)
	snapshot, err := Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"timeline": "Recovery took 8 min from onset", "actions": "1 pending"}
	for _, block := range snapshot.Blocks {
		if fragment, ok := want[block.Key]; ok {
			if !strings.Contains(block.Takeaway, fragment) {
				t.Errorf("%s got %q, want %q", block.Key, block.Takeaway, fragment)
			}
			delete(want, block.Key)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing report blocks: %v", want)
	}
}
