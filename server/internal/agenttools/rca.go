package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate/toolsets"
	"picus/internal/rca"
	"picus/internal/telemetry"
	"picus/internal/textutil"
)

const (
	// Keep each brief below its model-facing contract, including caveats about omitted evidence.
	rcaAnomaliesLimit  = 4096
	rcaTracesLimit     = 6144
	rcaCandidatesLimit = 8192
	// Match the log overview's default and widest fault window so all three sources can be compared.
	rcaDefaultMinutes = 30
	rcaMaxMinutes     = 360
	// Long diagnostic prose yields to evidence identities when a brief reaches its byte limit.
	rcaBriefRunes = 120
	// Compact wording leaves room for three candidates and their protected evidence in 8 KiB.
	rcaCompactRunes = 64
	// Two source links per location keep drill-down possible within the brief's byte budget.
	rcaTraceExamples = 2
	// Keep the reviewable top three and enough evidence to support and challenge each one.
	rcaProtectedCandidates = 3
	rcaProtectedSupports   = 2
	rcaProtectedAgainst    = 1
	// Three historical starts retain recurrence context when the 4 KiB metric brief needs compression.
	rcaRecurringEarlierLimit = 3
	rcaAlertRecurringNote    = "告警对象此前也出现过同样的异常，说明这个现象不是这次才开始的；根因仍要以本次的工具结果为准。"
	rcaNote                  = "分数只用于排序，不是概率；这是起点不是结论，需要结合证据人工确认。"
	rcaAmbiguousSummary      = "证据不足：同名服务落在多个作用域"
	// The scope list in the note stays short; the full list is in ambiguous_scope.
	rcaScopeDetailRunes = 160
)

// RCAReasonCodes lists the RCA verdict codes that have console text.
func RCAReasonCodes() []string {
	return []string{rca.VerdictAmbiguousScope, rca.VerdictInsufficientEvidence}
}

const rcaSchema = `{"type":"object","additionalProperties":false,"properties":{
    "service":{"type":"string","description":"告警服务，可省；给出时沿服务图检查上下游依赖。"},
    "namespace":{"type":"string","description":"告警服务的 service namespace，可省；告警带了就照抄，用来区分同名服务。"},
    "environment":{"type":"string","description":"告警服务的部署环境，可省；告警带了就照抄，用来区分同名服务。"},
    "alert_at":{"type":"string","description":"告警触发时刻，RFC3339；调查开场由系统填入，自己调用时可以照抄开场预取结果里的值，不知道就省略。"},
    "start":{"type":"string","description":"故障窗开始，RFC3339，通常是告警前 2 分钟；与 lookback_minutes 二选一。"},
    "end":{"type":"string","description":"故障窗结束，RFC3339，默认现在；恢复后可给恢复时刻。"},
    "lookback_minutes":{"type":"integer","minimum":1,"maximum":360,"default":30}
}}`

type rcaArgs struct {
	Service     string `json:"service"`
	Namespace   string `json:"namespace"`
	Environment string `json:"environment"`
	AlertAt     string `json:"alert_at"`
	timeArgs
	alertAt time.Time
}

type rcaAlertKey struct{}

type rcaAlert struct {
	service, namespace, environment string
	metric                          rca.MetricKind
}

// WithRCAAlert binds the incident's triggering metric to RCA calls for its service and scope.
func WithRCAAlert(ctx context.Context, inc incidents.Incident) context.Context {
	if inc.Service == "" || inc.ObjectKind != "" && inc.ObjectKind != incidents.ObjectService {
		return ctx
	}
	metric := rcaAlertMetric(inc)
	if metric == "" {
		return ctx
	}
	scope := incidents.ScopeOf(inc.Labels)
	return context.WithValue(ctx, rcaAlertKey{}, rcaAlert{inc.Service, scope.ServiceNamespace, scope.Environment, metric})
}

func rcaAlertMetric(inc incidents.Incident) rca.MetricKind {
	name := cmp.Or(inc.Rule, inc.Labels["alertname"])
	// Dependency latency measures a caller's outbound requests.
	if strings.HasPrefix(name, "Dependency") && strings.Contains(name, "Latency") {
		return ""
	}
	if inc.Labels[anomaly.LabelRulePack] == anomaly.RulePackAnomaly {
		switch anomaly.Category(inc.Labels[anomaly.LabelCategory]) {
		case anomaly.CategoryErrorRate:
			return rca.MetricErrorRate
		case anomaly.CategoryLatency:
			return rca.MetricLatency
		}
	}
	if rule, ok := anomaly.RuleForAlert(name); ok {
		switch rule.Profile.OnsetKind {
		case rca.MetricErrorRate, rca.MetricLatency:
			return rule.Profile.OnsetKind
		}
	}
	pattern := toolsets.TracingAlertPattern(name)
	switch {
	case strings.Contains(pattern, "ErrorRate"), strings.Contains(pattern, "5xxRate"):
		return rca.MetricErrorRate
	case strings.Contains(pattern, "Latency"):
		return rca.MetricLatency
	}
	return ""
}

func (t *toolset) rcaRequest(raw json.RawMessage) (rcaArgs, window, url.Values, error) {
	var a rcaArgs
	if err := decodeArgs(raw, &a); err != nil {
		return a, window{}, nil, err
	}
	w, err := t.logWindow(a.timeArgs, rcaDefaultMinutes, rcaMaxMinutes)
	if err != nil {
		return a, w, nil, err
	}
	if w.end.Sub(w.start) > time.Duration(rcaMaxMinutes)*time.Minute {
		return a, w, nil, userError("故障时间窗不能超过 6 小时，请缩短或分段查看")
	}
	a.alertAt = w.start.Add(rca.DefaultAlertLead)
	if a.AlertAt != "" {
		a.alertAt, err = parseTime("alert_at", a.AlertAt)
		if err != nil {
			return a, w, nil, err
		}
	}
	if a.alertAt.Before(w.start) {
		a.alertAt = w.start
	}
	if a.alertAt.After(w.end) {
		a.alertAt = w.end
	}
	q := url.Values{}
	if a.Service != "" {
		q.Set("service", a.Service)
	}
	if a.Namespace = strings.TrimSpace(a.Namespace); a.Namespace != "" {
		q.Set("namespace", a.Namespace)
	}
	if a.Environment = strings.TrimSpace(a.Environment); a.Environment != "" {
		q.Set("environment", a.Environment)
	}
	if a.AlertAt != "" {
		q.Set("alert_at", strconv.FormatInt(a.alertAt.Unix(), 10))
	}
	w.values(q)
	return a, w, q, nil
}

func (t *toolset) serviceAnomalies() agent.Tool {
	return tool("service_anomalies", "指标", []string{"异常检测", "基线", "anomalies", "metrics"},
		brief("要找告警服务及其上下游哪项指标先异常时用：返回故障前后请求量、错误率、延迟和资源的变化起点。"),
		"比较告警服务及其上下游依赖在故障前后的指标：请求量、错误率、P99、边与资源的异常起点区间、形状和状态变化。缺数据列为 missing；预算不足先缩短基线，保留故障窗。先用它找何处先变化，再用调用链或日志补查。分数只用于排序，不是概率；这是起点不是结论。", rcaSchema, t.runServiceAnomalies)
}

