package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/rca"
	"picus/internal/telemetry"
)

type rcaEvidenceOutput struct {
	Signal      string   `json:"signal"`
	Text        string   `json:"text"`
	TraceIDs    []string `json:"trace_ids,omitempty"`
	TemplateIDs []string `json:"template_ids,omitempty"`
	SampleRefs  []string `json:"sample_refs,omitempty"`
	Query       string   `json:"query,omitempty"`
}

type rcaLocationOutput struct {
	Service   string `json:"service"`
	Operation string `json:"operation"`
	Peer      string `json:"peer"`
}

type rcaCandidateOnset struct {
	Start  any    `json:"start"`
	End    any    `json:"end"`
	Metric string `json:"metric"`
}

type rcaRecurringOutput struct {
	Earlier []string `json:"earlier"`
	Note    string   `json:"note"`
}

type rcaCandidateOutput struct {
	presentation   rcaCandidatePresentation
	ID             string              `json:"id"`
	Object         string              `json:"object"`
	Kind           string              `json:"kind"`
	Change         rcaChangeOutput     `json:"change"`
	FirstFailure   *rcaLocationOutput  `json:"first_failure,omitempty"`
	Onset          *rcaCandidateOnset  `json:"onset,omitempty"`
	Recurring      *rcaRecurringOutput `json:"recurring,omitempty"`
	Ranks          map[string]any      `json:"ranks"`
	NeutralSignals []string            `json:"neutral_signals,omitempty"`
	Supports       []rcaEvidenceOutput `json:"supports"`
	Against        []string            `json:"against"`
}

type rcaExcludedOutput struct {
	messages []rca.Message
	Object   string `json:"object"`
	Kind     string `json:"kind"`
	Rule     string `json:"rule"`
	Reason   string `json:"reason"`
}

type rcaElevatedOutput struct {
	Object   string  `json:"object"`
	Kind     string  `json:"kind"`
	Metric   string  `json:"metric"`
	Baseline float64 `json:"baseline"`
}

type rcaCandidatesOutput struct {
	rcaEvidenceScope
	Verdict                 string               `json:"verdict"`
	AlertMetric             rca.MetricKind       `json:"alert_metric,omitempty"`
	ObservedMetrics         []rca.MetricKind     `json:"observed_metrics,omitempty"`
	MissingMetrics          []rca.MetricKind     `json:"missing_metrics,omitempty"`
	BaselineMinutes         *int                 `json:"baseline_minutes,omitempty"`
	BaselineRequiredMinutes int                  `json:"baseline_required_minutes,omitempty"`
	AlertService            string               `json:"alert_service"`
	AlertAt                 string               `json:"alert_at"`
	Window                  windowOut            `json:"window"`
	Candidates              []rcaCandidateOutput `json:"candidates"`
	Affected                []string             `json:"affected"`
	Excluded                []rcaExcludedOutput  `json:"excluded"`
	BlindSpots              []string             `json:"blind_spots"`
	Note                    string               `json:"note"`
	Elevated                []rcaElevatedOutput  `json:"elevated,omitempty"`

	AmbiguousScope []telemetry.RCAScopeConflict `json:"ambiguous_scope,omitempty"`
}

