package investigate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/topology"
)

func TestOpeningTransportPrefetch(t *testing.T) {
	target := topology.TCPSampleTarget{Host: "app-host", Remote: "192.0.2.10:3307", Path: "api → proxy"}
	backend := topology.TCPSampleTarget{Host: "proxy-host", Remote: "192.0.2.11:3306", Path: "proxy → db"}
	for _, tc := range []struct {
		name, title, query, status string
		targets                    []topology.TCPSampleTarget
		lookup, calls              int
		want                       []string
	}{
		{"latency metric and proxy", "服务请求异常", "histogram_quantile(0.99, traces_spanmetrics_latency_bucket) > 2", incidents.StatusFiring,
			[]topology.TCPSampleTarget{target, target, backend, {Host: "app-host", LocalPort: 6380, Path: "api → cache"}, {Host: "app-host", Remote: "192.0.2.13:443"}}, 1, 3,
			[]string{"[E1]", "api → proxy", "[E2]", "proxy → db", "故障前同链路中位数 0.3 ms，差值 299.7 ms", "目标 RTT 增量达到阈值", "[E3]", "没有匹配"}},
		{"latency title and acknowledged", "响应时间升高", "", incidents.StatusAcknowledged, []topology.TCPSampleTarget{target}, 1, 1, []string{"api → proxy", "最小 RTT 高约 2 ms", "同机对照不足 3 条", "未见传输层 RTT 增量"}},
		{"unrelated rule", "请求错误率升高", "traces_spanmetrics_calls_total > 10", incidents.StatusFiring, []topology.TCPSampleTarget{target}, 0, 0, []string{"缺口", "未识别为延迟类"}},
		{"no downstream", "P99 升高", "", incidents.StatusFiring, nil, 1, 0, []string{"缺口", "没有可取样的出向下游"}},
		{"resolved", "请求延迟升高", "", incidents.StatusResolved, []topology.TCPSampleTarget{target}, 0, 0, []string{"缺口", "事件已恢复"}},
		{"edge offline", "请求延迟升高", "", incidents.StatusFiring,
			[]topology.TCPSampleTarget{{Host: "offline", Remote: "192.0.2.33:3306", Path: "api → db"}}, 1, 1, []string{"缺口", "Edge 不在线"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inc := incidents.Incident{Service: "api", Rule: "SiteDefinedRule", Title: tc.title, Status: tc.status}
			before := time.Date(2026, 11, 25, 6, 10, 0, 0, time.UTC)
			var lookups int
			type arguments struct {
				Skill, Tool, Host string
				Args              struct {
					Port      int
					Direction string
					RemoteIP  string `json:"remote_ip"`
				}
			}
			var calls []arguments
			m := &Module{}
			m.SetTransportCheck(func(context.Context, incidents.Incident) ([]topology.TCPSampleTarget, error) {
				lookups++
				return tc.targets, nil
			}, func(_ context.Context, target topology.TCPSampleTarget, cutoff time.Time) (uint32, error) {
				if !cutoff.Equal(before) {
					t.Fatalf("baseline cutoff = %v, want %v", cutoff, before)
				}
				if target.Host == backend.Host && target.Remote == backend.Remote {
					return 300, nil
				}
				return 0, nil
			}, func(_ context.Context, _ auth.User, raw json.RawMessage) (edgeproto.SkillToolResult, error) {
				var call arguments
				if err := json.Unmarshal(raw, &call); err != nil {
					return edgeproto.SkillToolResult{}, err
				}
				calls = append(calls, call)
				if call.Host == "offline" {
					return edgeproto.SkillToolResult{}, &agent.UserError{Message: "Edge 不在线"}
				}
				output := `{"source":"ss","status":"ok","matched":4,"threshold_ms":20,"rtt_ms":77,"rtt_minus_min_ms":2,"host_baseline_rtt_ms":null,"rtt_minus_host_ms":null,"elevated":false,"basis":"min_rtt"}`
				switch call.Args.Port {
				case 3306:
					output = `{"source":"ss","status":"no_link_baseline","matched":4,"threshold_ms":20,"rtt_ms":300,"rtt_minus_min_ms":0,"host_baseline_rtt_ms":2,"rtt_minus_host_ms":298,"elevated":null,"basis":null}`
				case 6380:
					output = `{"source":"ss","status":"no_connections","matched":0}`
				}
				return edgeproto.SkillToolResult{Output: output}, nil
			})

			req := NewRequest(Setup{Incident: inc, TCPPrefetch: m.transportPrefetch(t.Context(), inc, tc.query, before)})
			model := llmtest.NewFunc(func(_ int, _ llm.Request) llmtest.Step { return gapsOnly("api") })
			req.Model = model
			engine := agent.NewMemory(nil)
			if _, err := engine.Run(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			first := model.Requests()[0]
			for _, tool := range first.Tools {
				if tool.Name == TransportCheckName {
					t.Fatal("the transport prefetch leaked into the model's tools")
				}
			}
			if lookups != tc.lookup || len(calls) != tc.calls {
				t.Fatalf("topology lookups = %d, script calls = %+v", lookups, calls)
			}
			for _, call := range calls {
				if call.Skill != "service-latency" || call.Tool != TransportCheckName {
					t.Fatalf("unexpected script: %+v", call)
				}
			}
			if tc.calls == 3 && (calls[0].Host != "app-host" || calls[0].Args.Port != 3307 || calls[0].Args.Direction != "client" ||
				calls[1].Host != "proxy-host" || calls[1].Args.Port != 3306 || calls[1].Args.RemoteIP != "192.0.2.11" ||
				calls[2].Args.Direction != "server" || calls[2].Args.Port != 6380) {
				t.Fatalf("wrong transport legs: %+v", calls)
			}
			prompt := allText(first)
			for _, want := range tc.want {
				if !strings.Contains(prompt, want) {
					t.Fatalf("first message lacks %q: %s", want, prompt)
				}
			}
		})
	}
}

func TestTransportConclusionUsesLinkEvidence(t *testing.T) {
	const fixed = `{"source":"ss","status":"no_link_baseline","matched":1,"threshold_ms":20,"rtt_ms":75,"rtt_minus_min_ms":0,"host_baseline_rtt_ms":2,"rtt_minus_host_ms":73,"elevated":null,"basis":null}`
	gap := transportConclusion("a → b", edgeproto.SkillToolResult{Output: fixed}, 0)
	if gap.Observation != agent.ObservationNoData || !strings.Contains(gap.Conclusion, "缺少目标链路基线，跨对端差值仅作旁证（目标 RTT 75 ms，同机其他连接中位 2 ms）") ||
		strings.Contains(gap.Conclusion, "升高") || strings.Contains(gap.Conclusion, "正常") {
		t.Fatalf("fixed target RTT became a verdict: %+v", gap)
	}

	out := transportConclusion("a → b", edgeproto.SkillToolResult{
		Output: `{"source":"ss","status":"no_link_baseline","matched":1,"threshold_ms":20,"rtt_ms":300,"rtt_minus_min_ms":0,"host_baseline_rtt_ms":2,"rtt_minus_host_ms":298,"elevated":null,"basis":null}`,
	}, 300)
	var data struct {
		Status   string  `json:"status"`
		Basis    string  `json:"basis"`
		Delta    float64 `json:"rtt_minus_link_history_ms"`
		Elevated *bool   `json:"elevated"`
	}
	if err := json.Unmarshal([]byte(out.Content), &data); err != nil || out.Observation != "" ||
		data.Status != "ok" || data.Basis != "link_history" || data.Delta != 299.7 || data.Elevated == nil || !*data.Elevated ||
		!strings.Contains(out.Conclusion, "故障前同链路中位数 0.3 ms，差值 299.7 ms") || !strings.Contains(out.Conclusion, "仅作旁证") {
		t.Fatalf("transportConclusion = %+v", out)
	}
}

func TestTransportBaselinePrecedesReopenedEpisodeAndRuleHold(t *testing.T) {
	first := time.Date(2026, 11, 25, 5, 0, 0, 0, time.UTC)
	reopened := first.Add(time.Hour)
	inc := incidents.Incident{ID: 8, StartedAt: first}
	detail := incidentDetail{Incident: inc,
		Timeline: []incidents.TimelineEntry{{Kind: "system", Code: incidents.TimelineReopened, At: reopened.Add(time.Minute)}},
		Group:    &incidents.Group{Members: []incidents.GroupMember{{Incident: inc, EpisodeStartedAt: &reopened}}},
	}
	if got := transportBaselineBefore(detail, 2*time.Minute); !got.Equal(reopened.Add(-2 * time.Minute)) {
		t.Fatalf("cutoff = %v", got)
	}
	detail.Group = nil
	if got := transportBaselineBefore(detail, 0); !got.IsZero() {
		t.Fatalf("webhook receive time used as the fault start: %v", got)
	}
}

func TestTransportResultWithoutObservation(t *testing.T) {
	for _, tc := range []struct {
		reply edgeproto.SkillToolResult
		want  string
	}{
		{edgeproto.SkillToolResult{Output: `not JSON`}, "JSON"},
		{edgeproto.SkillToolResult{Output: `{"source":"proc","status":"rtt_unavailable","matched":4}`}, "最多匹配 4 条"},
		{edgeproto.SkillToolResult{Output: `{"source":"ss","status":"ok","matched":1,"threshold_ms":20,"rtt_ms":75,"rtt_minus_host_ms":73,"elevated":true,"basis":"host"}`}, "缺少可用于判定的字段"},
		{edgeproto.SkillToolResult{TimedOut: true}, "超时"},
	} {
		out := transportConclusion("a → b", tc.reply, 0)
		if out.Observation != agent.ObservationNoData || !strings.Contains(out.Conclusion, tc.want) {
			t.Errorf("transportConclusion(%+v) = %+v, want gap containing %q", tc.reply, out, tc.want)
		}
	}
}

func TestOpeningCountsThisEpisodesNewFirings(t *testing.T) {
	start := time.Date(2026, 11, 25, 6, 10, 0, 0, time.UTC)
	inc := incidents.Incident{ID: 8, StartedAt: start, AlertCount: 4, FiringCount: 1}
	next := start.Add(time.Hour)
	history := []incidents.TimelineEntry{
		{Kind: "system", Code: incidents.TimelineReopened, At: next},
		{Kind: "alert", Code: incidents.TimelineAlertFired, At: next, Text: "本轮异常"},
		{Kind: "alert", Code: incidents.TimelineAlertRecovered, At: start.Add(time.Minute)},
		{Kind: "alert", Code: incidents.TimelineAlertFired, At: start, Text: "此前异常"},
	}
	for _, tc := range []struct {
		name   string
		detail incidentDetail
	}{
		{"same incident reopened", incidentDetail{Incident: inc, Timeline: history}},
		{"new incident beyond the fusion window", incidentDetail{Incident: incidents.Incident{ID: 9, StartedAt: next, AlertCount: 1, FiringCount: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.detail
			flap := incidents.Flapping{Flapping: true, Count: 4, TypicalSeconds: 60}
			related := alertViewOf(incidents.ConcurrentItem{Incident: d.Incident, EpisodeStart: next, Episodes: 4, Flapping: flap}, time.UTC)
			member := memberLine(&incidents.Group{}, incidents.GroupMember{Incident: d.Incident, Flapping: flap}, time.UTC)
			prompt := incidentMessage(d, time.UTC)
			if !strings.Contains(prompt, "本轮告警新触发次数：1") || strings.Contains(prompt, "此前异常") ||
				strings.Contains(related.Flapping, "触发 4 次") || strings.Contains(member, "触发 4 次") {
				t.Fatalf("current episode or history leaked: %s\n%+v\n%s", prompt, related, member)
			}
		})
	}
}

func TestOpeningOverviewIsAnchoredToTheIncident(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 13, h, m, 0, 0, loc) }
	resolved := at(10, 15)
	tools := []agent.Tool{{Name: "log_overview"}, {Name: "get_rca_candidates"}}
	cases := []struct {
		name       string
		inc        incidents.Incident
		now        time.Time
		start, end string
	}{
		{"still firing: up to now", incidents.Incident{Service: "order-api", StartedAt: at(10, 0)}, at(10, 3),
			"2026-11-13T09:55:00+08:00", "2026-11-13T10:03:00+08:00"},
		{"looked into three hours after it recovered: the incident's own time, not the last hour",
			incidents.Incident{Service: "order-api", StartedAt: at(10, 0), ResolvedAt: &resolved}, at(13, 0),
			"2026-11-13T09:55:00+08:00", "2026-11-13T10:15:00+08:00"},
		{"open for hours: the first hour, where it began", incidents.Incident{Service: "order-api", StartedAt: at(10, 0)}, at(15, 0),
			"2026-11-13T09:55:00+08:00", "2026-11-13T11:00:00+08:00"},
	}
	for _, c := range cases {
		got := opening(c.inc, c.inc.StartedAt, 0, tools, c.now, loc)
		if len(got) != 2 || got[0].Name != "log_overview" || got[1].Name != "get_rca_candidates" {
			t.Fatalf("%s: prefetch %+v", c.name, got)
		}
		var args map[string]string
		_ = json.Unmarshal(got[0].Arguments, &args)
		if args["start"] != c.start || args["end"] != c.end || args["service"] != "order-api" {
			t.Errorf("%s: %v", c.name, args)
		}
	}
	// Without the tool in the run nothing is prefetched; without a service every service is in scope.
	if got := opening(cases[0].inc, cases[0].inc.StartedAt, 0, nil, cases[0].now, loc); got != nil {
		t.Errorf("prefetch without the tool: %+v", got)
	}
	var args map[string]string
	_ = json.Unmarshal(opening(incidents.Incident{StartedAt: at(10, 0)}, at(10, 0), 0, tools, at(10, 3), loc)[0].Arguments, &args)
	if args["selector"] != `{service_name=~".+"}` || args["service"] != "" {
		t.Errorf("no service: %v", args)
	}
	// A machine's alert names its scrape job, not a service that logs: every service is in scope.
	host := incidents.Incident{Service: "node", ObjectKind: incidents.ObjectHost, Object: "hadoop101", StartedAt: at(10, 0)}
	args = nil
	_ = json.Unmarshal(opening(host, at(10, 0), 0, tools, at(10, 3), loc)[0].Arguments, &args)
	if args["selector"] != `{service_name=~".+"}` || args["service"] != "" {
		t.Errorf("host: %v", args)
	}
}

