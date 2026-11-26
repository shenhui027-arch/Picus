package pages

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// Fixtures build resolved snapshots the way the resolver shapes them; previous issues go through
// a JSON round trip, as they do when read back from page_versions.

type summaryCategory struct {
	label string
	value float64
}

func summaryStat(ref, pick, unit string, value any) ResolvedField {
	state := "ok"
	if value == nil {
		state = "missing"
	}
	return ResolvedField{Ref: ref, Pick: pick, Value: value, Unit: unit, State: state}
}

func withPrevious(f ResolvedField, previous float64) ResolvedField {
	value, _ := numberValue(f.Value)
	delta := value - previous
	direction := "flat"
	switch {
	case delta > 0:
		direction = "up"
	case delta < 0:
		direction = "down"
	}
	f.Compare = &ResolvedComparison{Kind: "previous", LabelKey: "kpiCompare.previous", Ref: f.Ref,
		Value: previous, Unit: f.Unit, Delta: delta, DeltaUnit: f.Unit, Direction: direction, Tone: "info"}
	return f
}

func summaryStats(key string, items ...ResolvedField) ResolvedBlock {
	var refs []string
	for _, item := range items {
		refs = appendRef(refs, item.Ref)
	}
	return ResolvedBlock{Type: "stats", Key: key, Width: "full", State: "ok", Refs: refs, Data: map[string]any{"items": items}}
}

func summaryChart(key, ref, unit string, categories ...summaryCategory) ResolvedBlock {
	rows := make([]map[string]any, 0, len(categories))
	for _, c := range categories {
		rows = append(rows, map[string]any{"label": c.label, "value": c.value, "unit": unit})
	}
	return ResolvedBlock{Type: "chart", Key: key, Width: "half", State: "ok", Refs: []string{ref},
		Data: map[string]any{"kind": "bar", "unit": unit, "categories": rows}}
}

func summaryTable(key, ref string, total int, rows ...map[string]any) ResolvedBlock {
	state := "ok"
	if len(rows) == 0 {
		state = "empty"
	}
	return ResolvedBlock{Type: "table", Key: key, Width: "full", State: state, Refs: []string{ref},
		Data: map[string]any{"rows": rows, "total": total}}
}

func summarySnapshot(fetchedAt string, blocks ...ResolvedBlock) Snapshot {
	s := Snapshot{Blocks: blocks, Sources: []Source{}}
	var refs []string
	for _, b := range blocks {
		for _, ref := range b.Refs {
			refs = appendRef(refs, ref)
		}
	}
	for _, ref := range refs {
		s.Sources = append(s.Sources, Source{Ref: ref, Kind: "brief", MinRole: "viewer", Meta: &SourceMeta{FetchedAt: fetchedAt}})
	}
	return s
}

func storedSnapshot(s Snapshot) *Snapshot {
	wire, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	var out Snapshot
	if err := json.Unmarshal(wire, &out); err != nil {
		panic(err)
	}
	return &out
}

func summaryDays(values ...float64) []summaryCategory {
	out := make([]summaryCategory, len(values))
	for i, v := range values {
		out[i] = summaryCategory{fmt.Sprintf("11-%02d", 19+i), v}
	}
	return out
}

func wantHeadline(text string) SummaryLine { return SummaryLine{Role: SummaryRoleHeadline, Text: text} }
func wantPoint(text string) SummaryLine    { return SummaryLine{Role: SummaryRolePoint, Text: text} }

var summaryDisk = map[string]SummaryThreshold{"disk": {Warn: 80, Fail: 90, Unit: "%"}, "memory": {Warn: 85, Fail: 95, Unit: "%"}}

const (
	summaryToday     = "2026-11-25T00:00:05Z"
	summaryYesterday = "2026-11-24T00:00:04Z"
	summaryLastWeek  = "2026-11-18T00:00:06Z"
)

func dailyBrief(fetchedAt string, alerts, active, approvals any, waterline []summaryCategory, incidents []summaryCategory) Snapshot {
	blocks := []ResolvedBlock{summaryStats("metrics",
		summaryStat("step:activity", "alerts", "count", alerts),
		summaryStat("step:activity", "active_incidents", "count", active),
		summaryStat("step:activity", "approvals", "count", approvals))}
	if incidents != nil {
		blocks = append(blocks, summaryChart("incidents", "step:activity", "count", incidents...))
	}
	if waterline != nil {
		blocks = append(blocks, summaryChart("waterline", "step:waterline", "%", waterline...))
	}
	return summarySnapshot(fetchedAt, blocks...)
}