func (t *toolset) runRCACandidates(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	a, fault, q, err := t.rcaRequest(raw)
	if err != nil {
		return agent.ToolResult{}, err
	}
	metrics, traces, metricErr, traceErr := t.rcaObservations(ctx, user, fault, q)
	evidenceScope := a.scopeOutput(metrics.Scoped, metrics.ScopeUnverified || traces.ScopeUnverified && len(traces.Services) > 0)
	if metricErr != nil {
		evidenceScope = a.scopeOutput(traces.Scoped, traces.ScopeUnverified)
	}
	rcaMergeTraceScope(&metrics, traces, a.Service)
	if conflicts := rcaAmbiguity(a.Service, rcaServiceNames(metrics.Services), metrics.Ambiguous, traces.Ambiguous); len(conflicts) > 0 {
		out := rcaCandidatesOutput{
			rcaEvidenceScope: evidenceScope,
			Verdict:          rca.VerdictAmbiguousScope,
			AlertService:     a.Service,
			AlertAt:          t.formatTime(a.alertAt),
			Window:           windowOut{t.formatTime(fault.start), t.formatTime(fault.end)},
			Candidates:       []rcaCandidateOutput{},
			Affected:         []string{},
			Excluded:         []rcaExcludedOutput{},
			BlindSpots:       []string{},
			AmbiguousScope:   conflicts,
			Note:             rcaScopeNote(conflicts),
		}
		if err := out.fit(); err != nil {
			return agent.ToolResult{}, err
		}
		res, err := result(out, rcaAmbiguousSummary+"，未给出根因候选")
		res.Observation = agent.ObservationAmbiguousScope
		return fault.withSpan(res, err)
	}
	in := rca.Input{Alert: a.Service, AlertAt: a.alertAt, AlertHistory: -1,
		Location: t.location(), Fault: rca.Window{Start: fault.start, End: fault.end}}
	if alert, ok := ctx.Value(rcaAlertKey{}).(rcaAlert); ok &&
		a.Service == alert.service && (a.Namespace == "" || a.Namespace == alert.namespace) &&
		(a.Environment == "" || a.Environment == alert.environment) {
		in.AlertMetric = alert.metric
	}
	index := map[string]int{}
	object := func(name, kind string) *rca.ObjectSignals {
		if i, ok := index[name]; ok {
			if kind == rca.KindDatastore {
				in.Objects[i].Kind = kind
			}
			return &in.Objects[i]
		}
		index[name] = len(in.Objects)
		in.Objects = append(in.Objects, rca.ObjectSignals{Name: name, Kind: kind})
		return &in.Objects[len(in.Objects)-1]
	}
	if a.Service != "" {
		object(a.Service, rca.KindService)
	}
	if metricErr != nil {
		in.Unchecked = append(in.Unchecked, "指标不可用："+metricErr.Error())
	} else {
		var baselineBlind []string
		in.AlertHistory, baselineBlind = rcaAlertHistory(metrics, a.Service)
		in.Unchecked = append(in.Unchecked, baselineBlind...)
		for _, source := range append(append([]telemetry.RCAObject{}, metrics.Services...), metrics.Resources...) {
			o := object(source.Name, source.Kind)
			o.Kind, o.Hosts, o.Changes = source.Kind, source.Hosts, append(o.Changes, source.Changes...)
			o.Missing = append(o.Missing, source.Missing...)
			for _, m := range source.Metrics {
				o.Onsets = append(o.Onsets, rca.MetricOnset{Metric: m.Metric, Kind: m.Kind, Onset: m.Onset.Value(), Query: m.Query,
					Source: m.Source, ExtraFailures: m.ExtraFailures})
			}
		}
		for service, hosts := range metrics.Hosts {
			if i, ok := index[service]; ok {
				in.Objects[i].Hosts = append([]string(nil), hosts...)
			}
		}
		for _, edge := range metrics.Edges {
			e := rca.CallEdge{Client: edge.Client, Server: edge.Server}
			for _, m := range edge.Metrics {
				e.Onsets = append(e.Onsets, rca.MetricOnset{Metric: m.Metric, Kind: m.Kind, Onset: m.Onset.Value(), Query: m.Query,
					Source: m.Source, ExtraFailures: m.ExtraFailures})
			}
			in.Edges = append(in.Edges, e)
		}
		if len(metrics.Missing) > 0 {
			in.Unchecked = append(in.Unchecked, "指标："+strings.Join(metrics.Missing, "；"))
		}
		if len(metrics.Budget.Incomplete) > 0 {
			in.Unchecked = append(in.Unchecked, "指标预算未覆盖完整范围："+strings.Join(metrics.Budget.Incomplete, "；"))
		}
	}
	if traceErr != nil {
		in.Unchecked = append(in.Unchecked, "调用链不可用："+traceErr.Error())
	} else {
		in.TraceObjects = append([]string{}, traces.FaultObjects...)
		in.TraceSamples = traces.FaultSamples
		in.ErrorTraceSamples, in.SlowTraceSamples = traces.Failed, traces.Slow
		if len(traces.Missing) > 0 {
			in.Unchecked = append(in.Unchecked, "调用链："+strings.Join(traces.Missing, "；"))
		}
		if len(traces.Incomplete) > 0 {
			in.Unchecked = append(in.Unchecked, "调用链抽样未读全："+strings.Join(traces.Incomplete, "；"))
		}
		for _, name := range traces.Services {
			o := object(name, rca.KindService)
			if o.Errors == nil {
				o.Errors, o.Slows = []rca.ErrorStat{}, []rca.SlowStat{}
			}
		}
		for _, call := range traces.Calls {
			object(call.Client, rca.KindService)
			kind := rca.KindService
			if call.ConnectionType == "database" || call.ConnectionType == "messaging_system" {
				kind = rca.KindDatastore
			}
			object(call.Server, kind)
			found := false
			for _, edge := range in.Edges {
				found = found || edge.Client == call.Client && edge.Server == call.Server
			}
			if !found {
				in.Edges = append(in.Edges, rca.CallEdge{Client: call.Client, Server: call.Server})
			}
		}
		for _, row := range traces.Errors {
			kind := rca.KindService
			if row.ConnectionType == "database" || row.ConnectionType == "messaging_system" {
				kind = rca.KindDatastore
			}
			o := object(row.Location.Object(), kind)
			o.Errors = append(o.Errors, row)
		}
		for _, row := range traces.Slows {
			kind := rca.KindService
			if row.ConnectionType == "database" || row.ConnectionType == "messaging_system" {
				kind = rca.KindDatastore
			}
			o := object(row.Location.Object(), kind)
			o.Slows = append(o.Slows, row)
		}
		// Handled failures may explain retries but cannot support a terminal root cause.
		for _, row := range traces.Sides {
			kind := rca.KindService
			if row.ConnectionType == "database" || row.ConnectionType == "messaging_system" {
				kind = rca.KindDatastore
			}
			o := object(row.Location.Object(), kind)
			o.Sides = append(o.Sides, row)
		}
	}

	// Affected hosts select their services' logs, never a service_name equal to a host name.
	scope := logScope{How: "affected_services", Services: []string{}, requestedEnvironment: a.Environment}
	selected := map[string]bool{}
	addService := func(name string) {
		if name != "" && !selected[name] {
			selected[name] = true
			scope.Services = append(scope.Services, name)
		}
	}
	affected := map[string]bool{}
	for _, name := range metrics.Affected {
		affected[name] = true
	}
	for _, service := range metrics.Services {
		included := affected[service.Name]
		for _, host := range metrics.Hosts[service.Name] {
			included = included || affected[host]
		}
		if included {
			addService(service.Name)
		}
	}
	for _, row := range traces.Errors {
		addService(row.Service)
	}
	for _, row := range traces.Slows {
		addService(row.Service)
	}
	if metricErr == nil && len(scope.Services) == 0 {
		// Without a measured anomaly, logs may be the first visible change in the known closure.
		for _, service := range metrics.Services {
			addService(service.Name)
		}
	}
	var logLabel, logScopeNote string
	var logConflict bool
	if a.Environment != "" {
		logLabel, logScopeNote, logConflict = t.logEnvironment(ctx, user, fault, a.Environment)
	}
	if metricErr != nil {
		if a.Service != "" {
			fallback, blind := t.overviewScope(ctx, user, scopeArgs{Service: a.Service}, a.Environment)
			logConflict = logConflict || fallback.environmentConflict
			for _, name := range fallback.Services {
				addService(name)
			}
			for _, note := range blind {
				in.Unchecked = append(in.Unchecked, "日志范围："+note)
			}
		} else {
			for _, obj := range in.Objects {
				if obj.Kind == rca.KindService {
					addService(obj.Name)
				}
			}
		}
	}
	var logs logRouteOverview
	var logErr error
	logNotePrefix := "日志不可用："
	if logLabel == "" && a.Environment != "" && (logConflict || metrics.ScopeExcluded || traces.ScopeExcluded || len(metrics.Resolved) > 0) {
		logErr = fmt.Errorf("%s；同名服务的日志会混在一起，未计入", logScopeNote)
		logNotePrefix = "日志："
	} else if logLabel == "" && a.Environment != "" {
		in.Unchecked = append(in.Unchecked, "日志作用域未确认，缺少环境标签的日志仅供参考")
		evidenceScope.ScopeUnverified = true
	}
	if logErr == nil {
		scope.serviceLabel = t.logServiceLabel(ctx, user)
		scope.Selector = logSelector(scope.Services, scope.serviceLabel, "", "")
		if logLabel != "" {
			scope.setEnvironment(logLabel, a.Environment)
		}
		baseline, _, blind, baselineErr := t.overviewBaseline(ctx, user, fault, scope, "", "")
		for _, note := range blind {
			in.Unchecked = append(in.Unchecked, "日志基线："+note)
		}
		logErr = baselineErr
		if logErr == nil {
			logs, logErr = t.readLogOverview(ctx, user, fault, scope, baseline)
		}
	}
	sampleRefs := make(map[string]string, len(logs.Templates))
	if logErr != nil {
		in.Unchecked = append(in.Unchecked, logNotePrefix+logErr.Error())
	} else {
		if !logs.Scan.SevereComplete {
			in.Unchecked = append(in.Unchecked, "日志：warn 及以上没有读全，未返回的模板未知")
		}
		if !logs.Scan.BaselineSevereComplete {
			in.Unchecked = append(in.Unchecked, "日志：基线 warn 及以上没有读全，模板的新颖度可能未知")
		}
		if len(logs.Scan.Failed) > 0 {
			in.Unchecked = append(in.Unchecked, fmt.Sprintf("日志：%d 次查询失败", len(logs.Scan.Failed)))
		}
		if len(logs.Scan.LimitsHit) > 0 {
			in.Unchecked = append(in.Unchecked, "日志预算未读全："+strings.Join(logs.Scan.LimitsHit, "、"))
		}
		if logs.Lines.Fault.Severe+logs.Lines.Fault.Other == 0 {
			in.Unchecked = append(in.Unchecked, "日志：故障窗没有取到日志，不能据此判断正常")
		}
		for _, row := range logs.Templates {
			o := object(row.Service, rca.KindService)
			if row.Count > 0 && o.Templates == nil {
				o.Templates = []rca.LogSignal{}
			}
			if !logWarnPlus(row.Level) || (row.Change != "new" && row.Change != "surge") {
				continue
			}
			var at time.Time
			if ns, err := strconv.ParseInt(row.FirstNS, 10, 64); err == nil {
				at = time.Unix(0, ns)
			}
			o.Templates = append(o.Templates, rca.LogSignal{ID: row.ID, Change: row.Change, Level: row.Level, Lines: int(row.Count), FirstSeen: at, Text: row.Template})
			sampleRefs[row.ID] = row.SampleRef
		}
		for _, row := range logs.Unmerged {
			if row.Count > 0 {
				o := object(row.Service, rca.KindService)
				if o.Templates == nil {
					o.Templates = []rca.LogSignal{}
				}
			}
			if len(row.Singles) > 0 {
				in.Unchecked = append(in.Unchecked, "日志："+row.Service+" 有不可归并的单次原文，候选排序未把它当作模板；可用 log_overview 补查")
			}
		}
	}
	for i := range in.Objects {
		o := &in.Objects[i]
		known := false
		for _, m := range o.Onsets {
			known = known || m.Onset.Status == rca.StatusNormal || m.Onset.Status == rca.StatusAnomalous
		}
		if !known && !slices.Contains(o.Missing, "metrics") {
			o.Missing = append(o.Missing, "metrics")
		}
		if o.Kind == rca.KindService && (traceErr != nil || traces.Normal == 0 || !rca.HasFaultEvidence(traces.FaultKnown, traces.Failed, traces.Slow) || o.Errors == nil && o.Slows == nil) {
			o.Missing = append(o.Missing, "traces")
		}
		if o.Kind == rca.KindService && (logErr != nil || o.Templates == nil) {
			o.Missing = append(o.Missing, "logs")
		}
	}
	return t.rcaCandidateResult(in, fault, sampleRefs, evidenceScope)
}

