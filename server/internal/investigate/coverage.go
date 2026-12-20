package investigate

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/incidents"
)

const tcpHint = "传输耗时还缺独立观测。仅在故障仍持续、能核实同一条路径和网络命名空间时，可用 get_tcp_info 查调用主机的实际 remote（IP:端口）或服务端的 local_port。核对采样时间、对端和连接 RTT。快照不代表历史，无匹配或无法核实时保留缺口，不重复试。"

// Count independent sources, not calls. A search and its detail, or two ways
// of reading the same log store, cannot independently fill a gap in that store.
var evidenceSources = map[string]string{
	"query_promql": "metrics", "service_anomalies": "metrics", "get_service_overview": "metrics",
	"query_logql": "logs", overviewTool: "logs", "log_samples": "logs",
	"query_traces": "traces", "get_trace": "traces", "trace_error_summary": "traces",
}

func evidenceHint(b Setup) func(steps []agent.Step, args json.RawMessage) string {
	inc := b.Incident
	available := map[string]bool{}
	for _, t := range b.Tools {
		available[t.Name] = investigator.Can(t.MinRole) && t.ReadOnly && !t.FilesApproval &&
			(t.Source == "builtin" || t.Source == "" || t.Name == "run_skill_tool" && t.Source == "skill")
	}
	began := anchor(inc, b.Timeline).Add(-max(b.RuleWait, 0))
	names := incidents.ExactObjectNames(inc.Labels, cmp.Or(inc.Object, inc.Service))
	where := incidents.ScopeOf(inc.Labels)
	service := inc.Service != "" && inc.ObjectKind != incidents.ObjectHost
	latency := service && (isLatencyAlert(inc, "") || b.SkillRoute != nil && slices.Contains(b.SkillRoute.Skills, "service-latency"))

	return func(steps []agent.Step, args json.RawMessage) string {
		if !transportFiring(inc) || inc.ClosedAt != nil || len(names) == 0 {
			return ""
		}
		if args != nil {
			// The engine has already checked this submission. Leave repairs
			// and supported conclusions alone.
			var draft submission
			if json.Unmarshal(args, &draft) != nil || draft.Conclusion != conclusionInconclusive {
				return ""
			}
		}
		tried, seen, failed := map[string]bool{}, map[string]bool{}, map[string]int{}
		var missing, covered, attempts []tcpScope
		var tcpCalls int
		var unsplit, waiting, repairing bool
		for _, s := range steps {
			if s.Kind != agent.StepTool || s.Origin != "" {
				continue
			}
			if s.Name == TransportCheckName && s.Observation == transportInactive {
				// The prefetch rechecked the incident more recently than Setup.
				return ""
			}
			if s.Name == submitName {
				repairing = true
				continue
			}
			if s.Status == agent.StepDenied {
				tried[s.Name] = true
				continue
			}
			if s.Ref == "" || s.Status != agent.StepOK && s.Status != agent.StepError {
				continue
			}
			end := b.Started
			if finished := s.StartedAt.Add(time.Duration(s.DurationMS) * time.Millisecond); finished.After(end) {
				end = finished
			}
			if s.Name == "get_tcp_info" {
				tcpCalls++
				var endpoint tcpScope
				if json.Unmarshal(s.Arguments, &endpoint) != nil || s.Status == agent.StepError || endpoint.Host == "" {
					tried[s.Name] = true
				}
				// Count old samples against the budget, but they say nothing
				// about a new episode. Missing data doesn't justify a retry.
				var sample struct {
					At time.Time `json:"observed_at"`
				}
				if s.Observation == "" && json.Unmarshal([]byte(s.ResultContent()), &sample) == nil && !sample.At.IsZero() && sample.At.Before(began) {
					continue
				}
				if remote, err := netip.ParseAddrPort(endpoint.Remote); err == nil {
					endpoint.Remote = netip.AddrPortFrom(remote.Addr().Unmap(), remote.Port()).String()
				}
				attempts = append(attempts, endpoint)
				continue
			}
			if s.Span != nil && (s.Span.End.Before(began) || !end.IsZero() && s.Span.Start.After(end)) {
				continue
			}
			if len(s.Targets) != 0 && !observedInScope(s, inc.Labels, names) {
				continue
			}
			if s.Name == TransportCheckName || s.Name == "run_skill_tool" && available[s.Name] {
				endpoint, gap, ok := transportCoverage(s)
				if ok {
					repairing = false
					if gap {
						missing = append(missing, endpoint)
					} else {
						covered = append(covered, endpoint)
					}
				}
				continue
			}
			source := evidenceSources[s.Name]
			if source == "" || !available[s.Name] {
				continue
			}
			var scope struct{ Service, Namespace, Environment, Start, End string }
			_ = json.Unmarshal(s.Arguments, &scope)
			// Failed calls have no Span. Honor their explicit query window.
			if s.Span == nil {
				from, to := windowTime(scope.Start), windowTime(scope.End)
				if from != nil && !end.IsZero() && from.After(end) || to != nil && to.Before(began) {
					continue
				}
			}
			if scope.Service != "" && scope.Service != inc.Service ||
				scope.Namespace != "" && where.ServiceNamespace != "" && scope.Namespace != where.ServiceNamespace ||
				scope.Environment != "" && where.Environment != "" && scope.Environment != where.Environment {
				continue
			}
			repairing = false
			tried[s.Name] = true
			if s.Status == agent.StepError || s.Observation == agent.ObservationNoData || s.Observation == agent.ObservationPartialScan {
				failed[source]++
			} else if observes(s) {
				seen[source] = true
				if latency && s.Name == "get_trace" {
					single, wait := traceBreakdown(s, inc.Service, where.Environment, began, end)
					unsplit, waiting = unsplit || single, waiting || wait
				}
			}
		}
		if repairing || waiting {
			return ""
		}
		// The native snapshot has a shared three-call allowance, including
		// delegates. Never retry a failed read or a lookup of the same endpoint.
		if service && available["get_tcp_info"] && !tried["get_tcp_info"] && tcpCalls < agenttools.TCPInfoLimit {
			for _, endpoint := range missing {
				// The client script can filter by port alone. Without a peer IP,
				// only suggest verifying the endpoint before the first snapshot.
				if endpoint.Remote == "" && endpoint.LocalPort == 0 && len(attempts)+len(covered) > 0 {
					continue
				}
				if !slices.Contains(covered, endpoint) && !slices.Contains(attempts, endpoint) {
					return tcpHint
				}
			}
			if args != nil && unsplit && len(attempts)+len(covered) == 0 {
				return tcpHint
			}
			// A pair of empty log/metric queries can precede a useful trace.
			// Reserve the single hint for a specific gap until submission.
			if latency && args == nil && tcpCalls == 0 && len(covered) == 0 {
				return ""
			}
		}
		for source, count := range failed {
			if seen[source] || count < 2 && args == nil {
				continue
			}
			for _, tool := range []string{"query_promql", "query_traces", overviewTool} {
				other := evidenceSources[tool]
				if available[tool] && !tried[tool] && failed[other] == 0 && !seen[other] && (service || other == "metrics") {
					return "该方向尚未取得有效观测。若能核实目标和本轮故障窗口，可用 " + tool + " 从独立来源交叉核对，按需先 load_tools。已有充分证据或来源不可用时直接提交，缺测如实记录。"
				}
			}
		}
		return ""
	}
}

