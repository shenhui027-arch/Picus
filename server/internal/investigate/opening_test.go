package investigate

import (
	"context"
	"encoding/json"
	"slices"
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
	target := topology.TCPSampleTarget{
		Host: "app-host", HostName: "caller", Remote: "192.0.2.10:3307", Path: "api → proxy",
		Reason: "调用端 Edge 观测到出向 TCP 端点",
	}
	backend := topology.TCPSampleTarget{Host: "proxy-host", Remote: "192.0.2.11:3306", Path: "proxy → db"}
	for _, tc := range []struct {
		name, title, query, status string
		targets                    []topology.TCPSampleTarget
		lookup, calls              int
		want                       []string
	}{
		{"latency metric and proxy", "服务请求异常", "histogram_quantile(0.99, traces_spanmetrics_latency_bucket) > 2", incidents.StatusFiring,
			[]topology.TCPSampleTarget{target, target, backend, {Host: "app-host", LocalPort: 6380, Path: "api → cache"}, {Host: "app-host", Remote: "192.0.2.13:443"}}, 1, 3,
			[]string{"[E1]", "api → proxy（caller，客户端，192.0.2.10:3307，调用端 Edge 观测到出向 TCP 端点）", "历史不足", "[E2]", "proxy → db", "故障窗内 RTT 持续升高", "基线中位 0.300 ms", "同机其他连接 RTT 中位 2.000 ms（旁证）", "[E3]", "没有匹配"}},
		{"latency title and acknowledged", "响应时间升高", "", incidents.StatusAcknowledged, []topology.TCPSampleTarget{target}, 1, 1, []string{"api → proxy", "历史不足", "当场采样 RTT 中位 77.000 ms", "连接最小 RTT 的中位数 75.000 ms"}},
		{"unrelated rule", "请求错误率升高", "traces_spanmetrics_calls_total > 10", incidents.StatusFiring, []topology.TCPSampleTarget{target}, 0, 0, []string{"缺口", "未识别为延迟类"}},
		{"no downstream", "P99 升高", "", incidents.StatusFiring, nil, 1, 0, []string{"缺口", "没有下游依赖"}},
		{"resolved", "请求延迟升高", "", incidents.StatusResolved, []topology.TCPSampleTarget{target}, 0, 0, []string{"缺口", "事件已恢复"}},
		{"edge offline", "请求延迟升高", "", incidents.StatusFiring,
			[]topology.TCPSampleTarget{{Host: "offline", Remote: "192.0.2.33:3306", Path: "api → db"}}, 1, 1, []string{"缺口", "Edge 不在线"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inc := incidents.Incident{Service: "api", Rule: "SiteDefinedRule", Title: tc.title, Status: tc.status}
			before := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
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
				if tc.targets == nil {
					return nil, topology.TCPSampleGap("拓扑中没有下游依赖")
				}
				return tc.targets, nil
			}, func(_ context.Context, target topology.TCPSampleTarget, faultStart, until time.Time) ([]topology.TCPRTTSample, error) {
				if !faultStart.Equal(before) || !until.After(faultStart) {
					t.Fatalf("history window = %v–%v, want fault start %v", faultStart, until, before)
				}
				if target.Host == backend.Host && target.Remote == backend.Remote {
					return transportHistoryFixture(before, 60, 300, slices.Repeat([]uint32{300000}, 10)), nil
				}
				return nil, nil
			}, func(_ context.Context, _ auth.User, raw json.RawMessage) (edgeproto.SkillToolResult, error) {
				var call arguments
				if err := json.Unmarshal(raw, &call); err != nil {
					return edgeproto.SkillToolResult{}, err
				}
				calls = append(calls, call)
				if call.Host == "offline" {
					return edgeproto.SkillToolResult{}, &agent.UserError{Message: "Edge 不在线"}
				}
				output := `{"source":"ss","status":"ok","matched":4,"rtt_ms":77,"min_rtt_ms":75,"host_baseline_rtt_ms":null}`
				switch call.Args.Port {
				case 3306:
					output = `{"source":"ss","status":"ok","matched":4,"rtt_ms":300,"min_rtt_ms":300,"host_baseline_rtt_ms":2,"rtt_minus_host_ms":298}`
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

func transportHistoryFixture(fault time.Time, baselineMinutes int, baselineRTT uint32, faultRTT []uint32) []topology.TCPRTTSample {
	var history []topology.TCPRTTSample
	for i := -baselineMinutes; i < 0; i++ {
		at := fault.Add(time.Duration(i) * time.Minute)
		history = append(history, topology.TCPRTTSample{Bucket: at, ObservedAt: at, RTTUS: baselineRTT})
	}
	for i, rtt := range faultRTT {
		if rtt > 0 {
			at := fault.Add(time.Duration(i) * time.Minute)
			history = append(history, topology.TCPRTTSample{Bucket: at, ObservedAt: at, RTTUS: rtt})
		}
	}
	return history
}

func TestF07ContainerTransportWithSubminuteRTTHistory(t *testing.T) {
	fault := time.Now().UTC().Truncate(time.Minute).Add(-4 * time.Minute)
	container := strings.Repeat("a", 64)
	const endpoint = "192.168.10.100:3307"
	const callerIP = "192.168.10.102"
	var history []topology.TCPRTTSample
	// The proxy sees the short connections at :20 and :40 each minute, between topology polls.
	// It can supply RTT history even when the caller's separate namespace is inaccessible.
	for minute := -60; minute < 4; minute++ {
		at := fault.Add(time.Duration(minute) * time.Minute)
		rtt := uint32(3000 + (minute+60)%3*100)
		if minute >= 0 {
			rtt = 80000
		}
		history = append(history, topology.TCPRTTSample{Bucket: at, ObservedAt: at.Add(40 * time.Second), RTTUS: rtt})
	}
	m := &Module{
		tcpHistory: func(_ context.Context, target topology.TCPSampleTarget, _, _ time.Time) ([]topology.TCPRTTSample, error) {
			if target.LocalPort == 3307 && target.PeerIP == callerIP && !target.PeerUnverified {
				return history, nil
			}
			return nil, nil
		},
		tcpContainer: func(_ context.Context, target topology.TCPSampleTarget) (edgeproto.TCPInfoSnapshot, error) {
			if target.Container != container || target.Remote != endpoint {
				t.Fatalf("snapshot target = %+v", target)
			}
			return edgeproto.TCPInfoSnapshot{Container: container, Matched: 1, RTTUnavailable: "当前没有切换网络命名空间的权限"}, nil
		},
	}
	for _, sample := range []transportSample{
		{Host: "device:2", Container: container, Path: "ruoyi → haproxy", Port: 3307, Direction: "client", RemoteIP: "192.168.10.100"},
		{Host: "device:1", Path: "ruoyi → haproxy", Port: 3307, Direction: "server", RemoteIP: callerIP},
		{Host: "device:1", Path: "haproxy → mysql", Port: 3306, Direction: "client", RemoteIP: "192.168.10.103"},
	} {
		got := m.runTransportCheck(t.Context(), auth.User{}, incidents.Incident{}, sample, fault)
		if sample.Container != "" {
			if !strings.Contains(got.Conclusion, "容器内匹配 1 条 TCP 连接，RTT 缺失") {
				t.Fatalf("F-07 caller evidence = %s", got.Conclusion)
			}
		} else if sample.Direction == "server" {
			if !strings.Contains(got.Conclusion, "故障窗内 RTT 持续升高") || !strings.Contains(got.Conclusion, `"basis":"link_history"`) {
				t.Fatalf("F-07 proxy verdict = %s", got.Conclusion)
			}
		} else if got.Observation != agent.ObservationNoData {
			t.Fatalf("F-07 leg without history = %+v", got)
		}
	}
}

func TestOpeningServerRTTEvidenceMatchesPeer(t *testing.T) {
	const peer = "192.0.2.44"
	for _, tc := range []struct {
		name, peer, basis string
		unverified        bool
		faultRTT          uint32
		elevated          any
		want              []string
	}{
		{"connection composition changes", peer, "link_history", false, 75000, false,
			[]string{"已核实对端 IP " + peer, "未见 RTT 持续升高", "基线中位 75.000 ms", "故障期峰值 75.000 ms"}},
		{"verified peer gets slower", peer, "link_history", false, 105000, true,
			[]string{"已核实对端 IP " + peer, "故障窗内 RTT 持续升高", "基线中位 75.000 ms", "升高段峰值 105.000 ms"}},
		{"unknown peer", "", "port_aggregate", false, 75000, nil,
			[]string{"端口聚合", "仅作旁证", "故障前 4.000 ms，故障期 75.000 ms"}},
		{"peer inferred from the caller host", peer, "port_aggregate", true, 75000, nil,
			[]string{"候选对端 IP " + peer, "端口聚合", "仅作旁证", "故障前 4.000 ms，故障期 75.000 ms"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inc := incidents.Incident{Service: "api", Title: "请求延迟", Status: incidents.StatusFiring}
			fault := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
			target := topology.TCPSampleTarget{
				Host: "device:1", LocalPort: 3306, PeerIP: tc.peer, PeerUnverified: tc.unverified, Path: "proxy → db",
			}
			var queried topology.TCPSampleTarget
			var scriptArgs transportSample
			m := &Module{}
			m.SetTransportCheck(func(context.Context, incidents.Incident) ([]topology.TCPSampleTarget, error) {
				return []topology.TCPSampleTarget{target}, nil
			}, func(_ context.Context, got topology.TCPSampleTarget, faultStart, until time.Time) ([]topology.TCPRTTSample, error) {
				queried = got
				minutes := int(until.Sub(faultStart) / time.Minute)
				if got.PeerIP == peer && !got.PeerUnverified {
					return transportHistoryFixture(faultStart, 60, 75000, slices.Repeat([]uint32{tc.faultRTT}, minutes)), nil
				}
				// Four clients at 2/4/6/75 ms give a port median of 4 ms. Only the 75 ms client remains.
				return transportHistoryFixture(faultStart, 60, 4000, slices.Repeat([]uint32{75000}, minutes)), nil
			}, func(_ context.Context, _ auth.User, raw json.RawMessage) (edgeproto.SkillToolResult, error) {
				var call struct{ Args transportSample }
				if err := json.Unmarshal(raw, &call); err != nil {
					return edgeproto.SkillToolResult{}, err
				}
				scriptArgs = call.Args
				rtt := float64(tc.faultRTT) / 1000
				output, _ := json.Marshal(map[string]any{"source": "ss", "status": "ok", "matched": 1, "rtt_ms": rtt, "min_rtt_ms": 75})
				return edgeproto.SkillToolResult{Output: string(output)}, nil
			})
			req := NewRequest(Setup{Incident: inc, TCPPrefetch: m.transportPrefetch(t.Context(), inc, "", fault)})
			model := llmtest.NewFunc(func(_ int, _ llm.Request) llmtest.Step { return gapsOnly("api") })
			req.Model = model
			engine := agent.NewMemory(nil)
			res, err := engine.Run(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			steps, err := engine.Steps(t.Context(), res.RunID)
			if err != nil || len(steps) == 0 || steps[0].Name != TransportCheckName {
				t.Fatalf("transport steps = %+v, err = %v", steps, err)
			}
			if observes(steps[0]) != (tc.basis == "link_history") {
				t.Fatalf("observation disagrees with %s: %+v", tc.basis, steps[0])
			}
			if queried.Host != target.Host || queried.LocalPort != target.LocalPort || queried.PeerIP != tc.peer || queried.Remote != "" ||
				queried.PeerUnverified != tc.unverified ||
				scriptArgs.Direction != "server" || scriptArgs.Port != 3306 || scriptArgs.RemoteIP != tc.peer {
				t.Fatalf("history target = %+v, script arguments = %+v", queried, scriptArgs)
			}
			_, message, ok := strings.Cut(allText(model.Requests()[0]), "工具 transport_check 的结论")
			conclusion, fields, hasFields := strings.Cut(message, "\n{")
			if !ok || !hasFields {
				t.Fatalf("opening lacks a transport conclusion with decision fields: %s", message)
			}
			for _, want := range tc.want {
				if !strings.Contains(conclusion, want) {
					t.Errorf("conclusion lacks %q: %s", want, conclusion)
				}
			}
			corroborationOnly := tc.peer == "" || tc.unverified
			if corroborationOnly && (strings.Contains(conclusion, "同链路") || strings.Contains(conclusion, "升高")) {
				t.Errorf("port aggregation presented as a trend: %s", conclusion)
			}
			line, _, _ := strings.Cut(fields, "\n")
			var verdict map[string]any
			if err := json.Unmarshal([]byte("{"+line), &verdict); err != nil {
				t.Fatal(err)
			}
			elevated, present := verdict["elevated"]
			var wantPeer any
			if !corroborationOnly {
				wantPeer = tc.peer
			}
			if !present || elevated != tc.elevated || verdict["basis"] != tc.basis ||
				verdict["peer_ip"] != wantPeer || verdict["corroboration_only"] != corroborationOnly {
				t.Errorf("opening decision fields = %v", verdict)
			}
		})
	}
}

func TestOpeningProxyInstanceEgress(t *testing.T) {
	const peer, db = "192.0.2.44", "192.0.2.11"
	const missing = "proxy-b→MySQL 段缺失"
	const independent = "另一代理实例，独立旁证，不与入口段串成同一路径"
	for _, tc := range []struct {
		name, host, hostName, gap string
	}{
		{"verified instance has egress", "device:2", "proxy-b", ""},
		{"another instance has egress", "device:1", "proxy-a", missing},
		{"no egress to sample", "", "", missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inc := incidents.Incident{Service: "api", Title: "请求延迟", Status: incidents.StatusFiring}
			fault := time.Now().UTC().Truncate(time.Minute).Add(-10 * time.Minute)
			ingress := topology.TCPSampleTarget{Host: "device:2", HostName: "proxy-b", LocalPort: 3307, PeerIP: peer, Path: "api → proxy"}
			backend := topology.TCPSampleTarget{Host: tc.host, HostName: tc.hostName, Gap: tc.gap}
			if tc.host != "" {
				backend.Path, backend.Remote = "proxy → MySQL", db+":3306"
			}
			m := &Module{}
			m.SetTransportCheck(func(context.Context, incidents.Incident) ([]topology.TCPSampleTarget, error) {
				return []topology.TCPSampleTarget{ingress, backend}, nil
			}, func(_ context.Context, target topology.TCPSampleTarget, faultStart, until time.Time) ([]topology.TCPRTTSample, error) {
				if target.Host != ingress.Host {
					t.Errorf("unrelated egress queried for link history: %+v", target)
				}
				rtt := uint32(300)
				if target.Remote != "" {
					rtt = 300000
				}
				minutes := int(until.Sub(faultStart) / time.Minute)
				return transportHistoryFixture(faultStart, 60, 300, slices.Repeat([]uint32{rtt}, minutes)), nil
			}, func(context.Context, auth.User, json.RawMessage) (edgeproto.SkillToolResult, error) {
				return edgeproto.SkillToolResult{Output: `{"source":"ss","status":"ok","matched":1,"rtt_ms":77}`}, nil
			})
			req := NewRequest(Setup{Incident: inc, TCPPrefetch: m.transportPrefetch(t.Context(), inc, "", fault)})
			model := llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("api") })
			req.Model = model
			engine := agent.NewMemory(nil)
			res, err := engine.Run(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			steps, err := engine.Steps(t.Context(), res.RunID)
			if err != nil || len(steps) < 2 || steps[1].Name != TransportCheckName {
				t.Fatalf("transport steps = %+v, err = %v", steps, err)
			}
			prompt := allText(model.Requests()[0])
			egress := steps[1]
			if !strings.Contains(prompt, "proxy-b，服务端，监听端口 3307，已核实对端 IP "+peer) ||
				!strings.Contains(prompt, egress.Result) ||
				(tc.host != "" && !strings.Contains(egress.Result, tc.hostName+"，客户端，"+db+":3306")) {
				t.Fatalf("incorrect opening transport evidence: %s", prompt)
			}
			var args transportSample
			if err := json.Unmarshal(egress.Arguments, &args); err != nil || args.Host != tc.host || args.Gap != tc.gap ||
				(tc.host != "" && (args.RemoteIP != db || args.Port != 3306)) {
				t.Fatalf("recorded egress args = %+v, err = %v", args, err)
			}
			if tc.gap == "" {
				if strings.Contains(prompt, "proxy-a") || strings.Contains(prompt, missing) ||
					!strings.Contains(egress.Result, "故障窗内 RTT 持续升高") {
					t.Fatalf("incorrect verified egress evidence: %s", prompt)
				}
				return
			}
			wantGap := "传输检查缺口：" + missing
			if !strings.Contains(egress.Result, wantGap) || !slices.Contains(settleFinal(res, steps).gaps, wantGap) {
				t.Fatalf("missing proxy gap in opening or report: %s", egress.Result)
			}
			if tc.host == "" {
				return
			}
			_, fields, ok := strings.Cut(egress.Result, "\n{")
			line, _, _ := strings.Cut(fields, "\n")
			var verdict map[string]any
			if !ok || json.Unmarshal([]byte("{"+line), &verdict) != nil {
				t.Fatalf("opening lacks egress decision fields: %s", egress.Result)
			}
			elevated, present := verdict["elevated"]
			if !present || elevated != nil || verdict["basis"] != "other_proxy_instance" || verdict["peer_ip"] != db ||
				verdict["gap"] != missing || verdict["corroboration_only"] != true ||
				!strings.Contains(egress.Result, independent) || !strings.Contains(egress.Result, "当场采样 RTT 中位 77.000 ms") ||
				strings.Contains(egress.Result, "故障窗内 RTT 持续升高") {
				t.Fatalf("unrelated egress presented as link evidence: %s", egress.Result)
			}
		})
	}
}

func TestTransportTrend(t *testing.T) {
	fault := time.Date(2026, 11, 25, 6, 10, 0, 0, time.UTC)
	high := slices.Repeat([]uint32{300000}, 10)
	for _, tc := range []struct {
		name, observation string
		baseline          int
		baselineRTT       uint32
		faultRTT          []uint32
		want              []string
	}{
		{"sustained rise", "", 60, 300, high, []string{"故障窗内 RTT 持续升高", "基线中位 0.300 ms", "峰值 300.000 ms", "偏离共 10 分钟", "稳健偏离分数", "采样完整"}},
		{"stable high", "", 60, 75000, []uint32{75000, 75000, 75000}, []string{"未见 RTT 持续升高", "基线中位 75.000 ms", "故障期峰值 75.000 ms", "稳健偏离分数 0.00"}},
		{"single-minute spike", "", 60, 300, []uint32{300, 300000, 300, 300, 300}, []string{"未见 RTT 持续升高", "故障期峰值 300.000 ms", "稳健偏离分数 262.06"}},
		{"short baseline", agent.ObservationNoData, 10, 300, high, []string{"基线不足", "至少 30 分钟"}},
		{"missing history", agent.ObservationNoData, 0, 0, nil, []string{"历史不足"}},
		{"no fault samples", agent.ObservationNoData, 60, 300, []uint32{0, 0}, []string{"故障窗内没有 RTT 样本", "历史采样缺失"}},
		{"missing in fault", agent.ObservationNoData, 60, 300, []uint32{300, 300, 0, 300, 300}, []string{"数据缺失", "历史采样缺失"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := transportHistoryFixture(fault, tc.baseline, tc.baselineRTT, tc.faultRTT)
			now := fault.Add(time.Duration(len(tc.faultRTT)) * time.Minute)
			out := transportTrend("a → b", history, fault, now)
			if out.Observation != tc.observation {
				t.Fatalf("observation = %q, want %q: %s", out.Observation, tc.observation, out.Conclusion)
			}
			for _, want := range tc.want {
				if !strings.Contains(out.Conclusion, want) {
					t.Errorf("conclusion lacks %q: %s", want, out.Conclusion)
				}
			}
		})
	}
}

func TestTransportTrendReportsRecurringRiseInFaultWindow(t *testing.T) {
	fault := time.Date(2026, 11, 25, 6, 10, 0, 0, time.UTC)
	now := fault.Add(10 * time.Minute)
	for _, rtt := range []uint32{300, 300000} {
		history := transportHistoryFixture(fault, 60, 300, slices.Repeat([]uint32{rtt}, 10))
		for i := range history {
			lead := fault.Sub(history[i].Bucket)
			if lead >= 28*time.Minute && lead <= 32*time.Minute ||
				lead >= 14*time.Minute && lead <= 18*time.Minute {
				history[i].RTTUS = 300000
			}
		}
		out := transportTrend("a → b", history, fault, now)
		want := "故障窗内未见 RTT 持续升高"
		if rtt == 300000 {
			want = "此前已出现 2 次同类升高"
		}
		if !strings.Contains(out.Conclusion, want) {
			t.Fatalf("fault RTT %d: want %q in %q", rtt, want, out.Conclusion)
		}
	}
}

func TestTransportTrendUsesReceiveTimeInFaultStartMinute(t *testing.T) {
	bucket := time.Date(2026, 11, 25, 6, 10, 0, 0, time.UTC)
	fault := bucket.Add(30 * time.Second)
	now := bucket.Add(10 * time.Minute)
	history := transportHistoryFixture(bucket, 60, 300, slices.Repeat([]uint32{300000}, 10))
	for _, tc := range []struct {
		offset time.Duration
		want   string
	}{
		{-time.Second, "故障窗内未见新发的 RTT 持续升高"},
		{time.Second, "故障窗内 RTT 持续升高"},
	} {
		history[60].ObservedAt = fault.Add(tc.offset)
		out := transportTrend("a → b", history[1:], fault, now)
		if out.Observation != "" || !strings.Contains(out.Conclusion, tc.want) {
			t.Errorf("receive offset %v: want %q in %+v", tc.offset, tc.want, out)
		}
	}
}

func TestTransportLiveSampleIsOnlyCorroboration(t *testing.T) {
	fault := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	const output = `{"source":"ss","status":"ok","matched":1,"rtt_ms":75,"min_rtt_ms":1,"host_baseline_rtt_ms":2,"rtt_minus_host_ms":73,"elevated":true}`
	for _, withHistory := range []bool{true, false} {
		m := &Module{
			tcpHistory: func(_ context.Context, _ topology.TCPSampleTarget, _, now time.Time) ([]topology.TCPRTTSample, error) {
				if !withHistory {
					return nil, nil
				}
				faultRTT := slices.Repeat([]uint32{75000}, int(now.Sub(fault)/time.Minute))
				return transportHistoryFixture(fault, 60, 75000, faultRTT), nil
			},
			transportScript: func(context.Context, auth.User, json.RawMessage) (edgeproto.SkillToolResult, error) {
				return edgeproto.SkillToolResult{Output: output}, nil
			},
		}
		sample := transportSample{Host: "device:1", Path: "a → b", Port: 3306, Direction: "client", RemoteIP: "192.0.2.10"}
		out := m.runTransportCheck(t.Context(), auth.User{}, incidents.Incident{}, sample, fault)
		want := "未见 RTT 持续升高"
		if !withHistory {
			want = "历史不足"
		}
		if out.Content != output || !strings.Contains(out.Summary, want) ||
			!strings.Contains(out.Conclusion, "。\n当场采样 RTT 中位 75.000 ms") ||
			!strings.Contains(out.Conclusion, "同机其他连接 RTT 中位 2.000 ms（旁证）") {
			t.Fatalf("with history %v: %+v", withHistory, out)
		}
		step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: TransportCheckName, Ref: "E1",
			Observation: out.Observation, Summary: out.Summary, Span: out.Span, FullResult: out.Content, Result: out.Conclusion}
		if observes(step) != withHistory {
			t.Fatalf("with history %v: observation = %q", withHistory, out.Observation)
		}
		report := settleFinal(agent.Result{Status: agent.StatusCompleted}, []agent.Step{step})
		if withHistory {
			if len(report.gaps) != 0 {
				t.Fatalf("unexpected historical gap: %v", report.gaps)
			}
		} else if out.Observation != ObservationTransportSnapshot || len(report.gaps) != 1 ||
			!strings.Contains(report.gaps[0], "历史不足") || strings.Contains(report.gaps[0], "75.000 ms") ||
			len(report.evidence) != 1 || !strings.Contains(report.evidence[0].Finding, "75.000 ms") {
			t.Fatalf("snapshot and historical gap: %+v", report)
		}
	}
}

func TestCompressedOpeningKeepsLiveTransportAndHistoryGap(t *testing.T) {
	fault := time.Now().UTC().Truncate(time.Minute).Add(-5 * time.Minute)
	inc := incidents.Incident{Service: "api", Title: "请求延迟", Status: incidents.StatusFiring}
	m := &Module{
		tcpTargets: func(context.Context, incidents.Incident) ([]topology.TCPSampleTarget, error) {
			return []topology.TCPSampleTarget{{Host: "caller", Remote: "192.0.2.10:3306", Path: "api → db",
				Container: strings.Repeat("a", 64), Reason: strings.Repeat("long reason ", 2400)}}, nil
		},
		tcpContainer: func(context.Context, topology.TCPSampleTarget) (edgeproto.TCPInfoSnapshot, error) {
			return edgeproto.TCPInfoSnapshot{Matched: 1, Connections: []edgeproto.TCPInfoSample{{RTTUS: 75000}}}, nil
		},
	}
	req := NewRequest(Setup{Incident: inc, TCPPrefetch: m.transportPrefetch(t.Context(), inc, "", fault)})
	req.ContextWindow, req.Limits.MaxResultBytes = 32768, 50000
	model := llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("api") })
	req.Model = model
	engine := agent.NewMemory(nil)
	res, err := engine.Run(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	prompt := allText(model.Requests()[0])
	if !strings.Contains(prompt, "缺链路历史") || !strings.Contains(prompt, "75.000 ms") || strings.Contains(prompt, strings.Repeat("long reason ", 30)) {
		t.Fatalf("compressed opening lost snapshot or gap: %s", prompt)
	}
	steps, err := engine.Steps(t.Context(), res.RunID)
	if err != nil || len(steps) == 0 || steps[0].Observation != ObservationTransportSnapshot || steps[0].Span != nil {
		t.Fatalf("container snapshot misclassified: %+v, err = %v", steps, err)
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
	if got := transportFaultStart(detail, 2*time.Minute); !got.Equal(reopened.Add(-2 * time.Minute)) {
		t.Fatalf("cutoff = %v", got)
	}
	detail.Group = nil
	if got := transportFaultStart(detail, 0); !got.IsZero() {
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
		{edgeproto.SkillToolResult{Output: `{"source":"ss","status":"ok","matched":1,"rtt_minus_host_ms":73}`}, "缺少 RTT 观测字段"},
		{edgeproto.SkillToolResult{TimedOut: true}, "超时"},
	} {
		out, sampled := transportScriptObservation(tc.reply)
		if sampled || !strings.HasPrefix(out, "当场取样缺口") || !strings.Contains(out, tc.want) {
			t.Errorf("transportScriptObservation(%+v) = %q, want gap containing %q", tc.reply, out, tc.want)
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
	var args map[string]any
	_ = json.Unmarshal(opening(incidents.Incident{StartedAt: at(10, 0)}, at(10, 0), 0, tools, at(10, 3), loc)[0].Arguments, &args)
	if args["all"] != true || args["service"] != nil {
		t.Errorf("no service: %v", args)
	}
	// A machine's alert names its scrape job, not a service that logs: every service is in scope.
	host := incidents.Incident{Service: "node", ObjectKind: incidents.ObjectHost, Object: "hadoop101", StartedAt: at(10, 0)}
	args = nil
	_ = json.Unmarshal(opening(host, at(10, 0), 0, tools, at(10, 3), loc)[0].Arguments, &args)
	if args["all"] != true || args["service"] != nil {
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
	const hostLogs = `{"all":true,"end":"2026-11-13T10:03:00+08:00","start":"2026-11-13T09:55:00+08:00"}`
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