func (t *toolset) rcaCandidateResult(in rca.Input, fault window, sampleRefs map[string]string, scope rcaEvidenceScope) (agent.ToolResult, error) {
	answer := rca.Rank(in)
	if scope.ScopeUnverified && answer.Verdict == rca.VerdictNoAnomaly {
		answer.Verdict = rca.VerdictInsufficientEvidence
		answer.Note = "作用域未确认，不能据此排除目标服务的异常。"
	}
	out := t.rcaCandidates(answer, in, fault, sampleRefs)
	out.rcaEvidenceScope = scope
	if err := out.fit(); err != nil {
		return agent.ToolResult{}, err
	}
	if out.Verdict == rca.VerdictInsufficientEvidence {
		return fault.withSpan(out.result(fmt.Sprintf("证据不足，%d 项盲区", len(out.BlindSpots))))
	}
	label := "根因候选"
	if out.Verdict == rca.VerdictInsufficientBaseline {
		// The summary must describe the same clues as the detailed output.
		label = "线索"
	}
	summary := fmt.Sprintf("%d 个%s，%d 项盲区", len(out.Candidates), label, len(out.BlindSpots))
	if len(out.Candidates) > 0 {
		summary += "；排序是调查起点"
	}
	return fault.withSpan(out.result(summary))
}