func TestBuildRuleSummary(t *testing.T) {
	t.Skip("TODO(codex)")
	disk := []summaryCategory{{"db-01 · /var/lib/pg", 86.4}, {"web-01 · /", 41.2}}
	week := summaryDays(2, 1, 3, 2, 1, 3, 1) // summaryToday = 1, mean 13/7 = 1.9
	oldLayout := summarySnapshot(summaryYesterday, summaryStats("summary",
		summaryStat("step:activity", "alerts", "count", 5.0), summaryStat("step:activity", "approvals", "count", 1.0)))

	inspection := func(fetchedAt string, pass, warn, fail, nodata float64, rows ...map[string]any) Snapshot {
		ref := "inspection_run:7"
		blocks := []ResolvedBlock{summaryStats("counts",
			summaryStat(ref, "pass", "count", pass), summaryStat(ref, "warn", "count", warn),
			summaryStat(ref, "fail", "count", fail), summaryStat(ref, "nodata", "count", nodata))}
		if len(rows) > 0 {
			blocks = append(blocks, summaryTable("changes", ref, len(rows), rows...))
		}
		return summarySnapshot(fetchedAt, blocks...)
	}
	row := func(device, check, status, change string) map[string]any {
		return map[string]any{"device_name": device, "check_id": check, "status": status, "previous_status": "", "change": change}
	}

	monthly := func(incidents, recover ResolvedField, services, rules []summaryCategory, major ResolvedBlock, actions ResolvedBlock) Snapshot {
		return summarySnapshot(summaryToday,
			summaryStats("metrics", incidents,
				summaryStat("step:month", "detect_minutes", "min", nil),
				recover,
				summaryStat("step:month", "adoption_pct", "%", nil)),
			summaryChart("trend", "step:month", "count"),
			summaryChart("services", "step:month_services", "count", services...),
			summaryChart("rules", "step:month_rules", "count", rules...),
			major, actions)
	}

	for _, tc := range []struct {
		name     string
		template string
		lang     string
		current  Snapshot
		previous *Snapshot
		want     []SummaryLine
	}{
		{
			name: "daily: fewer alerts than summaryYesterday", template: "daily-health-brief", lang: "zh-CN",
			current:  dailyBrief(summaryToday, 2.0, 0.0, 3.0, disk, week),
			previous: storedSnapshot(dailyBrief(summaryYesterday, 5.0, 0.0, 1.0, disk, week)),
			want: []SummaryLine{
				wantHeadline("今日运行平稳：活跃告警 2 条（较昨日 −3），无未解决事件；db-01 · /var/lib/pg 磁盘 86.4%，是唯一接近阈值的对象。"),
				wantPoint("今日新增事件 1 起（7 日均值 1.9）"),
				wantPoint("需关注：db-01 · /var/lib/pg 磁盘 86.4%（阈值 90%）"),
				wantPoint("待审批 3 单（较昨日 +2）"),
			},
		},
		{
			name: "daily: same as summaryYesterday", template: "daily-health-brief", lang: "zh-CN",
			current:  dailyBrief(summaryToday, 2.0, 1.0, 0.0, []summaryCategory{{"web-01 · /", 41.2}}, summaryDays(0, 0, 0, 0, 0, 0, 1)),
			previous: storedSnapshot(dailyBrief(summaryYesterday, 2.0, 1.0, 0.0, []summaryCategory{{"web-01 · /", 40.9}}, summaryDays(0, 0, 0, 0, 0, 1, 0))),
			want: []SummaryLine{
				wantHeadline("今日需关注：活跃告警 2 条（较昨日持平），未解决事件 1 起（较昨日持平）；主机磁盘均低于 80%。"),
				wantPoint("今日新增事件 1 起（7 日均值 0.1）"),
			},
		},
		{
			name: "daily: no previous issue leaves comparisons out", template: "daily-health-brief", lang: "zh-CN",
			current: dailyBrief(summaryToday, 2.0, 0.0, 3.0, disk, week),
			want: []SummaryLine{
				wantHeadline("今日运行平稳：活跃告警 2 条，无未解决事件；db-01 · /var/lib/pg 磁盘 86.4%，是唯一接近阈值的对象。"),
				wantPoint("今日新增事件 1 起（7 日均值 1.9）"),
				wantPoint("需关注：db-01 · /var/lib/pg 磁盘 86.4%（阈值 90%）"),
				wantPoint("待审批 3 单"),
			},
		},
		{
			name: "daily: a previous issue with another layout counts as none", template: "daily-health-brief", lang: "zh-CN",
			current:  dailyBrief(summaryToday, 2.0, 0.0, 3.0, disk, week),
			previous: storedSnapshot(oldLayout),
			want: []SummaryLine{
				wantHeadline("今日运行平稳：活跃告警 2 条，无未解决事件；db-01 · /var/lib/pg 磁盘 86.4%，是唯一接近阈值的对象。"),
				wantPoint("今日新增事件 1 起（7 日均值 1.9）"),
				wantPoint("需关注：db-01 · /var/lib/pg 磁盘 86.4%（阈值 90%）"),
				wantPoint("待审批 3 单"),
			},
		},
		{
			name: "daily: a previous issue two days old compares with the previous period", template: "daily-health-brief", lang: "zh-CN",
			current:  dailyBrief(summaryToday, 2.0, 0.0, 0.0, nil, nil),
			previous: storedSnapshot(dailyBrief("2026-11-23T00:00:00Z", 4.0, 0.0, 0.0, nil, nil)),
			want:     []SummaryLine{wantHeadline("今日运行平稳：活跃告警 2 条（较上期 −2），无未解决事件。")},
		},
		{
			name: "daily: missing numbers drop their sentences", template: "daily-health-brief", lang: "zh-CN",
			current: dailyBrief(summaryToday, nil, 0.0, 0.0, nil, nil),
			want:    []SummaryLine{wantHeadline("今日运行平稳：无未解决事件。")},
		},
		{
			name: "daily: nothing observed writes nothing", template: "daily-health-brief", lang: "zh-CN",
			current: dailyBrief(summaryToday, nil, nil, nil, nil, nil),
			want:    nil,
		},
		{
			name: "daily: the only object near its threshold", template: "daily-health-brief", lang: "zh-CN",
			current: dailyBrief(summaryToday, 1.0, 0.0, 0.0, []summaryCategory{{"web-01 · /", 41.2}, {"db-01 · /var/lib/pg", 86.4}, {"app-01 · /data", 79.9}}, nil),
			want: []SummaryLine{
				wantHeadline("今日运行平稳：活跃告警 1 条，无未解决事件；db-01 · /var/lib/pg 磁盘 86.4%，是唯一接近阈值的对象。"),
				wantPoint("需关注：db-01 · /var/lib/pg 磁盘 86.4%（阈值 90%）"),
			},
		},
		{
			name: "daily: several objects near the threshold name the highest", template: "daily-health-brief", lang: "zh-CN",
			current: dailyBrief(summaryToday, 1.0, 0.0, 0.0, []summaryCategory{{"app-01 · /data", 81.5}, {"db-01 · /var/lib/pg", 88}}, nil),
			want: []SummaryLine{
				wantHeadline("今日运行平稳：活跃告警 1 条，无未解决事件；2 个对象磁盘超过 80%，最高为 db-01 · /var/lib/pg 88%。"),
				wantPoint("需关注：db-01 · /var/lib/pg 磁盘 88%（阈值 90%）"),
			},
		},
		{
			name: "daily: an object past the threshold needs attention", template: "daily-health-brief", lang: "zh-CN",
			current: dailyBrief(summaryToday, 1.0, 0.0, 0.0, []summaryCategory{{"db-01 · /var/lib/pg", 93.1}, {"app-01 · /data", 84}, {"web-01 · /", 41.2}}, nil),
			want: []SummaryLine{
				wantHeadline("今日需关注：活跃告警 1 条，无未解决事件；db-01 · /var/lib/pg 磁盘 93.1% 已超过阈值 90%。"),
				wantPoint("需关注：db-01 · /var/lib/pg 磁盘 93.1%（阈值 90%）"),
			},
		},
		{
			name: "daily: English", template: "daily-health-brief", lang: "en",
			current:  dailyBrief(summaryToday, 2.0, 0.0, 3.0, disk, week),
			previous: storedSnapshot(dailyBrief(summaryYesterday, 5.0, 0.0, 1.0, disk, week)),
			want: []SummaryLine{
				wantHeadline("Stable summaryToday: 2 active alerts (−3 vs summaryYesterday), no open incidents; db-01 · /var/lib/pg disk at 86.4%, the only object near its threshold."),
				wantPoint("1 new incident summaryToday (7-day average 1.9)"),
				wantPoint("Watch: db-01 · /var/lib/pg disk at 86.4% (threshold 90%)"),
				wantPoint("3 approvals pending (+2 vs summaryYesterday)"),
			},
		},
		{
			name: "daily: Traditional Chinese", template: "daily-health-brief", lang: "zh-TW",
			current:  dailyBrief(summaryToday, 2.0, 0.0, 3.0, disk, week),
			previous: storedSnapshot(dailyBrief(summaryYesterday, 5.0, 0.0, 1.0, disk, week)),
			want: []SummaryLine{
				wantHeadline("今日運行平穩：活躍告警 2 條（較昨日 −3），無未解決事件；db-01 · /var/lib/pg 磁碟 86.4%，是唯一接近閾值的對象。"),
				wantPoint("今日新增事件 1 起（7 日均值 1.9）"),
				wantPoint("需關注：db-01 · /var/lib/pg 磁碟 86.4%（閾值 90%）"),
				wantPoint("待審批 3 單（較昨日 +2）"),
			},
		},
		{
			name: "inspection: failures on one device, compared with the last run", template: "scheduled-inspection", lang: "zh-CN",
			current: inspection(summaryToday, 39, 0, 3, 0,
				row("node-2", "disk", "fail", "worse"), row("node-2", "memory", "fail", ""), row("node-2", "load", "fail", ""),
				row("node-1", "disk", "pass", "recovered"), row("node-3", "time", "pass", "recovered")),
			previous: storedSnapshot(inspection(summaryYesterday, 40, 0, 2, 0)),
			want: []SummaryLine{
				wantHeadline("本次巡检 42 项通过 39 项；3 项失败集中在 node-2，较上次恶化 1 项。"),
				wantPoint("通过率 92.9%（上次 95.2%）"),
				wantPoint("较上次恢复 2 项"),
			},
		},
		{
			name: "inspection: all passed on the first run", template: "scheduled-inspection", lang: "zh-CN",
			current: inspection(summaryToday, 42, 0, 0, 0),
			want: []SummaryLine{
				wantHeadline("本次巡检 42 项通过 42 项，无失败与警告。"),
				wantPoint("通过率 100%"),
			},
		},
		{
			name: "capacity: the object closest to its threshold", template: "capacity-forecast", lang: "zh-CN",
			current: summarySnapshot(summaryToday,
				summaryChart("top", "step:top", "%", summaryCategory{"db-01 · /var/lib/pg", 72}, summaryCategory{"app-01 · /data", 55}, summaryCategory{"web-01 · /", 40}),
				summaryChart("forecast", "step:forecast", "%", summaryCategory{"db-01 · /var/lib/pg", 100}, summaryCategory{"app-01 · /data", 60}, summaryCategory{"web-01 · /", 42})),
			want: []SummaryLine{
				wantHeadline("db-01 · /var/lib/pg 预计 9 天后达到 90%；其余 2 个对象 14 天内不会达到阈值。"),
				wantPoint("14 日内将越线 1 个"),
			},
		},
		{
			name: "security: fewer open high findings than last week", template: "security-posture", lang: "zh-CN",
			current: summarySnapshot(summaryToday, summaryStats("severity",
				summaryStat("step:security", "critical", "count", 0.0), summaryStat("step:security", "high", "count", 7.0),
				summaryStat("step:security", "fixed", "count", 5.0), summaryStat("step:security", "scanned", "count", 12.0))),
			previous: storedSnapshot(summarySnapshot(summaryLastWeek, summaryStats("severity",
				summaryStat("step:security", "critical", "count", 0.0), summaryStat("step:security", "high", "count", 9.0),
				summaryStat("step:security", "fixed", "count", 3.0), summaryStat("step:security", "scanned", "count", 12.0)))),
			want: []SummaryLine{
				wantHeadline("未处理高危 7 项（较上周 −2），无严重项；本周修复 5 项。"),
				wantPoint("本周已扫描 12 台主机"),
			},
		},
		{
			name: "monthly: one incident still makes a page", template: "monthly-ops-review", lang: "zh-CN",
			current: monthly(
				withPrevious(summaryStat("step:month", "incidents", "count", 1.0), 0),
				summaryStat("step:month", "recover_minutes", "min", 8.0),
				[]summaryCategory{{"checkout", 1}}, []summaryCategory{{"HighErrorRate", 3}},
				summaryTable("major", "step:month", 0),
				summaryTable("actions", "step:month_actions", 1, map[string]any{"text": "为错误率告警补充灰度检查", "owner": "", "status": "open", "incident": "checkout 错误率升高"})),
			want: []SummaryLine{
				wantHeadline("本期事件 1 起（上期 0 起），恢复用时 8 分钟；告警集中在规则 HighErrorRate（3 次）。"),
				wantPoint("问题最集中的服务：checkout（1 起）"),
				wantPoint("无 P1/P2 事件"),
				wantPoint("改进措施 1 项未完成"),
			},
		},
		{
			name: "monthly: repeated alerts concentrate on a few rules", template: "monthly-ops-review", lang: "zh-CN",
			current: monthly(
				withPrevious(summaryStat("step:month", "incidents", "count", 23.0), 31),
				withPrevious(summaryStat("step:month", "recover_minutes", "min", 14.0), 22),
				[]summaryCategory{{"checkout", 9}, {"payment", 6}, {"search", 2}},
				[]summaryCategory{{"A", 20}, {"B", 18}, {"C", 15}, {"D", 12}, {"E", 10}, {"F", 9}, {"G", 8}, {"H", 8}},
				summaryTable("major", "step:month", 2,
					map[string]any{"title": "支付超时", "severity": "P1"}, map[string]any{"title": "搜索不可用", "severity": "P2"}),
				summaryTable("actions", "step:month_actions", 3,
					map[string]any{"text": "a", "status": "open"}, map[string]any{"text": "b", "status": "done"}, map[string]any{"text": "c", "status": "done"})),
			want: []SummaryLine{
				wantHeadline("本期事件 23 起（上期 31 起），平均恢复 14 分钟（上期 22 分钟）；重复告警集中在 3 条规则。"),
				wantPoint("问题最集中的服务：checkout（9 起）"),
				wantPoint("P1/P2 事件 2 起"),
				wantPoint("改进措施 1 项未完成"),
			},
		},
		{
			name: "a template without rules writes nothing", template: "service-health", lang: "zh-CN",
			current: dailyBrief(summaryToday, 2.0, 0.0, 3.0, disk, week),
			want:    nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildRuleSummary(tc.template, tc.current, tc.previous, SummaryOptions{Language: tc.lang, Thresholds: summaryDisk})
			for i := range got {
				got[i].Refs = nil // compared in TestRuleSummaryRefs
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

func TestRuleSummaryRefs(t *testing.T) {
	t.Skip("TODO(codex)")
	current := dailyBrief(summaryToday, 2.0, 0.0, 3.0, []summaryCategory{{"db-01 · /var/lib/pg", 86.4}}, nil)
	got := BuildRuleSummary("daily-health-brief", current, nil, SummaryOptions{Language: "zh-CN", Thresholds: summaryDisk})
	if len(got) == 0 || !slices.Equal(got[0].Refs, []string{"step:activity", "step:waterline"}) {
		t.Fatalf("headline refs: %+v", got)
	}
	for _, line := range got[1:] {
		if line.Text == "待审批 3 单" && !slices.Equal(line.Refs, []string{"step:activity"}) {
			t.Errorf("approval point refs: %v", line.Refs)
		}
	}
}

func TestNearestThreshold(t *testing.T) {
	t.Skip("TODO(codex)")
	disk := summaryDisk["disk"]
	fact := func(object string, v float64) SummaryFact {
		return SummaryFact{Key: "waterline", Object: object, Value: v, Unit: "%", Ref: "step:waterline"}
	}
	for _, tc := range []struct {
		name    string
		objects []SummaryFact
		want    string
		warn    int
		ok      bool
	}{
		{"none", nil, "", 0, false},
		{"one near", []SummaryFact{fact("web-01 · /", 41.2), fact("db-01 · /var/lib/pg", 86.4), fact("app-01 · /data", 79.9)}, "db-01 · /var/lib/pg", 1, true},
		{"one past", []SummaryFact{fact("db-01 · /var/lib/pg", 86.4), fact("db-02 · /var/lib/pg", 91)}, "db-02 · /var/lib/pg", 2, true},
		{"ties keep the first name", []SummaryFact{fact("b", 50), fact("a", 50)}, "a", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warn, ok := nearestThreshold(tc.objects, disk)
			if ok != tc.ok || got.Object != tc.want || warn != tc.warn {
				t.Errorf("got %q warn=%d ok=%v, want %q warn=%d ok=%v", got.Object, warn, ok, tc.want, tc.warn, tc.ok)
			}
		})
	}
	if _, _, ok := nearestThreshold([]SummaryFact{fact("a", 99)}, SummaryThreshold{}); ok {
		t.Error("no threshold must not name an object")
	}
}

func TestApplyRuleSummary(t *testing.T) {
	t.Skip("TODO(codex)")
	lines := []SummaryLine{
		{Role: SummaryRoleHeadline, Text: "本次巡检 42 项通过 42 项，无失败与警告。", Refs: []string{"inspection_run:7", "not:in-snapshot"}},
		{Role: SummaryRolePoint, Text: "通过率 100%", Refs: []string{"inspection_run:7"}},
		{Role: SummaryRolePoint, Text: "{{evil}} 设备", Refs: []string{"inspection_run:7"}},
	}
	s := Snapshot{Header: ResolvedHeader{SummaryKey: "pages.inspection.all_passed"}, Sources: []Source{{Ref: "inspection_run:7", Kind: "inspection_run", MinRole: "viewer"}}}
	ApplyRuleSummary(&s, lines)
	if s.Header.Summary != lines[0].Text || s.Header.SummaryKey != "" {
		t.Fatalf("summary not applied: %+v", s.Header)
	}
	if !slices.Equal(s.Header.Refs, []string{"inspection_run:7"}) {
		t.Errorf("header refs %v: only snapshot sources may gate the header", s.Header.Refs)
	}
	if len(s.Header.Points) != 2 || s.Header.Points[0] != "通过率 100%" || s.Header.Points[1] != "｛｛evil｝｝ 设备" {
		t.Errorf("points %q", s.Header.Points)
	}

	authored := Snapshot{Header: ResolvedHeader{Summary: "助手写的结论"}}
	ApplyRuleSummary(&authored, lines)
	if authored.Header.Summary != "助手写的结论" || len(authored.Header.Points) != 0 {
		t.Errorf("authored summary was overwritten: %+v", authored.Header)
	}
}

func TestRuleSummaryTemplates(t *testing.T) {
	t.Skip("TODO(codex)")
	for key, want := range map[string]bool{
		"daily-health-brief": true, "scheduled-inspection": true, "capacity-forecast": true, "security-posture": true,
		"monthly-ops-review": true, "capacity-waterline": true, "service-health": false, "rca-investigation": false,
	} {
		if got := RuleSummaryTemplate(key); got != want {
			t.Errorf("%s: %v, want %v", key, got, want)
		}
	}
}

// The monthly template must render from the brief_month* tools even when the environment has
// had a single incident: no detection sample, no investigation review, no repeated rule.
func TestMonthlyOpsReviewResolvesWithOneIncident(t *testing.T) {
	t.Skip("TODO(codex)")
	var trend []string
	for day := 0; day < 30; day++ {
		for _, severity := range []string{"P1", "P2", "P3", "P4"} {
			value := 0
			if day == 29 && severity == "P3" {
				value = 1
			}
			trend = append(trend, fmt.Sprintf(`{"label":"%s","series":"%s","value":%d,"unit":"count"}`, fmt.Sprintf("D%02d", day+1), severity, value))
		}
	}
	window := `"window":{"start":"2026-10-26T16:00:00Z","end":"2026-11-25T16:00:00Z"}`
	month := `{` + window + `,"incidents":1,"previous_incidents":0,"recover_minutes":8,"previous_recover_minutes":null,
		"detect_minutes":null,"previous_detect_minutes":null,"adoption_pct":null,"previous_adoption_pct":null,
		"categories":[` + joinJSON(trend) + `],"rows":[],"total":0}`
	sources := map[string]Source{
		"step:month":          {Ref: "step:month", Kind: "brief_month", MinRole: "viewer", Result: json.RawMessage(month)},
		"step:month_services": {Ref: "step:month_services", Kind: "brief_month_services", MinRole: "viewer", Result: json.RawMessage(`{` + window + `,"categories":[{"label":"checkout","value":1,"unit":"count"}]}`)},
		"step:month_rules":    {Ref: "step:month_rules", Kind: "brief_month_rules", MinRole: "viewer", Result: json.RawMessage(`{` + window + `,"categories":[]}`)},
		"step:month_actions":  {Ref: "step:month_actions", Kind: "brief_month_actions", MinRole: "viewer", Result: json.RawMessage(`{` + window + `,"rows":[{"text":"为错误率告警补充灰度检查","owner":"","status":"open","incident":"checkout 错误率升高"}],"total":1}`)},
	}
	bind := func(ref, pick string) TemplateBinding { return TemplateBinding{Ref: ref, Pick: pick} }
	tpl, ok := Template("monthly-ops-review")
	if !ok || tpl.Category != TemplateCategoryPeriodic {
		t.Fatalf("template: %+v", tpl)
	}
	doc, _, _, issues := ExpandWorkflowTemplate(tpl, map[string]TemplateBinding{
		"incidents": bind("step:month", "incidents"), "detect": bind("step:month", "detect_minutes"),
		"recover": bind("step:month", "recover_minutes"), "adoption": bind("step:month", "adoption_pct"),
		"trend": bind("step:month", "categories"), "services": bind("step:month_services", "categories"),
		"rules": bind("step:month_rules", "categories"), "major": bind("step:month", "rows"),
		"actions": bind("step:month_actions", "rows"),
	}, sources)
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	snapshot, err := Resolve(doc, "zh-CN", sources)
	if err != nil {
		t.Fatal(err)
	}
	blocks := map[string]ResolvedBlock{}
	for _, b := range snapshot.Blocks {
		blocks[b.Key] = b
	}
	for _, key := range []string{"metrics", "trend", "services", "actions"} {
		if blocks[key].State != "ok" {
			t.Errorf("block %s: %+v", key, blocks[key])
		}
	}
	items, _ := record(blocks["metrics"].Data)["items"].([]ResolvedField)
	if len(items) != 4 || items[0].Pick != "incidents" || items[0].Compare == nil || items[0].Compare.Kind != "previous" || items[0].Compare.Value != 0 {
		t.Errorf("incident KPI must compare with the previous period: %+v", items)
	}
	if len(items) == 4 && (items[1].State != "missing" || items[2].State != "ok" || items[2].Unit != "min") {
		t.Errorf("detection must show as missing and recovery in minutes: %+v", items)
	}
	labels := map[string]bool{}
	for _, row := range list(record(blocks["trend"].Data)["categories"]) {
		labels[str(record(row)["label"])] = true
	}
	if categories, ok := record(blocks["trend"].Data)["categories"].([]map[string]any); ok {
		for _, row := range categories {
			labels[str(row["label"])] = true
		}
	}
	if len(labels) != 30 {
		t.Errorf("trend keeps all 30 days, got %d", len(labels))
	}
	if snapshot.Header.Period == nil || snapshot.Header.Period.Start != "2026-10-26T16:00:00Z" {
		t.Errorf("period from the tool window: %+v", snapshot.Header.Period)
	}
	lines := BuildRuleSummary(tpl.Key, snapshot, nil, SummaryOptions{Language: "zh-CN"})
	if len(lines) == 0 || !reflect.DeepEqual(lines[0], SummaryLine{Role: SummaryRoleHeadline, Text: "本期事件 1 起（上期 0 起），恢复用时 8 分钟。", Refs: []string{"step:month"}}) {
		t.Errorf("summary from the resolved page: %+v", lines)
	}
}

func joinJSON(items []string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += ","
		}
		out += item
	}
	return out
}
