package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
type transportScript func(context.Context, auth.User, json.RawMessage) (edgeproto.SkillToolResult, error)

// SetTransportCheck supplies topology and the shipped skill script runner before investigations start.
func (m *Module) SetTransportCheck(lookup tcpTargetLookup, script transportScript) {
	m.tcpTargets, m.transportScript = lookup, script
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

func (m *Module) transportPrefetch(ctx context.Context, inc incidents.Incident, query string) []agent.Prefetch {
	tool := &agent.Tool{Name: TransportCheckName, MinRole: "viewer", ReadOnly: true, Schema: json.RawMessage(`{"type":"object"}`)}
	tool.Run = func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		var sample transportSample
		if err := json.Unmarshal(raw, &sample); err != nil {
			return agent.ToolResult{}, err
		}
		return m.runTransportCheck(ctx, user, inc, sample), nil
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

func (m *Module) runTransportCheck(ctx context.Context, user auth.User, inc incidents.Incident, sample transportSample) agent.ToolResult {
	if sample.Gap != "" {
		return transportGap("", sample.Gap)
	}
	endpoint := fmt.Sprintf("本机端口 %d", sample.Port)
	if sample.Direction == "client" {
		endpoint = fmt.Sprintf("远端端口 %d，未限定对端 IP", sample.Port)
		if ip, err := netip.ParseAddr(sample.RemoteIP); err == nil {
			endpoint = netip.AddrPortFrom(ip, uint16(sample.Port)).String()
		}
	} else if sample.RemoteIP == "" {
		endpoint += "，未限定对端 IP"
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
	result := transportConclusion(path, reply)
	if result.Observation == "" {
		result.Span = &agent.Span{Start: started, End: time.Now()}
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

func transportConclusion(path string, reply edgeproto.SkillToolResult) agent.ToolResult {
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
		Source       string   `json:"source"`
		Status       string   `json:"status"`
		Matched      int      `json:"matched"`
		Threshold    int      `json:"threshold_ms"`
		MinDelta     *float64 `json:"rtt_minus_min_ms"`
		HostBaseline *float64 `json:"host_baseline_rtt_ms"`
		HostDelta    *float64 `json:"rtt_minus_host_ms"`
		Elevated     *bool    `json:"elevated"`
		Basis        string   `json:"basis"`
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
	case "min_rtt_unavailable":
		return gap("ss 未提供同一连接的最小 RTT，有目标 RTT 的样本中同机对照也不足 3 条")
	case "socket_read_failed":
		return gap("无法读取套接字数据，请核对 Edge 取样权限及系统支持")
	case "invalid_remote_ip":
		return gap("远端 IP 无法用于取样")
	case "ok":
		useMin := data.Basis == "min_rtt" || data.Basis == "both"
		useHost := data.Basis == "host" || data.Basis == "both"
		if data.Source != "ss" || data.Matched <= 0 || data.Threshold <= 0 || data.Elevated == nil ||
			!useMin && !useHost || useMin && (data.MinDelta == nil || *data.MinDelta < 0) ||
			useHost && (data.HostDelta == nil || data.HostBaseline == nil || *data.HostBaseline < 0) {
			break
		}
		ms := func(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
		var comparisons []string
		if useMin {
			comparisons = append(comparisons, fmt.Sprintf("RTT 较同一连接的最小 RTT 高约 %s ms（增量中位数）", ms(*data.MinDelta)))
		}
		if useHost {
			comparisons = append(comparisons, fmt.Sprintf("目标 RTT 中位数与同机其他连接的差值为 %s ms（同机基线 %s ms）", ms(*data.HostDelta), ms(*data.HostBaseline)))
		} else if data.HostDelta == nil {
			comparisons = append(comparisons, "有目标 RTT 的样本中同机对照不足 3 条")
		}
		verdict := fmt.Sprintf("采样未见传输层 RTT 增量达到 %d ms 阈值", data.Threshold)
		if *data.Elevated {
			verdict = "采样显示传输层延迟升高"
		}
		line := fmt.Sprintf("%s：%s，%s。", path, strings.Join(comparisons, "，"), verdict)
		return agent.ToolResult{Content: reply.Output, Summary: line, Conclusion: line}
	}
	return gap("脚本结果缺少可用于判定的字段")
}