// The longest history retains the most complete recurrence evidence; recurrence is context, not proof of cause.
func (t *toolset) rcaRecurring(metrics []rca.MetricOnset) *rcaRecurringOutput {
	var selected *rca.Onset
	for i := range metrics {
		onset := &metrics[i].Onset
		if !onset.Quality.Recurring {
			continue
		}
		if selected == nil || len(onset.Earlier) > len(selected.Earlier) {
			selected = onset
		}
	}
	if selected == nil {
		return nil
	}
	earlier := make([]string, 0, len(selected.Earlier))
	for _, at := range selected.Earlier {
		earlier = append(earlier, t.formatTime(at))
	}
	return &rcaRecurringOutput{Earlier: earlier, Note: "此前在 " + strings.Join(earlier, "、") + " 也出现过同样的异常，说明这个现象不是这次才开始的；根因仍要以本次的工具结果为准。"}
}

// Caller-observed failures also belong to the callee, so its inbound caller metrics can describe its recurrence.
func (t *toolset) rcaCandidates(answer rca.Result, in rca.Input, fault window, sampleRefs map[string]string) rcaCandidatesOutput {
	out := rcaCandidatesOutput{
		Verdict: answer.Verdict, AlertService: in.Alert, AlertAt: t.formatTime(in.AlertAt), Window: windowOut{t.formatTime(fault.start), t.formatTime(fault.end)},
		AlertMetric: in.AlertMetric, ObservedMetrics: answer.ObservedMetrics, MissingMetrics: answer.MissingMetrics,
		Candidates: []rcaCandidateOutput{}, Affected: append([]string{}, answer.Affected...), Excluded: []rcaExcludedOutput{},
		BlindSpots: []string{},
	}
	var remarks []string
	insufficientBaseline := answer.Verdict == rca.VerdictInsufficientBaseline
	if insufficientBaseline {
		// Preserve zero minutes in JSON so absent history is not mistaken for inapplicability.
		minutes := int(in.AlertHistory / time.Minute)
		out.BaselineMinutes = &minutes
		out.BaselineRequiredMinutes = int(rca.MinBaselineHistory / time.Minute)
		if len(answer.Candidates) > 0 {
			remarks = append(remarks, "基线历史不足，下面是线索而不是根因候选；不能据此认定根因。")
		} else {
			remarks = append(remarks, "基线历史不足，不能据此认定根因。")
		}
	} else if answer.Verdict == rca.VerdictInsufficientEvidence {
		remarks = append(remarks, "证据不足：无法用告警对象自身在故障窗和对照窗的观测判断是否异常。")
	}
	if len(answer.Candidates) > 0 {
		remarks = append(remarks, rcaNote)
	}
	if answer.Note != "" {
		remarks = append(remarks, answer.Note)
	}
	for _, obj := range in.Objects {
		if obj.Name == in.Alert && t.rcaRecurring(obj.Onsets) != nil {
			remarks = append(remarks, rcaAlertRecurringNote)
			break
		}
	}
	seen := map[string]bool{}
	notes := append(append([]string{}, in.Unchecked...), answer.BlindSpots...)
	if insufficientBaseline {
		// Rank already includes unchecked data, with the baseline warning first.
		notes = answer.BlindSpots
	}
	for _, note := range notes {
		if !seen[note] {
			out.BlindSpots = append(out.BlindSpots, note)
			seen[note] = true
		}
	}
	for i, c := range answer.Candidates {
		row := rcaCandidateOutput{
			ID: fmt.Sprintf("C%d", i+1), Object: c.Object, Kind: c.Kind, Change: t.rcaChange(c.Change),
			Ranks:    map[string]any{"strength": nil, "trace": nil, "order": nil, "change": nil, "log": nil},
			Supports: []rcaEvidenceOutput{}, Against: []string{},
		}
		var recurringMetrics []rca.MetricOnset
		if c.Kind == rca.KindEdge {
			// An edge's history describes only that edge's observations.
			for _, edge := range in.Edges {
				if rca.EdgeName(edge.Client, edge.Server) == c.Object {
					recurringMetrics = edge.Onsets
					break
				}
			}
		} else {
			for _, obj := range in.Objects {
				if obj.Name == c.Object {
					recurringMetrics = append(recurringMetrics, obj.Onsets...)
					break
				}
			}
			if c.Kind == rca.KindService || c.Kind == rca.KindDatastore {
				for _, edge := range in.Edges {
					if edge.Server != c.Object {
						continue
					}
					for _, metric := range edge.Onsets {
						// Edge metrics identify the measurement side by name; only server_p99 is measured by the callee.
						if metric.Metric != "server_p99" {
							recurringMetrics = append(recurringMetrics, metric)
						}
					}
				}
			}
		}
		row.Recurring = t.rcaRecurring(recurringMetrics)
		if c.FirstFailure != nil {
			row.FirstFailure = &rcaLocationOutput{c.FirstFailure.Service, c.FirstFailure.Operation, c.FirstFailure.Peer}
		}
		if c.Onset != nil {
			metric := "missing"
			for _, obj := range in.Objects {
				if obj.Name != c.Object {
					continue
				}
				for _, m := range obj.Onsets {
					if m.Onset.Status == rca.StatusAnomalous && m.Onset.Start.Equal(c.Onset.Start) && m.Onset.End.Equal(c.Onset.End) {
						metric = m.Metric
						break
					}
				}
			}
			if c.Kind == rca.KindEdge || metric == "missing" {
				for _, edge := range in.Edges {
					if rca.EdgeName(edge.Client, edge.Server) != c.Object && edge.Server != c.Object {
						continue
					}
					for _, m := range edge.Onsets {
						if m.Onset.Status == rca.StatusAnomalous && m.Onset.Start.Equal(c.Onset.Start) && m.Onset.End.Equal(c.Onset.End) {
							metric = m.Metric
							break
						}
					}
				}
			}
			row.Onset = &rcaCandidateOnset{t.rcaTime(c.Onset.Start), t.rcaTime(c.Onset.End), metric}
		}
		for _, rank := range c.Ranks {
			if rank.Rank > 0 {
				row.Ranks[rank.Signal] = rank.Rank
			}
			if rank.Neutral {
				row.NeutralSignals = append(row.NeutralSignals, rank.Signal)
			}
		}
		row.presentation = rcaCandidatePresentation{ID: row.ID, Supports: [][]rca.Message{}, Against: [][]rca.Message{}}
		if c.Change.TrafficOrigin != "" {
			row.presentation.ChangeWhat = []rca.Message{{Code: "traffic_source", Params: rca.Params{"origin": c.Change.TrafficOrigin}}}
		}
		supports, supportLayer := rcaEvidenceWithoutLayer(c.Supports)
		rankOf := func(signal string) float64 {
			for _, rank := range c.Ranks {
				if rank.Signal == signal && !rank.Neutral {
					return rank.Rank
				}
			}
			return float64(rca.MaxCandidates + 1)
		}
		priority := func(e rca.Evidence) int {
			if (e.Signal == "strength" || e.Signal == "trace") && e.Strength > 0 {
				return 0
			}
			switch e.Signal {
			case "change":
				return 1
			case "log":
				return 2
			case "trace":
				return 4
			default:
				return 3
			}
		}
		sort.SliceStable(supports, func(i, j int) bool {
			a, b := supports[i], supports[j]
			if priority(a) != priority(b) {
				return priority(a) < priority(b)
			}
			if a.Signal != b.Signal && rankOf(a.Signal) != rankOf(b.Signal) {
				return rankOf(a.Signal) < rankOf(b.Signal)
			}
			return a.Strength > b.Strength
		})
		supports = rcaPrefixLayer(supports, supportLayer)
		for _, e := range supports {
			row.presentation.Supports = append(row.presentation.Supports, e.Messages)
			refs := make([]string, len(e.TemplateIDs))
			for i, id := range e.TemplateIDs {
				refs[i] = sampleRefs[id]
			}
			row.Supports = append(row.Supports, rcaEvidenceOutput{
				Signal: e.Signal, Text: e.Text, TraceIDs: rcaExampleIDs(e.TraceIDs),
				TemplateIDs: slices.Clone(e.TemplateIDs), SampleRefs: refs, Query: e.Query,
			})
		}
		againstRows := c.Against
		if insufficientBaseline {
			// Keep the baseline warning ahead of reordered or prefixed counter-evidence.
			row.Against = append(row.Against, againstRows[0].Text)
			row.presentation.Against = append(row.presentation.Against, againstRows[0].Messages)
			againstRows = againstRows[1:]
		}
		against, againstLayer := rcaEvidenceWithoutLayer(againstRows)
		againstPriority := func(signal string) int {
			switch signal {
			case "time":
				return 0
			case "topology", "trace":
				return 1
			case "order":
				return 2
			case "strength":
				return 3
			default:
				return 4
			}
		}
		sort.SliceStable(against, func(i, j int) bool {
			return againstPriority(against[i].Signal) < againstPriority(against[j].Signal)
		})
		against = rcaPrefixLayer(against, againstLayer)
		for _, e := range against {
			row.Against = append(row.Against, e.Text)
			row.presentation.Against = append(row.presentation.Against, e.Messages)
		}
		out.Candidates = append(out.Candidates, row)
	}
	for _, e := range answer.Excluded {
		out.Excluded = append(out.Excluded, rcaExcludedOutput{Object: e.Object, Kind: e.Kind, Rule: e.Rule, Reason: e.Reason, messages: e.Messages})
	}
	for _, e := range answer.Elevated {
		out.Elevated = append(out.Elevated, rcaElevatedOutput{e.Object, e.Kind, e.Metric, e.Baseline})
	}
	if len(out.Elevated) > 0 {
		// Elevated baselines describe persistent symptoms; onset quality contamination is a separate observation.
		remarks = append(remarks, rcaElevatedNote(out.Elevated))
	}
	out.Note = strings.Join(remarks, " ")
	return out
}