func (t *toolset) traceErrorSummary() agent.Tool {
	return tool("trace_error_summary", "调用链", []string{"慢调用", "终止错误", "tracing", "spans"},
		brief("要看故障窗内的调用链错在哪、慢在哪时用：返回错误终止位置和自耗时集中处，并与基线对比。"),
		"汇总故障窗内分片抽样的出错和慢调用链，与避开异常回溯区间的等长基线比较：终止错误的位置及占比，以及自耗时集中的位置。baseline 给出实际对照窗，缺少基线时对照未知。旁支单列，不计作根因支持；每处保留至多两个调用链编号，可用 get_trace 补查。sampling、incomplete、missing 说明覆盖范围，未采到不等于正常。分数只用于排序，不是概率；这是起点不是结论。", rcaSchema, t.runTraceErrorSummary)
}

func (t *toolset) getRCACandidates() agent.Tool {
	return tool("get_rca_candidates", "根因分析", []string{"故障归因", "下游依赖", "RCA", "root cause"},
		brief("要知道一次告警最可能是哪个下游依赖导致时用：合并指标、调用链和日志，返回带支持与反证的根因候选。", agent.RoleInvestigation),
		"从告警服务出发，合并指标异常起点、调用链终止错误与自耗时、受影响范围的日志模板，按确定性规则列出根因候选、各信号名次、支持与反证、被排除对象和盲区。任何一路不可用都列为未知，不当作正常。候选的 sample_refs 可直接交给本次运行的 log_samples，trace_ids 可交给 get_trace。先尝试推翻首位候选，再决定结论。分数只用于排序，不是概率；这是起点不是结论。", rcaSchema, t.runRCACandidates)
}

type rcaMetricOutput struct {
	Metric           string   `json:"metric"`
	Status           string   `json:"status"`
	Source           string   `json:"source,omitempty"`
	Direction        string   `json:"direction,omitempty"`
	OnsetStart       any      `json:"onset_start,omitempty"`
	OnsetEnd         any      `json:"onset_end,omitempty"`
	DetectedAt       any      `json:"detected_at,omitempty"`
	RecoveredAt      any      `json:"recovered_at,omitempty"`
	Shape            string   `json:"shape,omitempty"`
	Baseline         any      `json:"baseline,omitempty"`
	Peak             any      `json:"peak,omitempty"`
	Score            any      `json:"score,omitempty"`
	Quality          []string `json:"quality,omitempty"`
	RecurringEarlier []string `json:"recurring_earlier,omitempty"`
}

type rcaServiceOutput struct {
	Service string            `json:"service"`
	Kind    string            `json:"kind"`
	Status  string            `json:"status"`
	Metrics []rcaMetricOutput `json:"metrics,omitempty"`
}

type rcaResourceOutput struct {
	Object  string            `json:"object"`
	Kind    string            `json:"kind"`
	Status  string            `json:"status"`
	Metrics []rcaMetricOutput `json:"metrics,omitempty"`
}

type rcaEdgeOutput struct {
	Object  string            `json:"object"`
	Metrics []rcaMetricOutput `json:"metrics"`
}

type rcaChangeOutput struct {
	Kind   string     `json:"kind"`
	What   string     `json:"what,omitempty"`
	At     *windowOut `json:"at,omitempty"`
	Detail string     `json:"detail,omitempty"`
}

type rcaObjectChange struct {
	Object string `json:"object"`
	rcaChangeOutput
}

type rcaBudgetOutput struct {
	telemetry.RCABudget
	Baseline windowOut `json:"baseline"`
}

type rcaAnomaliesOutput struct {
	Window          windowOut           `json:"window"`
	AlertAt         string              `json:"alert_at"`
	Baseline        windowOut           `json:"baseline"`
	BaselineMinutes *int                `json:"baseline_minutes,omitempty"`
	StepSeconds     int                 `json:"step_seconds"`
	Services        []rcaServiceOutput  `json:"services"`
	Edges           []rcaEdgeOutput     `json:"edges"`
	Resources       []rcaResourceOutput `json:"resources"`
	Changes         []rcaObjectChange   `json:"changes"`
	Normal          []string            `json:"normal,omitempty"`
	NormalOmitted   int                 `json:"normal_omitted,omitempty"`
	Missing         []string            `json:"missing"`
	Budget          *rcaBudgetOutput    `json:"budget,omitempty"`
	Incomplete      []string            `json:"incomplete"`
	Note            string              `json:"note"`
	alert           string

	AmbiguousScope []telemetry.RCAScopeConflict `json:"ambiguous_scope,omitempty"`
}

func (t *toolset) rcaTime(at time.Time) any {
	if at.IsZero() {
		return nil
	}
	return t.formatTime(at)
}

// Historical starts describe repeated symptoms; recurrence does not establish a root cause.
func (t *toolset) rcaMetric(m telemetry.RCAMetric) rcaMetricOutput {
	o := m.Onset.Value()
	out := rcaMetricOutput{
		Metric: m.Metric, Status: o.Status, Source: m.Source, Direction: o.Direction,
		OnsetStart: t.rcaTime(o.Start), OnsetEnd: t.rcaTime(o.End), DetectedAt: t.rcaTime(o.DetectedAt),
		RecoveredAt: t.rcaTime(o.RecoveredAt),
		Shape:       o.Shape, Baseline: numberPtr(m.Onset.Baseline), Peak: numberPtr(m.Onset.Peak),
		Score: numberPtr(m.Onset.Score), Quality: []string{},
	}
	if o.Status != rca.StatusAnomalous {
		out.Score = nil
	}
	if o.Quality.ScaleFloored {
		out.Quality = append(out.Quality, "尺度触底")
	}
	if o.Quality.Contaminated {
		out.Quality = append(out.Quality, "基线含异常点")
	}
	if o.Quality.Recurring {
		for _, at := range o.Earlier {
			out.RecurringEarlier = append(out.RecurringEarlier, t.formatTime(at))
		}
	}
	if o.Quality.MissingRatio > 0 {
		out.Quality = append(out.Quality, fmt.Sprintf("缺点比例 %v", number(o.Quality.MissingRatio)))
	}
	if o.Quality.LowVolume {
		out.Quality = append(out.Quality, "请求量不足")
	}
	if o.Why != "" {
		out.Quality = append(out.Quality, o.Why)
	}
	return out
}

func (t *toolset) rcaChange(c rca.Change) rcaChangeOutput {
	out := rcaChangeOutput{Kind: c.Kind, What: c.What, Detail: c.Detail}
	if out.Kind == "" {
		out.Kind = rca.ChangeUnknown
	}
	if !c.At.Start.IsZero() && !c.At.End.IsZero() {
		out.At = &windowOut{t.formatTime(c.At.Start), t.formatTime(c.At.End)}
	}
	return out
}

