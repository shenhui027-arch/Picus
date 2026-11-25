package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/topology"
)

type tcpTargetLookup func(context.Context, incidents.Incident) ([]topology.TCPSampleTarget, error)
type tcpBaselineLookup func(context.Context, topology.TCPSampleTarget, time.Time) (uint32, error)
type transportScript func(context.Context, auth.User, json.RawMessage) (edgeproto.SkillToolResult, error)

// SetTransportCheck supplies topology and the shipped skill script runner before investigations start.
func (m *Module) SetTransportCheck(lookup tcpTargetLookup, baseline tcpBaselineLookup, script transportScript) {
	m.tcpTargets, m.tcpBaseline, m.transportScript = lookup, baseline, script
}

func transportBaselineBefore(detail incidentDetail, ruleWait time.Duration) time.Time {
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
	Host      string `json:"host,omitempty"`
	Path      string `json:"path,omitempty"`
	Port      int    `json:"port,omitempty"`
	Direction string `json:"direction,omitempty"`
	RemoteIP  string `json:"remote_ip,omitempty"`
	Gap       string `json:"gap,omitempty"`
}

func (m *Module) transportPrefetch(ctx context.Context, inc incidents.Incident, query string, before time.Time) []agent.Prefetch {
	tool := &agent.Tool{Name: TransportCheckName, MinRole: "viewer", ReadOnly: true, Schema: json.RawMessage(`{"type":"object"}`)}
	tool.Run = func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		var sample transportSample
		if err := json.Unmarshal(raw, &sample); err != nil {
			return agent.ToolResult{}, err
		}
		return m.runTransportCheck(ctx, user, inc, sample, before), nil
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
	if m.tcpTargets == nil || m.transportScript == nil {
		return gap("拓扑或传输检查脚本不可用")
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	targets, err := m.tcpTargets(ctx, inc)
	if err != nil {
		if m.log != nil {
			m.log.Debug("plan transport check", "incident", inc.ID, "error", err)
		}
		return gap("拓扑未能提供可取样的下游 TCP 端点")
	}
	var out []agent.Prefetch
	seen := map[transportSample]bool{}
	for _, target := range targets {
		sample := transportSample{Host: target.Host, Port: target.RemotePort, Direction: "client"}
		if target.LocalPort != 0 {
			sample.Port, sample.Direction = target.LocalPort, "server"
		} else if endpoint, err := netip.ParseAddrPort(target.Remote); err == nil {
			sample.Port, sample.RemoteIP = int(endpoint.Port()), endpoint.Addr().Unmap().String()
		}
		if sample.Host == "" || sample.Port <= 0 || sample.Port > 65535 || seen[sample] {
			continue
		}
		seen[sample] = true
		sample.Path = target.Path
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

func (m *Module) runTransportCheck(ctx context.Context, user auth.User, inc incidents.Incident, sample transportSample, before time.Time) agent.ToolResult {
	if sample.Gap != "" {
		return transportGap("", sample.Gap)
	}
	endpoint := fmt.Sprintf("本机端口 %d", sample.Port)
	target := topology.TCPSampleTarget{Host: sample.Host}
	if sample.Direction == "client" {
		endpoint = fmt.Sprintf("远端端口 %d，未限定对端 IP", sample.Port)
		if ip, err := netip.ParseAddr(sample.RemoteIP); err == nil {
			endpoint = netip.AddrPortFrom(ip, uint16(sample.Port)).String()
			target.Remote = endpoint
		}
	} else if sample.RemoteIP == "" {
		endpoint += "，未限定对端 IP"
		target.LocalPort = sample.Port
	}
	path := fmt.Sprintf("%s（%s，%s）", sample.Path, sample.Host, endpoint)
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if m.incidents != nil && inc.ID != 0 {
		current, err := m.incidents.Incident(ctx, inc.ID)
		if err != nil {
			return transportGap(path, "无法确认事件仍在触发")
		}
		if !transportFiring(current) {
			return transportGap(path, "取样前事件已恢复或关闭")
		}
	}
	args := map[string]any{"port": sample.Port, "direction": sample.Direction}
	if sample.RemoteIP != "" {
		args["remote_ip"] = sample.RemoteIP
	}
	raw, _ := json.Marshal(map[string]any{"skill": "service-latency", "tool": TransportCheckName, "host": sample.Host, "args": args})
	started := time.Now()
	reply, err := m.transportScript(ctx, user, raw)
	if err != nil {
		if ctx.Err() != nil {
			return transportGap(path, "等待 Edge 传输检查超时或已取消")
		}
		var userErr *agent.UserError
		if errors.As(err, &userErr) {
			return transportGap(path, userErr.Message)
		}
		return transportGap(path, "Edge 传输检查不可用")
	}
	sampledUntil := time.Now()
	var baseline uint32
	if m.tcpBaseline != nil && !before.IsZero() && (target.Remote != "" || target.LocalPort != 0) &&
		reply.ExitCode == 0 && !reply.TimedOut && !reply.Truncated && reply.Unavailable == "" {
		queryCtx, cancel := context.WithTimeout(ctx, time.Second)
		var err error
		baseline, err = m.tcpBaseline(queryCtx, target, before)
		cancel()
		if err != nil {
			baseline = 0
			if m.log != nil {
				m.log.Warn("read transport RTT baseline", "device", sample.Host, "error", err)
			}
		}
	}
	result := transportConclusion(path, reply, baseline)
	if result.Observation == "" {
		result.Span = &agent.Span{Start: started, End: sampledUntil}
		if sample.RemoteIP == "" {
			result.Observation = agent.ObservationPartialScan
		}
	}
	return result
}

func transportGap(path, reason string) agent.ToolResult {
	if path != "" {
		reason = path + "，" + reason
	}
	line := "传输检查缺口：" + reason
	return agent.ToolResult{Summary: line, Conclusion: line, Observation: agent.ObservationNoData}
}

func transportConclusion(path string, reply edgeproto.SkillToolResult, baselineUS uint32) agent.ToolResult {
	gap := func(reason string) agent.ToolResult {
		result := transportGap(path, reason)
		result.Content = reply.Output
		return result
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
		Samples      json.RawMessage `json:"samples"`
		Source       string          `json:"source"`
		Status       string          `json:"status"`
		Matched      int             `json:"matched"`
		Threshold    int             `json:"threshold_ms"`
		RTT          *float64        `json:"rtt_ms"`
		MinDelta     *float64        `json:"rtt_minus_min_ms"`
		HostBaseline *float64        `json:"host_baseline_rtt_ms"`
		HostDelta    *float64        `json:"rtt_minus_host_ms"`
		LinkBaseline float64         `json:"link_history_rtt_ms,omitempty"`
		LinkDelta    *float64        `json:"rtt_minus_link_history_ms,omitempty"`
		Elevated     *bool           `json:"elevated"`
		Basis        string          `json:"basis"`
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
	case "ok", "no_link_baseline":
		if data.Source != "ss" || data.Matched <= 0 || data.Threshold <= 0 || data.RTT == nil || *data.RTT <= 0 {
			break
		}
		if data.Status == "ok" && (data.Basis != "min_rtt" || data.MinDelta == nil || *data.MinDelta <= 0 ||
			data.Elevated == nil || *data.Elevated != (*data.MinDelta >= float64(data.Threshold))) {
			break
		}
		if data.Status == "no_link_baseline" && (data.Basis != "" || data.Elevated != nil) {
			break
		}
		ms := func(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
		hasHostComparison := data.HostBaseline != nil && data.HostDelta != nil
		if baselineUS > 0 && (data.Elevated == nil || !*data.Elevated) {
			baseline := float64(baselineUS) / 1000
			delta := math.Round((*data.RTT-baseline)*1000) / 1000
			elevated := delta >= float64(data.Threshold)
			data.Status, data.Basis, data.Elevated = "ok", "link_history", &elevated
			data.LinkBaseline, data.LinkDelta = baseline, &delta
			encoded, _ := json.Marshal(data)
			reply.Output = string(encoded)
		}
		if data.Status == "no_link_baseline" {
			if hasHostComparison {
				pairedRTT := math.Round((*data.HostBaseline+*data.HostDelta)*1000) / 1000
				return gap(fmt.Sprintf("缺少目标链路基线，跨对端差值仅作旁证（目标 RTT %s ms，同机其他连接中位 %s ms）",
					ms(pairedRTT), ms(*data.HostBaseline)))
			}
			return gap(fmt.Sprintf("缺少目标链路基线（目标 RTT %s ms，同机对照不足 3 条）", ms(*data.RTT)))
		}
		var comparison string
		if data.Basis == "link_history" {
			comparison = fmt.Sprintf("目标 RTT 中位数 %s ms，故障前同链路中位数 %s ms，差值 %s ms",
				ms(*data.RTT), ms(data.LinkBaseline), ms(*data.LinkDelta))
		} else {
			comparison = fmt.Sprintf("RTT 较同一连接的最小 RTT 高约 %s ms（增量中位数）", ms(*data.MinDelta))
		}
		host := "有目标 RTT 的样本中同机对照不足 3 条"
		if hasHostComparison {
			host = fmt.Sprintf("同机其他连接的差值为 %s ms（同机其他连接中位 %s ms），仅作旁证", ms(*data.HostDelta), ms(*data.HostBaseline))
		}
		verdict := fmt.Sprintf("采样未见传输层 RTT 增量达到 %d ms 阈值", data.Threshold)
		if *data.Elevated {
			verdict = "采样观察到目标 RTT 增量达到阈值"
		}
		line := fmt.Sprintf("%s：%s，%s。%s。", path, comparison, verdict, host)
		return agent.ToolResult{Content: reply.Output, Summary: line, Conclusion: line}
	}
	return gap("脚本结果缺少可用于判定的字段")
}