func rcaElevatedNote(rows []rcaElevatedOutput) string {
	var details []string
	seen := map[string]bool{}
	for _, row := range rows {
		if seen[row.Object] {
			continue
		}
		seen[row.Object] = true
		details = append(details, fmt.Sprintf("%s 的错误率长期偏高（基线中位数 %.1f%%）", row.Object, row.Baseline*100))
	}
	if len(details) == 0 {
		return ""
	}
	return "与自身历史相比不显著，但 " + strings.Join(details, "、") + "，可能是故障已持续占据基线；这不是根因结论，需要看指标的历史。"
}

func rcaCompactBlindSpots(notes []string) []string {
	groups := map[string][]string{}
	groupNames := map[string]map[string]bool{}
	seen := map[string]bool{}
	var other []string
	for _, note := range notes {
		if note == "" || seen[note] {
			continue
		}
		seen[note] = true
		grouped := false
		for _, category := range []string{"指标", "调用链", "日志"} {
			name, _, ok := strings.Cut(note, " 的"+category)
			if !ok || name == "" {
				continue
			}
			if groupNames[category] == nil {
				groupNames[category] = map[string]bool{}
			}
			if !groupNames[category][name] {
				groups[category] = append(groups[category], name)
				groupNames[category][name] = true
			}
			grouped = true
			break
		}
		if !grouped {
			other = append(other, note)
		}
	}
	var out []string
	for _, category := range []string{"指标", "调用链", "日志"} {
		names := groups[category]
		if len(names) == 0 {
			continue
		}
		out = append(out, category+"数据缺失或不足："+strings.Join(names, "、"))
	}
	return append(out, other...)
}