// Repeated failures remain visible because an unhealthy baseline cannot establish normal operation.
func (t *toolset) rcaMetrics(metrics []telemetry.RCAMetric) (string, []rcaMetricOutput) {
	status := rca.StatusNormal
	out := []rcaMetricOutput{}
	for _, m := range metrics {
		if m.Onset.Status == rca.StatusAnomalous {
			status = rca.StatusAnomalous
		} else if status != rca.StatusAnomalous && m.Onset.Status != rca.StatusNormal {
			status = m.Onset.Status
		}
		if m.Onset.Status != rca.StatusNormal || m.Source == "callers" {
			out = append(out, t.rcaMetric(m))
		}
	}
	if len(metrics) == 0 {
		status = rca.StatusMissing
	}
	return status, out
}

func rcaHasRecurring(metrics []rcaMetricOutput) bool {
	for _, metric := range metrics {
		if len(metric.RecurringEarlier) > 0 {
			return true
		}
	}
	return false
}

func rcaServiceNames(services []telemetry.RCAObject) []string {
	names := make([]string, 0, len(services))
	for _, service := range services {
		names = append(names, service.Name)
	}
	return names
}

func rcaAmbiguity(alert string, names []string, lists ...[]telemetry.RCAScopeConflict) []telemetry.RCAScopeConflict {
	inScope := map[string]bool{alert: true}
	for _, name := range names {
		inScope[name] = true
	}
	byName := map[string][]telemetry.RCAScope{}
	for _, list := range lists {
		for _, conflict := range list {
			if len(names) == 0 || inScope[conflict.Service] {
				byName[conflict.Service] = append(byName[conflict.Service], conflict.Scopes...)
			}
		}
	}
	var conflicts []telemetry.RCAScopeConflict
	for name, scopes := range byName {
		slices.SortFunc(scopes, telemetry.RCAScope.Compare)
		conflicts = append(conflicts, telemetry.RCAScopeConflict{Service: name, Scopes: slices.Compact(scopes)})
	}
	slices.SortFunc(conflicts, func(a, b telemetry.RCAScopeConflict) int { return cmp.Compare(a.Service, b.Service) })
	return conflicts
}

func rcaScopeNote(conflicts []telemetry.RCAScopeConflict) string {
	const intro = "同名服务作用域混在一起："
	const explanation = "。指标和调用链按服务名汇总，不能当作目标服务的证据，也不据此给出根因候选。"
	var services []string
	for _, conflict := range conflicts[:min(5, len(conflicts))] {
		var scopes []string
		for _, scope := range conflict.Scopes {
			var parts []string
			if scope.Namespace != "" {
				parts = append(parts, "namespace="+scope.Namespace)
			}
			if scope.Environment != "" {
				parts = append(parts, "环境="+scope.Environment)
			}
			scopes = append(scopes, strings.Join(parts, "，"))
		}
		services = append(services, conflict.Service+"（"+strings.Join(scopes, "、")+"）")
	}
	suffix := ""
	if len(conflicts) > 5 {
		suffix = fmt.Sprintf("等 %d 个", len(conflicts))
	}
	namespace, environment, attribute := telemetry.RCAScopeQueryFields()
	advice := fmt.Sprintf("可用 query_promql 按 %s、%s 标签分开查，或用 query_traces 按资源属性 %s 过滤。", namespace, environment, attribute)
	// Only the scope list is clipped: the explanation and the follow-up guidance always stay whole.
	details := textutil.ClipRunes(strings.Join(services, "；"), rcaScopeDetailRunes)
	return intro + details + suffix + explanation + advice
}

// Merge trace-observed calls before choosing the scope: a missing graph edge must not hide metrics.
func rcaMergeTraceScope(metrics *telemetry.RCAAnomaliesResponse, traces telemetry.RCATracesResponse, alert string) {
	index := map[string]int{}
	for i := range metrics.Services {
		index[metrics.Services[i].Name] = i
	}
	traced := map[string]bool{}
	for _, name := range traces.Services {
		traced[name] = true
	}
	ensure := func(name, connection string) {
		if name == "" {
			return
		}
		i, ok := index[name]
		if !ok {
			i = len(metrics.Services)
			index[name] = i
			metrics.Services = append(metrics.Services, telemetry.RCAObject{Name: name, Kind: rca.KindService,
				Metrics: []telemetry.RCAMetric{}, Missing: []string{"metrics", "traces"}})
		}
		obj := &metrics.Services[i]
		if connection == "database" || connection == "messaging_system" {
			obj.Kind = rca.KindDatastore
			obj.Missing = nil
			known := false
			for _, metric := range obj.Metrics {
				known = known || metric.Onset.Status == rca.StatusNormal || metric.Onset.Status == rca.StatusAnomalous
			}
			if !known {
				obj.Missing = []string{"metrics"}
			}
		} else if traced[name] {
			missing := obj.Missing[:0]
			for _, what := range obj.Missing {
				if what != "traces" {
					missing = append(missing, what)
				}
			}
			obj.Missing = missing
		}
	}
	for _, name := range traces.Services {
		ensure(name, "")
	}
	edges := map[string]bool{}
	for _, edge := range metrics.Edges {
		edges[rca.EdgeName(edge.Client, edge.Server)] = true
	}
	for _, call := range traces.Calls {
		ensure(call.Client, "")
		ensure(call.Server, call.ConnectionType)
		name := rca.EdgeName(call.Client, call.Server)
		if !edges[name] {
			metrics.Edges = append(metrics.Edges, telemetry.RCAEdge{Client: call.Client, Server: call.Server, ConnectionType: call.ConnectionType})
			edges[name] = true
		}
	}
	resources := metrics.Resources[:0]
	for _, obj := range metrics.Resources {
		if i, ok := index[obj.Name]; ok && metrics.Services[i].Kind == rca.KindDatastore {
			continue
		}
		resources = append(resources, obj)
	}
	metrics.Resources = resources
	if alert == "" {
		return
	}
	ensure(alert, "")
	down, up := telemetry.RCAClosure(alert, metrics.Edges, false), telemetry.RCAClosure(alert, metrics.Edges, true)
	inScope, hosts := map[string]bool{}, map[string]bool{}
	for name := range down {
		inScope[name] = true
	}
	for name := range up {
		inScope[name] = true
	}
	services := metrics.Services[:0]
	for _, obj := range metrics.Services {
		if inScope[obj.Name] {
			services = append(services, obj)
			for _, host := range metrics.Hosts[obj.Name] {
				hosts[host] = true
			}
		}
	}
	metrics.Services = services
	resources = metrics.Resources[:0]
	for _, obj := range metrics.Resources {
		if inScope[obj.Name] || hosts[obj.Name] {
			resources = append(resources, obj)
		}
	}
	metrics.Resources = resources
	scopedEdges := metrics.Edges[:0]
	for _, edge := range metrics.Edges {
		if inScope[edge.Client] && inScope[edge.Server] {
			scopedEdges = append(scopedEdges, edge)
		}
	}
	metrics.Edges = scopedEdges
	affected := metrics.Affected[:0]
	for _, name := range metrics.Affected {
		if inScope[name] || hosts[name] {
			affected = append(affected, name)
		}
	}
	metrics.Affected = affected
}