func TestOpeningUsesServiceScope(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	began := time.Date(2026, 11, 13, 10, 0, 0, 0, loc)
	tools := []agent.Tool{{Name: "log_overview"}, {Name: "get_rca_candidates"}}
	inc := incidents.Incident{Service: "order-api", StartedAt: began}
	plain := opening(inc, began, 0, tools, began.Add(3*time.Minute), loc)
	const original = `{"alert_at":"2026-11-13T10:00:00+08:00","end":"2026-11-13T10:03:00+08:00","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if len(plain) != 2 || plain[1].Name != "get_rca_candidates" || string(plain[1].Arguments) != original {
		t.Fatalf("unscoped prefetch = %+v, want original arguments %s", plain, original)
	}
	const originalLogs = `{"end":"2026-11-13T10:03:00+08:00","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if plain[0].Name != "log_overview" || string(plain[0].Arguments) != originalLogs {
		t.Fatalf("unscoped logs = %+v, want original arguments %s", plain[0], originalLogs)
	}
	inc.Labels = map[string]string{"service_namespace": " shop ", "deployment_environment": "prod", "namespace": "k8s"}
	scoped := opening(inc, began, 0, tools, began.Add(3*time.Minute), loc)
	const want = `{"alert_at":"2026-11-13T10:00:00+08:00","end":"2026-11-13T10:03:00+08:00","environment":"prod","namespace":"shop","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if len(scoped) != 2 || scoped[1].Name != "get_rca_candidates" || string(scoped[1].Arguments) != want {
		t.Fatalf("scoped prefetch = %+v, want arguments %s", scoped, want)
	}
	const wantLogs = `{"end":"2026-11-13T10:03:00+08:00","environment":"prod","service":"order-api","start":"2026-11-13T09:55:00+08:00"}`
	if scoped[0].Name != "log_overview" || string(scoped[0].Arguments) != wantLogs {
		t.Errorf("scoped logs = %+v, want arguments %s", scoped[0], wantLogs)
	}
	inc.ObjectKind = incidents.ObjectHost
	host := opening(inc, began, 0, tools, began.Add(3*time.Minute), loc)
	const hostLogs = `{"end":"2026-11-13T10:03:00+08:00","selector":"{service_name=~\".+\"}","start":"2026-11-13T09:55:00+08:00"}`
	if len(host) == 0 || host[0].Name != "log_overview" || string(host[0].Arguments) != hostLogs {
		t.Errorf("host logs = %+v, want original selector arguments %s", host, hostLogs)
	}
}

// A reopened incident is looked at from its latest reopening: the window, and the alert time the
// candidates are ranked against (whose baseline is the hour before it). One never reopened keeps its start.
func TestOpeningFollowsTheLatestReopening(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 13, h, m, 0, 0, loc) }
	inc := incidents.Incident{Service: "order-api", StartedAt: at(10, 0)}
	timeline := []incidents.TimelineEntry{
		{Kind: "alert", At: at(10, 0), Code: incidents.TimelineAlertCreated, Params: map[string]any{"alert": "ServiceHighErrorRate"}},
		{Kind: "system", At: at(10, 5), Code: incidents.TimelineAutoResolved},
		{Kind: "system", At: at(11, 0), Code: incidents.TimelineReopened},
		{Kind: "system", At: at(11, 10), Code: incidents.TimelineAutoResolved},
		{Kind: "system", At: at(12, 0), Code: incidents.TimelineReopened},
		{Kind: "human", At: at(12, 30), Text: "告警再次触发，事件重开"}, // a person's note, not the platform's line
	}
	if got := anchor(inc, timeline); !got.Equal(at(12, 0)) {
		t.Fatalf("anchor = %v", got)
	}
	if got := anchor(inc, timeline[:2]); !got.Equal(at(10, 0)) {
		t.Fatalf("never reopened: anchor = %v", got)
	}
	tools := []agent.Tool{{Name: "log_overview"}, {Name: "get_rca_candidates"}}
	got := opening(inc, anchor(inc, timeline), 0, tools, at(12, 4), loc)
	var args map[string]string
	_ = json.Unmarshal(got[1].Arguments, &args)
	if args["start"] != "2026-11-13T11:55:00+08:00" || args["end"] != "2026-11-13T12:04:00+08:00" || args["alert_at"] != "2026-11-13T12:00:00+08:00" {
		t.Errorf("reopened: %v", args)
	}
}

// The window starts before the incident by as long as its rule waits before firing, on top of the
// lead: the fault began that much earlier (drill F-02: the flag file was written two minutes before
// the incident began, under a rule that waits a minute; F-04's rule waits ten). At most half an hour.
func TestOpeningLeadCoversTheRuleWait(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	began := time.Date(2026, 11, 20, 2, 39, 37, 0, loc)
	tools := []agent.Tool{{Name: "log_overview"}}
	for wait, start := range map[time.Duration]string{
		time.Minute:      "2026-11-20T02:33:37+08:00",
		10 * time.Minute: "2026-11-20T02:24:37+08:00",
		time.Hour:        "2026-11-20T02:09:37+08:00",
	} {
		var args map[string]string
		_ = json.Unmarshal(opening(incidents.Incident{Service: "frontend-proxy", StartedAt: began}, began, wait, tools, began.Add(5*time.Minute), loc)[0].Arguments, &args)
		if args["start"] != start {
			t.Errorf("rule waits %s: window starts %s, want %s", wait, args["start"], start)
		}
	}
}