// Retain recurrence and elevated-baseline metadata while trimming secondary evidence.
func (out *rcaCandidatesOutput) fit() error {
	if out.Verdict == rca.VerdictAmbiguousScope {
		// There is no secondary evidence to trim, and every scope belongs to the diagnosis.
		size, err := logJSONSize(out)
		if err != nil {
			return err
		}
		if size > rcaCandidatesLimit {
			return userError("%s，作用域明细超过 %d 字节，请缩小服务或时间范围后重试", rcaAmbiguousSummary, rcaCandidatesLimit)
		}
		return nil
	}
	baseNote := out.Note
	elevatedNote := rcaElevatedNote(out.Elevated)
	if elevatedNote != "" {
		baseNote = strings.TrimSuffix(baseNote, " "+elevatedNote)
	}
	insufficientBaseline := out.Verdict == rca.VerdictInsufficientBaseline
	label := "候选"
	if insufficientBaseline {
		label = "线索"
	}
	var reduced []string
	record := func(what string) {
		for _, item := range reduced {
			if item == what {
				return
			}
		}
		reduced = append(reduced, what)
		out.Note = strings.TrimSpace(baseNote + " 输出已合并、缩减或省略：" + strings.Join(reduced, "、"))
		if len(out.Candidates) > 0 {
			out.Note += "；保留现有前三" + label + "及其最强支持和反证，原文编号可用于补查"
		}
		out.Note += "。"
		if elevatedNote != "" {
			out.Note += " " + elevatedNote
		}
	}
	before := strings.Join(out.BlindSpots, "\n")
	if insufficientBaseline {
		// Compact missing-data groups without moving the baseline warning from the first slot.
		out.BlindSpots = append(out.BlindSpots[:1:1], rcaCompactBlindSpots(out.BlindSpots[1:])...)
	} else {
		out.BlindSpots = rcaCompactBlindSpots(out.BlindSpots)
	}
	if strings.Join(out.BlindSpots, "\n") != before {
		record("按对象和种类合并盲区")
	}
	shorten := func(limit int) bool {
		changed := false
		cut := func(text string) string {
			value := rcaClipEvidence(text, limit, clip)
			changed = changed || value != text
			return value
		}
		for i := range out.Candidates {
			c := &out.Candidates[i]
			c.presentation.limit = limit
			c.Change.What = cut(c.Change.What)
			c.Change.Detail = cut(c.Change.Detail)
			if c.FirstFailure != nil {
				c.FirstFailure.Operation = cut(c.FirstFailure.Operation)
			}
			for j := range c.Supports {
				c.Supports[j].Text = cut(c.Supports[j].Text)
			}
			for j := range c.Against {
				// Every surviving clue must retain its full baseline warning.
				if insufficientBaseline && j == 0 {
					continue
				}
				c.Against[j] = cut(c.Against[j])
			}
		}
		return changed
	}
	for stage := 0; ; {
		size, err := logJSONSize(out)
		if err != nil || size <= rcaCandidatesLimit {
			return err
		}
		switch stage {
		case 0:
			if len(out.Excluded) > 0 {
				out.Excluded = out.Excluded[:len(out.Excluded)-1]
				record("排除项明细")
			} else {
				stage++
			}
		case 1:
			if len(out.Affected) > 0 {
				out.Affected = out.Affected[:len(out.Affected)-1]
				record("部分受影响对象")
			} else {
				stage++
			}
		case 2:
			for i := range out.Candidates {
				for j := range out.Candidates[i].Supports {
					if out.Candidates[i].Supports[j].Query != "" {
						out.Candidates[i].Supports[j].Query = ""
						record("重现查询")
					}
				}
			}
			stage++
		case 3:
			removed := false
			for i := len(out.Candidates) - 1; i >= rcaProtectedCandidates; i-- {
				c := &out.Candidates[i]
				// The first counter-evidence explains why even lower-ranked clues are not root-cause candidates.
				if len(c.Against) > 0 && (!insufficientBaseline || len(c.Against) > rcaProtectedAgainst) {
					c.Against = c.Against[:len(c.Against)-1]
					removed = true
				} else if len(c.Supports) > 1 {
					c.Supports = c.Supports[:len(c.Supports)-1]
					removed = true
				}
				if removed {
					record("第三名之后" + label + "的部分证据")
					break
				}
			}
			if !removed {
				stage++
			}
		case 4:
			if shorten(rcaBriefRunes) {
				record("过长证据文字")
			}
			stage++
		case 5:
			removed := false
			for i := min(rcaProtectedCandidates, len(out.Candidates)) - 1; i >= 0; i-- {
				c := &out.Candidates[i]
				if len(c.Against) > rcaProtectedAgainst {
					c.Against = c.Against[:len(c.Against)-1]
					removed = true
				} else if len(c.Supports) > rcaProtectedSupports {
					c.Supports = c.Supports[:len(c.Supports)-1]
					removed = true
				}
				if removed {
					record("前三" + label + "保护条数之外的证据")
					break
				}
			}
			if !removed {
				stage++
			}
		case 6:
			if len(out.Candidates) > rcaProtectedCandidates {
				out.Candidates = out.Candidates[:len(out.Candidates)-1]
				record("第三名之后的" + label)
			} else {
				stage++
			}
		case 7:
			if shorten(rcaCompactRunes) {
				record("证据的长文字细节")
			}
			stage++
		default:
			return userError("保留前三%s及必要证据后仍超过 8192 字节，请缩小服务或时间范围后重试", label)
		}
	}
}