// Read metrics first so the trace control window can end before any anomalous onset in scope.
func (t *toolset) rcaObservations(ctx context.Context, user auth.User, fault window, q url.Values) (telemetry.RCAAnomaliesResponse, telemetry.RCATracesResponse, error, error) {
	var metrics telemetry.RCAAnomaliesResponse
	var traces telemetry.RCATracesResponse
	metricQuery := url.Values{}
	fault.values(metricQuery)
	for _, key := range []string{"service", "namespace", "environment"} {
		if value := q.Get(key); value != "" {
			metricQuery.Set(key, value)
		}
	}
	metricErr := t.get(ctx, user, "/api/v1/telemetry/rca/anomalies", metricQuery, &metrics)
	traceQuery := url.Values{}
	for key, values := range q {
		traceQuery[key] = append([]string(nil), values...)
	}
	if metricErr == nil {
		if earliest := rcaEarliestOnset(metrics, q.Get("service")); !earliest.IsZero() {
			traceQuery.Set("baseline_end", earliest.Format(time.RFC3339Nano))
		}
	}
	traceErr := t.get(ctx, user, "/api/v1/telemetry/rca/traces", traceQuery, &traces)
	return metrics, traces, metricErr, traceErr
}

func rcaEarliestOnset(metrics telemetry.RCAAnomaliesResponse, alert string) time.Time {
	scope := map[string]bool{}
	if alert != "" {
		for _, reverse := range []bool{false, true} {
			for name := range telemetry.RCAClosure(alert, metrics.Edges, reverse) {
				scope[name] = true
			}
		}
		for service, hosts := range metrics.Hosts {
			if scope[service] {
				for _, host := range hosts {
					scope[host] = true
				}
			}
		}
	}
	var earliest time.Time
	consider := func(rows []telemetry.RCAMetric) {
		for _, row := range rows {
			o := row.Onset
			if o.Status != rca.StatusAnomalous || o.Start.IsZero() {
				continue
			}
			if earliest.IsZero() || o.Start.Before(earliest) {
				earliest = o.Start
			}
		}
	}
	for _, obj := range append(append([]telemetry.RCAObject{}, metrics.Services...), metrics.Resources...) {
		if alert == "" || scope[obj.Name] {
			consider(obj.Metrics)
		}
	}
	for _, edge := range metrics.Edges {
		if alert == "" || scope[edge.Client] && scope[edge.Server] {
			consider(edge.Metrics)
		}
	}
	return earliest
}

// Only complete own-span queries over a long enough baseline can establish insufficient platform history.
func rcaAlertHistory(metrics telemetry.RCAAnomaliesResponse, alert string) (time.Duration, []string) {
	if alert == "" {
		return -1, nil
	}
	var blind []string
	// Query failures and truncation leave coverage unknown rather than proving absent history.
	if !metrics.RequestsComplete {
		blind = append(blind, "告警服务的请求量查询失败或不完整，无法判断基线历史是否充足")
	}
	// The point budget shortens the query window without shortening the platform's retained history.
	baseline := metrics.Budget.Baseline.End.Sub(metrics.Budget.Baseline.Start)
	if baseline < rca.MinBaselineHistory {
		blind = append(blind, fmt.Sprintf("时间窗过长，基线被压缩到 %.1f 分钟，请缩短时间窗后重试", baseline.Minutes()))
	}
	if len(blind) > 0 {
		return -1, blind
	}
	for _, obj := range metrics.Services {
		if obj.Name == alert && obj.Kind == rca.KindService && !slices.Contains(obj.Missing, "metrics") {
			return obj.HistoryCovered, nil
		}
	}
	return -1, nil
}

// rcaServiceLabels names a service observed under a scoped request: every service carries the
// environment the store was filtered by, the alert service also its namespace.
func rcaServiceLabels(name, alert string, scoped *telemetry.RCAScope) map[string]string {
	var scope incidents.Scope
	if scoped != nil {
		scope.Environment = scoped.Environment
		if name == alert {
			scope.ServiceNamespace = scoped.Namespace
		}
	}
	labels := scope.ServiceLabels()
	labels["service_name"] = name
	return labels
}