type tcpScope struct {
	Host      string `json:"host"`
	Remote    string `json:"remote"`
	LocalPort int    `json:"local_port"`
}

// Prefetch and the skill have different envelopes for the same read. A
// container's sockets are not addressable by the host-only snapshot tool.
func transportCoverage(s agent.Step) (endpoint tcpScope, gap, ok bool) {
	var sample transportSample
	raw := s.ResultContent()
	if s.Name == "run_skill_tool" {
		var matched bool
		sample, raw, matched = transportSkillCall(s)
		if !matched {
			return
		}
	} else if json.Unmarshal(s.Arguments, &sample) != nil {
		return
	}
	if sample.Host == "" || sample.Container != "" || sample.Gap != "" || sample.Port <= 0 || sample.Port > 65535 {
		return
	}
	endpoint.Host = sample.Host
	switch sample.Direction {
	case "client":
		if sample.RemoteIP == "" {
			break
		}
		ip, err := netip.ParseAddr(sample.RemoteIP)
		if err != nil {
			return
		}
		endpoint.Remote = netip.AddrPortFrom(ip.Unmap(), uint16(sample.Port)).String()
	case "server":
		endpoint.LocalPort = sample.Port
	default:
		return
	}
	var result struct{ Status string }
	_ = json.Unmarshal([]byte(raw), &result)
	if s.Status == agent.StepOK {
		if result.Status == "no_connections" || result.Status == "socket_read_failed" || result.Status == "invalid_remote_ip" ||
			s.Observation == ObservationTransportSnapshot || s.Observation == ObservationTransportCorroboration ||
			s.Name == TransportCheckName && observes(s) && s.Span != nil && !s.Span.Instant() ||
			s.Name == "run_skill_tool" && observes(s) {
			return endpoint, false, true
		}
	}
	return endpoint, true, true
}

// Only an undivided caller span suggests a missing breakdown at submission.
// A dominant wait followed by a client call on that same request is already
// useful separation; do not divert the investigation to the network.
func traceBreakdown(s agent.Step, service, environment string, began, end time.Time) (unsplit, waiting bool) {
	var trace struct {
		Start, Environment string
		Duration           float64 `json:"duration_ms"`
		Spans              []struct {
			Service, Operation, Kind string
			Parent                   string  `json:"parent_id"`
			Offset                   float64 `json:"offset_ms"`
			Duration                 float64 `json:"duration_ms"`
		}
	}
	if json.Unmarshal([]byte(s.ResultContent()), &trace) != nil || trace.Duration <= 0 ||
		environment != "" && trace.Environment != "" && trace.Environment != environment {
		return
	}
	if s.Span == nil {
		start := windowTime(trace.Start)
		if start == nil || start.Before(began) || !end.IsZero() && start.After(end) {
			return
		}
	}
	for _, span := range trace.Spans {
		if span.Service != service || span.Duration <= 0 {
			continue
		}
		if len(trace.Spans) == 1 {
			return true, false
		}
		op := strings.ToLower(span.Operation)
		if span.Parent == "" || span.Duration <= trace.Duration/2 || !strings.Contains(op, "wait") && !strings.Contains(op, "acquire") {
			continue
		}
		for _, send := range trace.Spans {
			if send.Service == service && send.Parent == span.Parent && send.Kind == "client" && send.Offset >= span.Offset+span.Duration && send.Duration > 0 {
				return false, true
			}
		}
	}
	return
}
