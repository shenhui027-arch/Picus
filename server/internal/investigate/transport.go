package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/rca"
	"picus/internal/telemetry"
	"picus/internal/topology"
)

type tcpTargetLookup func(context.Context, incidents.Incident) ([]topology.TCPSampleTarget, error)
type tcpHistoryLookup func(context.Context, topology.TCPSampleTarget, time.Time, time.Time) ([]topology.TCPRTTSample, error)
type tcpContainerLookup func(context.Context, topology.TCPSampleTarget) (edgeproto.TCPInfoSnapshot, error)
type transportScript func(context.Context, auth.User, json.RawMessage) (edgeproto.SkillToolResult, error)

// SetTransportCheck supplies topology and the shipped skill script runner before investigations start.
func (m *Module) SetTransportCheck(lookup tcpTargetLookup, history tcpHistoryLookup, script transportScript) {
	m.tcpTargets, m.tcpHistory, m.transportScript = lookup, history, script
}

func (m *Module) SetContainerTransportCheck(read tcpContainerLookup) {
	m.tcpContainer = read
}

func transportFaultStart(detail incidentDetail, ruleWait time.Duration) time.Time {
	inc := detail.Incident
	// The stored episode uses the alert's time, even if the webhook announcing
	// the reopening was delayed. The rule's hold time is already part of the fault.
	if detail.Group != nil {
		for _, member := range detail.Group.Members {
			if member.ID == inc.ID && member.EpisodeStartedAt != nil && !member.EpisodeStartedAt.IsZero() {
				return member.EpisodeStartedAt.Add(-max(ruleWait, 0))
			}
		}
	}
	if inc.StartedAt.IsZero() || anchor(inc, detail.Timeline).After(inc.StartedAt) {
		return time.Time{}
	}
	return inc.StartedAt.Add(-max(ruleWait, 0))
}

// TransportCheckName is the recorded name of the prefetch step.
const TransportCheckName = "transport_check"

// Only a verified link history can establish a change over the fault window.
// Keep a usable point sample distinct from both missing data and a different link.
const (
	ObservationTransportSnapshot      = "transport_snapshot"
	ObservationTransportCorroboration = "transport_corroboration"
	transportInactive                 = "transport_inactive"
	transportSummarySeparator         = " · "
)

var (
	latencyTitle  = regexp.MustCompile(`(?i)\b(?:latency|response[ _-]?time|p(?:90|95|99|999))\b|延迟|延遲|响应时间|回應時間|请求耗时|請求耗時`)
	latencyMetric = regexp.MustCompile(`(?:^|_)(?:latency|response_time|request_duration)(?:_|$)`)
)

func isLatencyAlert(inc incidents.Incident, query string) bool {
	isLatencyMetric := func(name string) bool {
		name = strings.ToLower(name)
		return telemetry.IsAPMLatencyMetric(name) ||
			(latencyMetric.MatchString(name) && !strings.HasSuffix(name, "_count") && !strings.HasSuffix(name, "_total"))
	}
	for _, label := range []string{"metric", "metric_name"} {
		if isLatencyMetric(inc.Labels[label]) {
			return true
		}
	}
	expr, err := parser.ParseExpr(query)
	if err != nil {
		return latencyTitle.MatchString(inc.Title)
	}
	found := false
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		if selector, ok := node.(*parser.VectorSelector); ok && isLatencyMetric(selector.Name) {
			found = true
		}
		return nil
	})
	return found || latencyTitle.MatchString(inc.Title)
}