// Recurrence on the alert's own metrics is context for investigation, not a root-cause verdict.
func (t *toolset) runServiceAnomalies(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	a, fault, q, err := t.rcaRequest(raw)
	if err != nil {
		return agent.ToolResult{}, err
	}
	resp, traces, metricErr, traceErr := t.rcaObservations(ctx, user, fault, q)
	if metricErr != nil {
		return agent.ToolResult{}, metricErr
	}
	hostResourcesKnown := false
	for _, obj := range resp.Resources {
		if obj.Kind == rca.KindHost {
			for _, metric := range obj.Metrics {
				hostResourcesKnown = hostResourcesKnown || metric.Onset.Status == rca.StatusNormal || metric.Onset.Status == rca.StatusAnomalous
			}
		}
	}
	rcaMergeTraceScope(&resp, traces, a.Service)
	if traceErr != nil {
		resp.Missing = append(resp.Missing, "调用链拓扑不可用："+traceErr.Error())
	}
	out := rcaAnomaliesOutput{
		Window:      windowOut{t.formatTime(resp.Window.Start), t.formatTime(resp.Window.End)},
		AlertAt:     t.formatTime(a.alertAt),
		Baseline:    windowOut{t.formatTime(resp.Baseline.Start), t.formatTime(resp.Baseline.End)},
		StepSeconds: resp.Budget.StepSeconds, Budget: &rcaBudgetOutput{resp.Budget, windowOut{t.formatTime(resp.Budget.Baseline.Start), t.formatTime(resp.Budget.Baseline.End)}},
		Services: []rcaServiceOutput{}, Edges: []rcaEdgeOutput{}, Resources: []rcaResourceOutput{},
		Changes: []rcaObjectChange{}, Missing: append([]string{}, resp.Missing...), Incomplete: []string{}, Note: rcaNote,
		alert: a.Service,
	}
	history, baselineBlind := rcaAlertHistory(resp, a.Service)
	out.Missing = append(out.Missing, baselineBlind...)
	if history >= 0 {
		// Report complete minutes without overstating the available baseline.
		minutes := int(history / time.Minute)
		out.BaselineMinutes = &minutes
	}
	if !hostResourcesKnown {
		out.Missing = append(out.Missing, "主机资源指标整体缺失")
	}
	for _, obj := range resp.Services {
		for _, missing := range obj.Missing {
			if missing != "metrics" {
				out.Missing = append(out.Missing, obj.Name+" 的调用链数据缺失")
			}
		}
	}
	if conflicts := rcaAmbiguity(a.Service, rcaServiceNames(resp.Services), resp.Ambiguous, traces.Ambiguous); len(conflicts) > 0 {
		out.AmbiguousScope = conflicts
		out.Normal = []string{}
		out.Missing = rcaCompactBlindSpots(out.Missing)
		out.Note = rcaScopeNote(conflicts) + " " + rcaNote
		res, err := result(out, rcaAmbiguousSummary)
		res.Observation = agent.ObservationAmbiguousScope
		return fault.withSpan(res, err)
	}
	// The route can name objects whose metrics are all missing, including the requested service.
	hasData := func(obj telemetry.RCAObject) bool {
		return len(obj.Changes) > 0 || slices.ContainsFunc(obj.Metrics, func(metric telemetry.RCAMetric) bool {
			switch metric.Onset.Status {
			case rca.StatusNormal, rca.StatusAnomalous, rca.StatusInsufficient:
				return true
			}
			return false
		})
	}
	var targets []agent.Target
	alertRecurring := false
	for _, obj := range resp.Services {
		if obj.Kind == rca.KindService && hasData(obj) {
			targets = appendTarget(targets, rcaServiceLabels(obj.Name, a.Service, resp.Scoped))
		}
		status, metrics := t.rcaMetrics(obj.Metrics)
		if obj.Name == a.Service && rcaHasRecurring(metrics) {
			alertRecurring = true
		}
		if obj.Kind == rca.KindService && slices.Contains(obj.Missing, "metrics") {
			// Caller measurements cannot establish whether the callee's own spans are normal.
			ownMetrics := map[string]bool{"error_rate": true, "p99": true, "rps": true}
			kept := metrics[:0]
			for _, row := range metrics {
				if row.Source != "" || !ownMetrics[row.Metric] {
					kept = append(kept, row)
				}
			}
			metrics = kept
			for _, name := range []string{"error_rate", "p99", "rps"} {
				metrics = append(metrics, rcaMetricOutput{Metric: name, Status: rca.StatusMissing})
			}
			if status != rca.StatusAnomalous {
				status = rca.StatusMissing
			}
		} else if slices.Contains(obj.Missing, "metrics") && status != rca.StatusAnomalous {
			status = rca.StatusMissing
		}
		if len(obj.Changes) > 0 {
			status = rca.StatusAnomalous
		}
		if status == rca.StatusNormal {
			out.Normal = append(out.Normal, obj.Name)
		} else {
			out.Services = append(out.Services, rcaServiceOutput{obj.Name, obj.Kind, status, metrics})
		}
		for _, c := range obj.Changes {
			out.Changes = append(out.Changes, rcaObjectChange{obj.Name, t.rcaChange(c)})
		}
	}
	// Protect the alert and measured changes before gaps; normal objects share one name list.
	sort.SliceStable(out.Services, func(i, j int) bool {
		a, b := out.Services[i], out.Services[j]
		priority := func(row rcaServiceOutput) int {
			if row.Service == out.alert {
				return 0
			}
			switch row.Status {
			case rca.StatusAnomalous:
				return 1
			case rca.StatusMissing:
				return 2
			case rca.StatusInsufficient:
				return 3
			default:
				return 4
			}
		}
		if priority(a) != priority(b) {
			return priority(a) < priority(b)
		}
		first := func(ms []rcaMetricOutput) time.Time {
			var earliest time.Time
			for _, m := range ms {
				if m.Status != rca.StatusAnomalous || m.Shape == rca.ShapeSpike || m.Shape == rca.ShapeIntermittent {
					continue
				}
				value, _ := m.OnsetStart.(string)
				at, _ := time.Parse(time.RFC3339, value)
				if earliest.IsZero() || at.Before(earliest) {
					earliest = at
				}
			}
			return earliest
		}
		left, right := first(a.Metrics), first(b.Metrics)
		if left.IsZero() != right.IsZero() {
			return !left.IsZero()
		}
		if !left.Equal(right) {
			return left.Before(right)
		}
		return a.Service < b.Service
	})
	for _, edge := range resp.Edges {
		_, metrics := t.rcaMetrics(edge.Metrics)
		anomalous := []rcaMetricOutput{}
		for _, m := range metrics {
			if m.Status == rca.StatusAnomalous {
				anomalous = append(anomalous, m)
			}
		}
		if len(anomalous) > 0 {
			out.Edges = append(out.Edges, rcaEdgeOutput{rca.EdgeName(edge.Client, edge.Server), anomalous})
		}
	}
	for _, obj := range resp.Resources {
		if obj.Kind == rca.KindHost && !hostResourcesKnown {
			continue
		}
		if obj.Kind == rca.KindHost && hasData(obj) {
			targets = appendTarget(targets, map[string]string{"host": obj.Name})
		}
		status, metrics := t.rcaMetrics(obj.Metrics)
		if obj.Name == a.Service && rcaHasRecurring(metrics) {
			alertRecurring = true
		}
		if len(obj.Changes) > 0 {
			status = rca.StatusAnomalous
		}
		if status == rca.StatusNormal {
			out.Normal = append(out.Normal, obj.Name)
		} else {
			out.Resources = append(out.Resources, rcaResourceOutput{obj.Name, obj.Kind, status, metrics})
		}
		for _, c := range obj.Changes {
			out.Changes = append(out.Changes, rcaObjectChange{obj.Name, t.rcaChange(c)})
		}
	}
	if alertRecurring {
		out.Note += " " + rcaAlertRecurringNote
	}
	seenNormal := map[string]bool{}
	for _, row := range out.Services {
		seenNormal[row.Service] = true
	}
	for _, row := range out.Resources {
		seenNormal[row.Object] = true
	}
	normal := out.Normal[:0]
	for _, name := range out.Normal {
		if !seenNormal[name] {
			seenNormal[name] = true
			normal = append(normal, name)
		}
	}
	out.Normal = normal
	sort.Strings(out.Normal)
	out.Missing = rcaCompactBlindSpots(out.Missing)
	verdict := t.anomaliesVerdict(a, fault, out)
	if err := out.fit(); err != nil {
		return agent.ToolResult{}, err
	}
	summary := fmt.Sprintf("%d 个服务的指标起点与状态变化", len(resp.Services))
	finish := fault.withTargets(targets)
	if verdict != "" {
		return finish(concluded(out, summary, verdict))
	}
	return finish(result(out, summary))
}

// anomaliesVerdict is the conclusion of a comparison that found no object, edge or resource with an
// anomaly or a change of state; "" when it found one. Objects whose data was missing or too short to
// judge are no evidence either way: they are named as blind spots, and when nothing at all could be
// judged the conclusion says there is no data.
func (t *toolset) anomaliesVerdict(a rcaArgs, fault window, out rcaAnomaliesOutput) string {
	if t.verdicts.Off || len(out.Edges) > 0 || len(out.Changes) > 0 {
		return ""
	}
	var unjudged []string
	for _, row := range out.Services {
		if row.Status == rca.StatusAnomalous {
			return ""
		}
		unjudged = append(unjudged, row.Service+"（"+rcaStatusText(row.Status)+"）")
	}
	for _, row := range out.Resources {
		if row.Status == rca.StatusAnomalous {
			return ""
		}
		unjudged = append(unjudged, row.Object+"（"+rcaStatusText(row.Status)+"）")
	}
	var blind []string
	if len(unjudged) > 0 {
		blind = append(blind, "无法判断的对象："+strings.Join(unjudged, "、"))
	}
	blind = append(blind, out.Missing...)
	blind = append(blind, out.Incomplete...)
	source := fmt.Sprintf("指标，对照基线 %s 至 %s", out.Baseline.Start, out.Baseline.End)
	if len(out.Normal) == 0 {
		return noDataConclusion("service_anomalies", rcaSubject(a.Service), t.span(fault), source,
			"没有一个对象的指标可以判断", "可能是指标没有采集、基线不足，或服务没有上报调用链。", blind...)
	}
	found := fmt.Sprintf("%d 个对象（%s）的请求量、错误率、P99 与资源指标都没有异常起点或状态变化", len(out.Normal), strings.Join(out.Normal[:min(len(out.Normal), 12)], "、"))
	if len(out.Normal) > 12 {
		found = fmt.Sprintf("%d 个对象（%s 等）的请求量、错误率、P99 与资源指标都没有异常起点或状态变化", len(out.Normal), strings.Join(out.Normal[:12], "、"))
	}
	return noChangeConclusion("service_anomalies", rcaSubject(a.Service), t.span(fault), source, found, blind...)
}

// rcaStatusText words a status that is neither normal nor anomalous.
func rcaStatusText(status string) string {
	switch status {
	case rca.StatusMissing:
		return "数据缺失"
	case rca.StatusInsufficient:
		return "基线不足"
	}
	return status
}

// Keep recurring symptoms alongside an anomalous representative and missing own span metrics: repeated faults remain diagnostically relevant.
func rcaMetricSummary(rows []rcaMetricOutput, service bool) []rcaMetricOutput {
	keep := map[int]bool{}
	anomalous, other, callers := -1, -1, -1
	for i, row := range rows {
		if len(row.RecurringEarlier) > 0 {
			keep[i] = true
		}
		if row.Status == rca.StatusMissing && row.Source == "" && service &&
			(row.Metric == "error_rate" || row.Metric == "p99" || row.Metric == "rps") {
			keep[i] = true
		}
		if row.Status == rca.StatusAnomalous && anomalous < 0 {
			anomalous = i
		} else if row.Source == "callers" && callers < 0 {
			callers = i
		} else if row.Status != rca.StatusNormal && other < 0 {
			other = i
		}
	}
	if anomalous >= 0 {
		keep[anomalous] = true
	} else if callers >= 0 {
		keep[callers] = true
	} else if len(keep) == 0 && other >= 0 {
		keep[other] = true
	}
	out := make([]rcaMetricOutput, 0, len(keep))
	for i, row := range rows {
		if keep[i] {
			out = append(out, row)
		}
	}
	return out
}

// Recurrence context outlives secondary numeric and time detail because repeated faults must remain visible in a compact brief.
func (out *rcaAnomaliesOutput) fit() error {
	omitted := 0
	baseIncomplete := append([]string(nil), out.Incomplete...)
	visit := func(fn func(*rcaMetricOutput)) {
		for i := range out.Services {
			for j := range out.Services[i].Metrics {
				fn(&out.Services[i].Metrics[j])
			}
		}
		for i := range out.Resources {
			for j := range out.Resources[i].Metrics {
				fn(&out.Resources[i].Metrics[j])
			}
		}
		for i := range out.Edges {
			for j := range out.Edges[i].Metrics {
				fn(&out.Edges[i].Metrics[j])
			}
		}
	}
	for stage := 0; ; {
		if omitted > 0 {
			out.Incomplete = append(append([]string{}, baseIncomplete...), fmt.Sprintf("输出大小受限，已压缩或省略 %d 项明细；保留全部异常、缺失对象和异常边，正常名单省略数见 normal_omitted，可缩小 service 范围补查。", omitted))
		}
		size, err := logJSONSize(out)
		if err != nil || size <= rcaAnomaliesLimit {
			return err
		}
		switch stage {
		case 0:
			visit(func(m *rcaMetricOutput) {
				m.DetectedAt, m.Baseline, m.Peak, m.Score = nil, nil, nil, nil
				if len(m.RecurringEarlier) > 0 {
					// Earlier starts can also belong to the fault window, so preserve recurrence without claiming baseline timing.
					m.Quality = []string{"此前也出现过同样的异常，不是这次才开始的"}
					if len(m.RecurringEarlier) > rcaRecurringEarlierLimit {
						m.RecurringEarlier = m.RecurringEarlier[:rcaRecurringEarlierLimit]
					}
				} else if m.Status != rca.StatusInsufficient {
					m.Quality = nil
				}
			})
			for i := range out.Changes {
				out.Changes[i].Detail = clip(out.Changes[i].Detail, rcaCompactRunes)
				out.Changes[i].What = clip(out.Changes[i].What, rcaCompactRunes)
			}
			if out.Budget != nil {
				for _, note := range out.Budget.Incomplete {
					baseIncomplete = append(baseIncomplete, clip(note, rcaBriefRunes))
				}
				out.Budget = nil
			}
			omitted++
			stage++
		case 1:
			for i := range out.Services {
				before := len(out.Services[i].Metrics)
				out.Services[i].Metrics = rcaMetricSummary(out.Services[i].Metrics, true)
				omitted += before - len(out.Services[i].Metrics)
			}
			for i := range out.Resources {
				before := len(out.Resources[i].Metrics)
				out.Resources[i].Metrics = rcaMetricSummary(out.Resources[i].Metrics, false)
				omitted += before - len(out.Resources[i].Metrics)
			}
			for i := range out.Edges {
				before := len(out.Edges[i].Metrics)
				out.Edges[i].Metrics = rcaMetricSummary(out.Edges[i].Metrics, false)
				omitted += before - len(out.Edges[i].Metrics)
			}
			stage++
		case 2:
			// Names and missing rows outlive optional numeric and time detail.
			visit(func(m *rcaMetricOutput) { m.OnsetEnd, m.RecoveredAt = nil, nil })
			for i := range out.Changes {
				out.Changes[i].Detail = ""
				out.Changes[i].What = ""
			}
			if len(out.Normal) > 0 {
				kept := []string{}
				for _, name := range out.Normal {
					if name == out.alert {
						kept = append(kept, name)
					}
				}
				out.NormalOmitted += len(out.Normal) - len(kept)
				omitted += len(out.Normal) - len(kept)
				out.Normal = kept
			}
			stage++
		case 3:
			visit(func(m *rcaMetricOutput) {
				m.OnsetStart, m.Direction = nil, ""
			})
			for i := range out.Changes {
				out.Changes[i].At = nil
			}
			stage++
		default:
			// Still too large with every row at its shortest: give up whole objects from the end of
			// each list (they are ordered most relevant first), edges before resources before
			// services, never the alerting service. A partial answer that says what it left out
			// serves the model better than none.
			switch {
			case len(out.Edges) > 0:
				out.Edges = out.Edges[:len(out.Edges)-1]
			case len(out.Resources) > 0:
				out.Resources = out.Resources[:len(out.Resources)-1]
			case len(out.Services) > 1 && out.Services[len(out.Services)-1].Service != out.alert:
				out.Services = out.Services[:len(out.Services)-1]
			case len(out.Services) > 1:
				out.Services = append(out.Services[:len(out.Services)-2], out.Services[len(out.Services)-1])
			default:
				return userError("只保留告警服务仍超过 4096 字节，请缩小时间范围后重试")
			}
			omitted++
		}
	}
}