type transportSample struct {
	Host           string `json:"host,omitempty"`
	Container      string `json:"container,omitempty"`
	HostName       string `json:"host_name,omitempty"`
	Path           string `json:"path,omitempty"`
	Port           int    `json:"port,omitempty"`
	Direction      string `json:"direction,omitempty"`
	RemoteIP       string `json:"remote_ip,omitempty"`
	PeerUnverified bool   `json:"peer_unverified,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Gap            string `json:"gap,omitempty"`
}

func (m *Module) transportPrefetch(ctx context.Context, inc incidents.Incident, query string, faultStart time.Time) []agent.Prefetch {
	tool := &agent.Tool{
		Name: TransportCheckName, Category: "网络", Tags: []string{"传输诊断", "网络延迟", "transport", "TCP"},
		MinRole: "viewer", ReadOnly: true, Schema: json.RawMessage(`{"type":"object"}`),
	}
	tool.Run = func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		var sample transportSample
		if err := json.Unmarshal(raw, &sample); err != nil {
			return agent.ToolResult{}, err
		}
		return m.runTransportCheck(ctx, user, inc, sample, faultStart), nil
	}
	prefetch := func(sample transportSample) agent.Prefetch {
		raw, _ := json.Marshal(sample)
		return agent.Prefetch{Name: tool.Name, Arguments: raw, Tool: tool}
	}
	gap := func(reason string) []agent.Prefetch { return []agent.Prefetch{prefetch(transportSample{Gap: reason})} }
	if !isLatencyAlert(inc, query) {
		return gap("当前告警未识别为延迟类")
	}
	if !transportFiring(inc) {
		return gap("事件已恢复、关闭或未处于触发状态")
	}
	if inc.Service == "" || inc.ObjectKind == incidents.ObjectHost {
		return gap("告警没有可定位下游的服务")
	}
	if m.tcpTargets == nil {
		return gap("拓扑不可用")
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	targets, err := m.tcpTargets(ctx, inc)
	if err != nil {
		var lookupGap topology.TCPSampleGap
		if errors.As(err, &lookupGap) {
			return gap(lookupGap.Error())
		}
		if m.log != nil {
			m.log.Debug("plan transport check", "incident", inc.ID, "error", err)
		}
		return gap("读取拓扑或采样主机状态失败")
	}
	var out []agent.Prefetch
	seen := map[transportSample]bool{}
	for _, target := range targets {
		sample := transportSample{Host: target.Host, Container: target.Container, Gap: target.Gap}
		if sample.Host != "" || sample.Gap == "" {
			sample.Port, sample.Direction = target.RemotePort, "client"
			if target.LocalPort != 0 {
				sample.Port, sample.Direction = target.LocalPort, "server"
				sample.RemoteIP = target.PeerIP
			} else if endpoint, err := netip.ParseAddrPort(target.Remote); err == nil {
				sample.Port, sample.RemoteIP = int(endpoint.Port()), endpoint.Addr().Unmap().String()
			}
			if sample.Host == "" || sample.Port <= 0 || sample.Port > 65535 {
				continue
			}
		}
		if seen[sample] {
			continue
		}
		seen[sample] = true
		sample.Path, sample.HostName, sample.Reason = target.Path, target.HostName, target.Reason
		sample.PeerUnverified = target.PeerUnverified
		out = append(out, prefetch(sample))
		if len(out) == 3 {
			break
		}
	}
	if len(out) == 0 {
		return gap("拓扑中没有可取样的出向下游 TCP 端点")
	}
	return out
}

func transportFiring(inc incidents.Incident) bool {
	return inc.ResolvedAt == nil && (inc.Status == incidents.StatusFiring || inc.Status == incidents.StatusAcknowledged)
}

func (m *Module) runTransportCheck(ctx context.Context, user auth.User, inc incidents.Incident, sample transportSample, faultStart time.Time) agent.ToolResult {
	if sample.Gap != "" && sample.Host == "" {
		return transportGap("", sample.Gap)
	}
	direction, endpoint := "服务端", fmt.Sprintf("监听端口 %d", sample.Port)
	target := topology.TCPSampleTarget{Host: sample.Host, Container: sample.Container}
	var verdict struct {
		Basis             string `json:"basis"`
		PeerIP            string `json:"peer_ip,omitempty"`
		CorroborationOnly bool   `json:"corroboration_only"`
		Elevated          *bool  `json:"elevated"`
		Gap               string `json:"gap,omitempty"`
	}
	if sample.Direction == "client" {
		direction = "客户端"
		endpoint = fmt.Sprintf("远端端口 %d，未限定对端 IP", sample.Port)
		if ip, err := netip.ParseAddr(sample.RemoteIP); err == nil {
			endpoint = netip.AddrPortFrom(ip, uint16(sample.Port)).String()
			target.Remote = endpoint
		}
	} else {
		target.LocalPort = sample.Port
		target.PeerIP = sample.RemoteIP
		target.PeerUnverified = sample.PeerUnverified
		if target.PeerIP == "" || target.PeerUnverified {
			if target.PeerIP != "" {
				endpoint += "，候选对端 IP " + target.PeerIP
			}
			endpoint += "，对端 IP 未核实，历史按端口聚合，仅作旁证"
			verdict.Basis, verdict.CorroborationOnly = "port_aggregate", true
		} else {
			endpoint += "，已核实对端 IP " + target.PeerIP
			verdict.Basis, verdict.PeerIP = "no_link_baseline", target.PeerIP
		}
	}
	host := sample.HostName
	if host == "" {
		host = sample.Host
	}
	if sample.Reason != "" {
		endpoint += "，" + sample.Reason
	}
	if sample.Container != "" {
		endpoint += "，容器 " + sample.Container
	}
	path := fmt.Sprintf("%s（%s，%s，%s）", sample.Path, host, direction, endpoint)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if m.incidents != nil && inc.ID != 0 {
		current, err := m.incidents.Incident(ctx, inc.ID)
		if err != nil || !transportFiring(current) {
			reason := "取样前事件已恢复或关闭"
			if err != nil {
				reason = "无法确认事件仍在触发"
			}
			gap := transportGap(path, reason)
			gap.Observation = transportInactive
			return gap
		}
	}
	now := time.Now().UTC()
	var result agent.ToolResult
	switch {
	case sample.Gap != "":
		verdict.Basis, verdict.PeerIP = "other_proxy_instance", sample.RemoteIP
		verdict.CorroborationOnly, verdict.Gap = true, sample.Gap
		result = transportGap("", sample.Gap)
	case faultStart.IsZero() || !faultStart.Before(now):
		result = transportGap(path, "数据缺失：无法确定本轮故障起点")
	case target.Remote == "" && target.LocalPort == 0:
		result = transportGap(path, "历史不足：拓扑缺少可匹配历史的目标端点")
	case m.tcpHistory == nil:
		result = transportGap(path, "数据缺失：目标 RTT 历史查询不可用")
	default:
		queryCtx, cancel := context.WithTimeout(ctx, time.Second)
		history, err := m.tcpHistory(queryCtx, target, faultStart, now)
		cancel()
		if err != nil {
			if m.log != nil {
				m.log.Warn("read transport RTT history", "device", sample.Host, "error", err)
			}
			result = transportGap(path, "数据缺失：无法读取目标 RTT 历史")
		} else if verdict.CorroborationOnly {
			result = transportPortAggregate(path, history, faultStart, now)
		} else {
			trend := transportTrend(path, history, faultStart, now)
			result, verdict.Elevated = trend.ToolResult, trend.elevated
			if verdict.Elevated != nil {
				verdict.Basis = "link_history"
			}
		}
	}
	var observation string
	var sampled bool
	if target.Container != "" {
		observation, result.Content, sampled = m.transportContainerObservation(ctx, target)
	} else {
		reply := m.runTransportScript(ctx, user, sample)
		observation, sampled = transportScriptObservation(reply)
		result.Content = reply.Output
	}
	if sampled && result.Observation == agent.ObservationNoData {
		// The opening may retain only the first 256 bytes of Summary. Put the
		// measurement and its limitation before potentially long endpoint names.
		result.Observation = ObservationTransportSnapshot
		result.Summary = "缺链路历史，仅旁证：" + observation + transportSummarySeparator + result.Summary
	}
	if result.Observation != agent.ObservationNoData && (verdict.CorroborationOnly || target.LocalPort == 0 && target.Remote == "") {
		result.Observation = ObservationTransportCorroboration
	}
	if sample.Gap != "" {
		result.Conclusion += "。\n" + path + "：另一代理实例，独立旁证，不与入口段串成同一路径"
	}
	result.Conclusion += "。\n" + observation + "。"
	if sample.Direction == "server" || sample.Gap != "" {
		// Conclusion is the only part of this result included in the model's opening context.
		fields, _ := json.Marshal(verdict)
		result.Conclusion += "\n" + string(fields)
	}
	return result
}

func (m *Module) runTransportScript(ctx context.Context, user auth.User, sample transportSample) edgeproto.SkillToolResult {
	if m.transportScript == nil {
		return edgeproto.SkillToolResult{Unavailable: "Edge 传输检查不可用"}
	}
	args := map[string]any{"port": sample.Port, "direction": sample.Direction}
	if sample.RemoteIP != "" {
		args["remote_ip"] = sample.RemoteIP
	}
	raw, _ := json.Marshal(map[string]any{"skill": "service-latency", "tool": TransportCheckName, "host": sample.Host, "args": args})
	reply, err := m.transportScript(ctx, user, raw)
	if err != nil {
		var userErr *agent.UserError
		switch {
		case ctx.Err() != nil:
			reply.TimedOut = true
		case errors.As(err, &userErr):
			reply.Unavailable = userErr.Message
		default:
			reply.Unavailable = "Edge 传输检查不可用"
		}
	}
	return reply
}

func (m *Module) transportContainerObservation(ctx context.Context, target topology.TCPSampleTarget) (string, string, bool) {
	if m.tcpContainer == nil {
		return "当场取样缺口：Edge 容器传输检查不可用", "", false
	}
	snapshot, err := m.tcpContainer(ctx, target)
	if err != nil {
		return "当场取样缺口：无法读取 Edge 容器连接，" + err.Error(), "", false
	}
	content, _ := json.Marshal(snapshot)
	if snapshot.RTTUnavailable != "" {
		return fmt.Sprintf("容器内匹配 %d 条 TCP 连接，RTT 缺失：%s", snapshot.Matched, snapshot.RTTUnavailable), string(content), false
	}
	var rtts []uint32
	for _, sample := range snapshot.Connections {
		if sample.RTTUS > 0 {
			rtts = append(rtts, sample.RTTUS)
		}
	}
	if snapshot.Matched <= 0 || len(rtts) == 0 {
		return "当场取样缺口：容器内没有可用的匹配连接 RTT 样本", string(content), false
	}
	slices.Sort(rtts)
	return fmt.Sprintf("容器内匹配 %d 条 TCP 连接，当场采样 RTT 中位 %.3f ms（%d 条样本）",
		snapshot.Matched, float64(rtts[(len(rtts)-1)/2])/1000, len(rtts)), string(content), true
}

// transportHistoryGap keeps the point measurement on the evidence side of the report.
func transportHistoryGap(step agent.Step) string {
	switch step.Observation {
	case agent.ObservationNoData, transportInactive:
		return step.Summary
	case ObservationTransportSnapshot, ObservationTransportCorroboration:
		if step.Span == nil {
			_, gap, _ := strings.Cut(step.Summary, transportSummarySeparator)
			return gap
		}
	}
	return ""
}

func transportGap(path, reason string) agent.ToolResult {
	if path != "" {
		reason = path + "，" + reason
	}
	line := "传输检查缺口：" + reason
	return agent.ToolResult{Summary: line, Conclusion: line, Observation: agent.ObservationNoData}
}

func transportPortAggregate(path string, history []topology.TCPRTTSample, faultStart, now time.Time) agent.ToolResult {
	var before, during []uint32
	for _, sample := range history {
		if sample.ObservedAt.Before(faultStart) {
			before = append(before, sample.RTTUS)
		} else {
			during = append(during, sample.RTTUS)
		}
	}
	if len(before) == 0 || len(during) == 0 {
		return transportGap(path, "缺少故障前或故障期的端口聚合 RTT 历史")
	}
	medianMS := func(values []uint32) float64 {
		slices.Sort(values)
		return float64(values[(len(values)-1)/2]) / 1000
	}
	line := fmt.Sprintf("%s：该端口连接的聚合 RTT 变化，故障前 %.3f ms，故障期 %.3f ms（各期按分钟中位数汇总）",
		path, medianMS(before), medianMS(during))
	return agent.ToolResult{Summary: line, Conclusion: line, Span: &agent.Span{Start: faultStart, End: now}}
}

type transportTrendResult struct {
	agent.ToolResult
	elevated *bool
}

func transportTrend(path string, history []topology.TCPRTTSample, faultStart, now time.Time) transportTrendResult {
	gap := func(reason string) transportTrendResult {
		return transportTrendResult{ToolResult: transportGap(path, reason)}
	}
	if len(history) == 0 {
		return gap("历史不足：缺少覆盖本轮故障的目标端点逐分钟 RTT 历史")
	}
	const step = time.Minute
	start := faultStart.Add(-topology.TCPRTTLookback).Truncate(step)
	end := now.Truncate(step)
	faultBucket := faultStart.Truncate(step)
	// A minute in progress is expected only once a sample has arrived.
	if history[len(history)-1].Bucket.Equal(end) {
		end = end.Add(step)
	}
	series := rca.Series{Start: start, Step: step, Values: make([]float64, end.Sub(start)/step)}
	for i := range series.Values {
		series.Values[i] = math.NaN()
	}
	for _, point := range history {
		i := int(point.Bucket.Sub(start) / step)
		series.Values[i] = float64(point.RTTUS) / 1e6 // MetricLatency uses seconds.
		// For the bucket straddling the fault start, use the sample timestamp.
		if point.Bucket.Equal(faultBucket) && point.ObservedAt.Before(faultStart) {
			faultBucket = faultBucket.Add(step)
		}
	}
	opt := rca.DefaultOnsetOptions()
	opt.FaultStart, opt.FaultEnd = faultStart, now
	opt.MinBaseline = max(opt.MinBaseline, rca.MinBaselineHistory)
	onset := rca.DetectOnset(rca.MetricLatency, series, opt)
	quality := "逐分钟采样完整"
	if onset.Quality.MissingRatio > 0 {
		quality = fmt.Sprintf("历史采样缺失 %.1f%%", onset.Quality.MissingRatio*100)
	}
	if onset.Status == rca.StatusInsufficient {
		return gap(fmt.Sprintf("基线不足：需要至少 %.0f 分钟有效基线，%s", opt.MinBaseline.Minutes(), quality))
	}

	var latest rca.Onset
	var earlierRise bool
	for _, episode := range onset.Episodes {
		if episode.Direction != "up" {
			continue
		}
		if episode.End.Before(faultBucket) {
			earlierRise = earlierRise || episode.RecoveredAt.IsZero() || episode.RecoveredAt.After(faultBucket)
			continue
		}
		if episode.End.Before(end) && episode.DetectedAt.After(latest.DetectedAt) {
			latest = episode
		}
	}
	observed := func(elevated bool, line string) transportTrendResult {
		line = path + "：" + line
		return transportTrendResult{
			ToolResult: agent.ToolResult{Summary: line, Conclusion: line, Span: &agent.Span{Start: faultStart, End: now}},
			elevated:   &elevated,
		}
	}
	if !latest.DetectedAt.IsZero() {
		if latest.Quality.Recurring {
			quality += fmt.Sprintf("，此前已出现 %d 次同类升高", len(latest.Earlier))
		}
		duration := "偏离共"
		if latest.Shape == rca.ShapeIntermittent {
			duration = "间歇偏离累计"
		}
		return observed(true, fmt.Sprintf("故障窗内 RTT 持续升高，基线中位 %.3f ms，升高段峰值 %.3f ms，%s %.0f 分钟，稳健偏离分数 %.2f，%s",
			latest.Baseline*1000, latest.Peak*1000, duration, latest.AbnormalDuration.Minutes(), latest.Score, quality))
	}

	var peak float64
	for _, value := range series.Values[int(faultBucket.Sub(start)/step):] {
		if !math.IsNaN(value) {
			peak = max(peak, value)
		}
	}
	if peak == 0 {
		return gap(fmt.Sprintf("数据缺失：故障窗内没有 RTT 样本，基线中位 %.3f ms，%s",
			onset.ReferenceBaseline*1000, quality))
	}
	verdict := "故障窗内未见 RTT 持续升高"
	if earlierRise {
		verdict = "故障窗内未见新发的 RTT 持续升高"
		quality += "，有升高段在本轮故障前已开始"
	}
	for _, known := range onset.Known {
		if !known.Start.After(faultBucket) && !known.End.Before(end) {
			return observed(false, fmt.Sprintf("%s，基线中位 %.3f ms，故障期峰值 %.3f ms，新发升高检出 0 分钟，峰值上行稳健偏离分数 %.2f，%s",
				verdict, onset.ReferenceBaseline*1000, peak*1000, onset.ReferenceUpScore(rca.MetricLatency, peak), quality))
		}
	}
	return gap(fmt.Sprintf("数据缺失：故障窗内连续 RTT 样本不足以覆盖判定，基线中位 %.3f ms，已采样峰值 %.3f ms，%s",
		onset.ReferenceBaseline*1000, peak*1000, quality))
}

// A manually run transport skill returns a framed script payload. Reuse the
// prefetch parser so a zero exit status alone never implies a measured RTT.
func transportSkillCall(s agent.Step) (transportSample, string, bool) {
	var a struct {
		Skill, Tool, Host, Container string
		Args                         transportSample
	}
	if s.Name != "run_skill_tool" || json.Unmarshal(s.Arguments, &a) != nil ||
		a.Skill != "service-latency" || a.Tool != TransportCheckName {
		return transportSample{}, "", false
	}
	a.Args.Host, a.Args.Container = a.Host, a.Container
	raw := s.ResultContent()
	if _, body, found := strings.Cut(raw, "\n\n"); found {
		raw = body
	}
	return a.Args, raw, true
}

func transportScriptObservation(reply edgeproto.SkillToolResult) (string, bool) {
	gap := func(reason string) (string, bool) {
		return "当场取样缺口：" + reason, false
	}
	switch {
	case reply.TimedOut:
		return gap("脚本取样超时")
	case reply.Unavailable != "":
		return gap(reply.Unavailable)
	case reply.ExitCode != 0 || reply.Truncated:
		return gap("脚本执行失败或输出未收全")
	}
	var data struct {
		Source       string   `json:"source"`
		Status       string   `json:"status"`
		Matched      int      `json:"matched"`
		RTT          *float64 `json:"rtt_ms"`
		MinRTT       *float64 `json:"min_rtt_ms"`
		HostBaseline *float64 `json:"host_baseline_rtt_ms"`
	}
	if err := json.Unmarshal([]byte(reply.Output), &data); err != nil {
		return gap("脚本未返回可读的 JSON")
	}
	switch data.Status {
	case "no_connections":
		if data.Source == "proc" {
			return gap("主机无 ss，/proc 未匹配到连接，无法读取 RTT")
		}
		return gap("Edge 当前网络命名空间没有匹配的已建立连接")
	case "rtt_unavailable":
		if data.Source == "proc" {
			return gap(fmt.Sprintf("主机无 ss，/proc 最多匹配 %d 条连接，无法读取 RTT", data.Matched))
		}
		return gap("ss 未提供匹配连接的 RTT")
	case "socket_read_failed":
		return gap("无法读取套接字数据，请核对 Edge 取样权限及系统支持")
	case "invalid_remote_ip":
		return gap("远端 IP 无法用于取样")
	case "ok":
		if data.Source != "ss" || data.Matched <= 0 || data.RTT == nil || *data.RTT <= 0 {
			break
		}
		line := fmt.Sprintf("当场采样 RTT 中位 %.3f ms", *data.RTT)
		if data.MinRTT != nil {
			line += fmt.Sprintf("，连接最小 RTT 的中位数 %.3f ms", *data.MinRTT)
		}
		if data.HostBaseline != nil {
			line += fmt.Sprintf("，同机其他连接 RTT 中位 %.3f ms（旁证）", *data.HostBaseline)
		}
		return line, true
	}
	return gap("脚本结果缺少 RTT 观测字段")
}