type rcaErrorOutput struct {
	Service     string   `json:"service"`
	Operation   string   `json:"operation"`
	Peer        string   `json:"peer"`
	Message     string   `json:"message"`
	Share       any      `json:"share"`
	NormalShare any      `json:"normal_share"`
	NormalKnown bool     `json:"normal_known"`
	Traces      int      `json:"traces"`
	TraceIDs    []string `json:"trace_ids"`
}

type rcaSlowOutput struct {
	Service        string   `json:"service"`
	Operation      string   `json:"operation"`
	Peer           string   `json:"peer"`
	Gap            bool     `json:"gap,omitempty"`
	SlowMedianMS   any      `json:"slow_median_ms"`
	NormalMedianMS any      `json:"normal_median_ms"`
	NormalKnown    bool     `json:"normal_known"`
	Share          any      `json:"share"`
	TraceIDs       []string `json:"trace_ids"`
}

type rcaTracesOutput struct {
	Baseline     windowOut        `json:"baseline"`
	AlertAt      string           `json:"alert_at"`
	Sampling     map[string]any   `json:"sampling"`
	Locations    []rcaErrorOutput `json:"locations"`
	Slow         []rcaSlowOutput  `json:"slow"`
	SideBranches []rcaErrorOutput `json:"side_branches"`
	Incomplete   []string         `json:"incomplete"`
	Missing      []string         `json:"missing"`
	Note         string           `json:"note"`

	AmbiguousScope []telemetry.RCAScopeConflict `json:"ambiguous_scope,omitempty"`
}

func rcaExampleIDs(ids []string) []string {
	return append([]string{}, ids[:min(rcaTraceExamples, len(ids))]...)
}

func rcaErrorRows(rows []rca.ErrorStat) []rcaErrorOutput {
	out := make([]rcaErrorOutput, 0, len(rows))
	for _, row := range rows {
		var normalShare any
		if row.NormalKnown {
			normalShare = number(row.NormalShare)
		}
		out = append(out, rcaErrorOutput{row.Service, row.Operation, row.Peer, row.Message, number(row.Share), normalShare, row.NormalKnown, row.Traces, rcaExampleIDs(row.TraceIDs)})
	}
	return out
}

// Client/server wait gaps must remain visible in the brief, since waiting between services is not either service's own work.
func (t *toolset) runTraceErrorSummary(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	a, fault, q, err := t.rcaRequest(raw)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var resp telemetry.RCATracesResponse
	if err := t.get(ctx, user, "/api/v1/telemetry/rca/traces", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	s := resp.Sampling
	out := rcaTracesOutput{
		Baseline: windowOut{t.formatTime(resp.Baseline.Start), t.formatTime(resp.Baseline.End)},
		AlertAt:  t.formatTime(a.alertAt),
		Sampling: map[string]any{"rule": s.Rule, "slow_rule": s.SlowRule, "slow_threshold_ms": numberPtr(s.SlowThresholdMS),
			"slices": s.Slices, "searches": s.Searches, "fetched": s.Fetched, "bytes_read": s.BytesRead, "limits": s.Limits,
			"failed": resp.Failed, "slow": resp.Slow, "normal": resp.Normal},
		Slow:       []rcaSlowOutput{},
		Incomplete: append([]string{}, resp.Incomplete...), Missing: append([]string{}, resp.Missing...), Note: rcaNote,
	}
	if conflicts := rcaAmbiguity(a.Service, nil, resp.Ambiguous); len(conflicts) > 0 {
		out.AmbiguousScope = conflicts
		out.Locations, out.SideBranches = []rcaErrorOutput{}, []rcaErrorOutput{}
		out.Note = rcaScopeNote(conflicts) + " " + rcaNote
		res, err := result(out, rcaAmbiguousSummary)
		res.Observation = agent.ObservationAmbiguousScope
		return fault.withSpan(res, err)
	}
	out.Locations, out.SideBranches = rcaErrorRows(resp.Errors), rcaErrorRows(resp.Sides)
	var targets []agent.Target
	for _, row := range out.Locations {
		targets = appendTarget(targets, rcaServiceLabels(row.Service, a.Service, resp.Scoped))
	}
	for _, row := range resp.Slows {
		targets = appendTarget(targets, rcaServiceLabels(row.Service, a.Service, resp.Scoped))
		var normal any
		if row.NormalKnown {
			normal = number(float64(row.NormalMedian) / float64(time.Millisecond))
		}
		out.Slow = append(out.Slow, rcaSlowOutput{row.Service, row.Operation, row.Peer, row.Gap, number(float64(row.SlowMedian) / float64(time.Millisecond)), normal, row.NormalKnown, number(row.Share), rcaExampleIDs(row.TraceIDs)})
	}
	verdict := t.traceSummaryVerdict(a, fault, resp)
	if err := out.fit(); err != nil {
		return agent.ToolResult{}, err
	}
	summary := fmt.Sprintf("抽样 %d 条出错、%d 条慢调用链，%d 条故障前基线对照", resp.Failed, resp.Slow, resp.Normal)
	if resp.Failed+resp.Slow+resp.Normal == 0 {
		summary = summaryNoTraces // no trace at all: not an observation a report may lean on (NoData)
	}
	finish := fault.withTargets(targets)
	if verdict != "" {
		return finish(concluded(out, summary, verdict))
	}
	return finish(result(out, summary))
}

// rcaSubject names what an RCA tool looked at, for a conclusion.
func rcaSubject(service string) string {
	if service == "" {
		return "全部服务"
	}
	return "服务 " + service + " 及其上下游"
}

// traceSummaryVerdict is the conclusion of a trace summary that sampled no failed and no slow trace
// in the fault window (or none at all); "" when it found something. What it could not sample goes
// with it as blind spots.
func (t *toolset) traceSummaryVerdict(a rcaArgs, fault window, resp telemetry.RCATracesResponse) string {
	if t.verdicts.Off || resp.Failed > t.verdicts.TraceErrors || resp.Slow > 0 || len(resp.Errors) > 0 || len(resp.Slows) > 0 {
		return ""
	}
	blind := append(slices.Clone(resp.Incomplete), resp.Missing...)
	source := fmt.Sprintf("Tempo，分片抽样 %d 片、取回 %d 条", resp.Sampling.Slices, resp.Sampling.Fetched)
	if resp.Failed+resp.Slow+resp.Normal == 0 {
		return noDataConclusion("trace_error_summary", rcaSubject(a.Service), t.span(fault), source,
			"没有抽样到任何调用链", "可能是这段时间没有请求，或服务没有上报调用链。", blind...)
	}
	slow := "慢调用按平台规则判定"
	if s := resp.Sampling.SlowThresholdMS; s != nil {
		slow = fmt.Sprintf("慢调用阈值 %v ms", number(*s))
	}
	found := fmt.Sprintf("抽样到的 %d 条调用链里没有出错的、也没有慢调用（%s）", resp.Failed+resp.Slow+resp.Normal, slow)
	if resp.Failed > 0 {
		found = fmt.Sprintf("抽样到的 %d 条调用链里出错的只有 %d 条，未超过阈值 %d 条，没有慢调用（%s）", resp.Failed+resp.Slow+resp.Normal, resp.Failed, t.verdicts.TraceErrors, slow)
	}
	return normalConclusion("trace_error_summary", rcaSubject(a.Service), t.span(fault), source, found, blind...)
}

func (out *rcaTracesOutput) fit() error {
	const notice = "输出大小受限，已按旁支、过长操作与错误文字、靠后汇总和诊断明细的顺序缩减；可缩小 service 或时间范围补查。"
	shrunk := false
	for stage := 0; ; {
		size, err := logJSONSize(out)
		if err != nil || size <= rcaTracesLimit {
			return err
		}
		if !shrunk {
			out.Incomplete = append(out.Incomplete, notice)
			shrunk = true
		}
		switch stage {
		case 0:
			if len(out.SideBranches) > 0 {
				out.SideBranches = out.SideBranches[:len(out.SideBranches)-1]
			} else {
				stage++
			}
		case 1:
			for i := range out.Locations {
				out.Locations[i].Message = clip(out.Locations[i].Message, rcaBriefRunes)
				out.Locations[i].Operation = clip(out.Locations[i].Operation, rcaBriefRunes)
			}
			for i := range out.Slow {
				out.Slow[i].Operation = clip(out.Slow[i].Operation, rcaBriefRunes)
			}
			stage++
		case 2:
			if len(out.Slow) > 1 {
				out.Slow = out.Slow[:len(out.Slow)-1]
			} else if len(out.Locations) > 1 {
				out.Locations = out.Locations[:len(out.Locations)-1]
			} else {
				stage++
			}
		case 3:
			if len(out.Incomplete) > 1 {
				out.Incomplete = append(out.Incomplete[:len(out.Incomplete)-2], notice)
			} else if len(out.Missing) > 1 {
				out.Missing = out.Missing[:len(out.Missing)-1]
			} else {
				stage++
			}
		case 4:
			for i := range out.Missing {
				out.Missing[i] = clip(out.Missing[i], rcaBriefRunes)
			}
			stage++
		case 5:
			if len(out.Slow) > 0 {
				out.Slow = out.Slow[:0]
			} else if len(out.Locations) > 0 {
				out.Locations = out.Locations[:0]
			} else {
				stage++
			}
		default:
			return userError("调用链汇总超过 6144 字节，请缩小范围后重试")
		}
	}
}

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
	Object string `json:"object"`
	Kind   string `json:"kind"`
	Rule   string `json:"rule"`
	Reason string `json:"reason"`
}

type rcaElevatedOutput struct {
	Object   string  `json:"object"`
	Kind     string  `json:"kind"`
	Metric   string  `json:"metric"`
	Baseline float64 `json:"baseline"`
}

type rcaCandidatesOutput struct {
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
	rcaMergeTraceScope(&metrics, traces, a.Service)
	if conflicts := rcaAmbiguity(a.Service, rcaServiceNames(metrics.Services), metrics.Ambiguous, traces.Ambiguous); len(conflicts) > 0 {
		out := rcaCandidatesOutput{
			Verdict:        rca.VerdictAmbiguousScope,
			AlertService:   a.Service,
			AlertAt:        t.formatTime(a.alertAt),
			Window:         windowOut{t.formatTime(fault.start), t.formatTime(fault.end)},
			Candidates:     []rcaCandidateOutput{},
			Affected:       []string{},
			Excluded:       []rcaExcludedOutput{},
			BlindSpots:     []string{},
			AmbiguousScope: conflicts,
			Note:           rcaScopeNote(conflicts),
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
	scope := logScope{How: "affected_services", Services: []string{}}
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
	var logLabel, logScopeNote, logEnv string
	if a.Environment != "" {
		logLabel, logScopeNote = t.logEnvironment(ctx, user, fault, a.Environment)
		if logLabel != "" {
			logEnv = a.Environment
		}
	}
	if metricErr != nil {
		if a.Service != "" {
			fallback, blind := t.overviewScope(ctx, user, scopeArgs{Service: a.Service}, logEnv)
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
	if logLabel == "" && a.Environment != "" && len(metrics.Resolved) > 0 {
		logErr = fmt.Errorf("%s；同名服务的日志会混在一起，未计入", logScopeNote)
		logNotePrefix = "日志："
	}
	if logErr == nil {
		scope.serviceLabel = t.logServiceLabel(ctx, user)
		scope.Selector = logSelector(scope.Services, scope.serviceLabel, "", "")
		if logLabel != "" {
			scope.setEnvironment(logLabel, logEnv)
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
		if o.Kind == rca.KindService && (traceErr != nil || traces.Normal == 0 || o.Errors == nil && o.Slows == nil) {
			o.Missing = append(o.Missing, "traces")
		}
		if o.Kind == rca.KindService && (logErr != nil || o.Templates == nil) {
			o.Missing = append(o.Missing, "logs")
		}
	}
	answer := rca.Rank(in)
	out := t.rcaCandidates(answer, in, fault, sampleRefs)
	if err := out.fit(); err != nil {
		return agent.ToolResult{}, err
	}
	if out.Verdict == rca.VerdictInsufficientEvidence {
		return fault.withSpan(result(out, fmt.Sprintf("证据不足，%d 项盲区", len(out.BlindSpots))))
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
	return fault.withSpan(result(out, summary))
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
		if supportLayer != "" {
			if len(supports) == 0 {
				supports = append(supports, rca.Evidence{Signal: "change", Text: supportLayer})
			} else {
				supports[0].Text = supportLayer + supports[0].Text
			}
		}
		for _, e := range supports {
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
		if againstLayer != "" {
			if len(against) == 0 {
				against = append(against, rca.Evidence{Signal: "change", Text: againstLayer})
			} else {
				against[0].Text = againstLayer + against[0].Text
			}
		}
		for _, e := range against {
			row.Against = append(row.Against, e.Text)
		}
		out.Candidates = append(out.Candidates, row)
	}
	for _, e := range answer.Excluded {
		out.Excluded = append(out.Excluded, rcaExcludedOutput{e.Object, e.Kind, e.Rule, e.Reason})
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

// Layer metadata prefixes real evidence without consuming a protected evidence slot.
func rcaEvidenceWithoutLayer(rows []rca.Evidence) ([]rca.Evidence, string) {
	kept := make([]rca.Evidence, 0, len(rows))
	layer := ""
	for _, row := range rows {
		if row.Signal == "change" && strings.HasPrefix(row.Text, "状态变化优先：") {
			layer = "状态变化优先：变化不晚于依赖它的对象的症状；"
		} else if row.Signal == "change" && strings.HasPrefix(row.Text, "未见状态变化：") {
			layer = "未见状态变化：排在有状态变化的候选之后；"
		} else {
			kept = append(kept, row)
		}
	}
	return kept, layer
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
			value := clip(text, limit)
			changed = changed || value != text
			return value
		}
		for i := range out.Candidates {
			c := &out.Candidates[i]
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
