package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/rca"
	"picus/internal/telemetry"
	"picus/internal/textutil"
)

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
	rcaEvidenceScope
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
	measured        bool

	AmbiguousScope []telemetry.RCAScopeConflict `json:"ambiguous_scope,omitempty"`
}

// Keep the requested scope separate from what the source could establish.
// Old responses without a scope may supply clues, but cannot clear an alert.
type rcaEvidenceScope struct {
	RequestedScope  *telemetry.RCAScope `json:"requested_scope,omitempty"`
	Scoped          *telemetry.RCAScope `json:"scoped,omitempty"`
	ScopeUnverified bool                `json:"scope_unverified,omitempty"`
}

func (a rcaArgs) scopeOutput(scoped *telemetry.RCAScope, unverified bool) rcaEvidenceScope {
	want := telemetry.RCAScope{Environment: a.Environment}
	if a.Service != "" {
		want.Namespace = a.Namespace
	}
	if want == (telemetry.RCAScope{}) {
		return rcaEvidenceScope{}
	}
	return rcaEvidenceScope{RequestedScope: &want, Scoped: scoped, ScopeUnverified: unverified || scoped == nil || *scoped != want}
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
		} else if traced[name] && rca.HasFaultEvidence(traces.FaultKnown, traces.Failed, traces.Slow) {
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

// Only assign confirmed dimensions to the evidence targets.
func (s rcaEvidenceScope) serviceLabels(name, alert string) map[string]string {
	var scope incidents.Scope
	if s.Scoped != nil && !s.ScopeUnverified {
		scope.Environment = s.Scoped.Environment
		if name == alert {
			scope.ServiceNamespace = s.Scoped.Namespace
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
		rcaEvidenceScope: a.scopeOutput(resp.Scoped, resp.ScopeUnverified || traces.ScopeUnverified && len(traces.Services) > 0),
		Window:           windowOut{t.formatTime(resp.Window.Start), t.formatTime(resp.Window.End)},
		AlertAt:          t.formatTime(a.alertAt),
		Baseline:         windowOut{t.formatTime(resp.Baseline.Start), t.formatTime(resp.Baseline.End)},
		StepSeconds:      resp.Budget.StepSeconds, Budget: &rcaBudgetOutput{resp.Budget, windowOut{t.formatTime(resp.Budget.Baseline.Start), t.formatTime(resp.Budget.Baseline.End)}},
		Services: []rcaServiceOutput{}, Edges: []rcaEdgeOutput{}, Resources: []rcaResourceOutput{},
		Changes: []rcaObjectChange{}, Missing: append([]string{}, resp.Missing...), Incomplete: []string{}, Note: rcaNote,
		alert: a.Service,
	}
	if out.ScopeUnverified {
		out.Incomplete = append(out.Incomplete, "作用域未确认，缺少标签的样本仅供参考")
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
	// One missing series makes the object incomplete, even when another
	// series was judged. Keep those measurements distinct from no data.
	hasData := func(obj telemetry.RCAObject) bool {
		return len(obj.Changes) > 0 || slices.ContainsFunc(obj.Metrics, func(metric telemetry.RCAMetric) bool {
			return metric.Onset.Status == rca.StatusNormal || metric.Onset.Status == rca.StatusAnomalous
		})
	}
	var targets []agent.Target
	alertRecurring := false
	for _, obj := range resp.Services {
		measured := hasData(obj)
		out.measured = out.measured || measured
		if obj.Kind == rca.KindService && measured {
			targets = appendTarget(targets, out.serviceLabels(obj.Name, a.Service))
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
		measured := hasData(obj)
		out.measured = out.measured || measured
		if obj.Kind == rca.KindHost && measured {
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
	verdict, observation := t.anomaliesVerdict(a, fault, out)
	if err := out.fit(); err != nil {
		return agent.ToolResult{}, err
	}
	summary := fmt.Sprintf("%d 个服务的指标起点与状态变化", len(resp.Services))
	if observation == agent.ObservationNoData {
		summary = summaryNoData
	}
	res, err := result(out, summary)
	res.Conclusion, res.Observation = verdict, observation
	return fault.withTargets(targets)(res, err)
}

// anomaliesVerdict is the conclusion of a comparison that found no object, edge or resource with an
// anomaly or a change of state; "" when it found one. Objects whose data was missing or too short to
// judge are no evidence either way: they are named as blind spots, and when nothing at all could be
// judged the conclusion says there is no data.
func (t *toolset) anomaliesVerdict(a rcaArgs, fault window, out rcaAnomaliesOutput) (string, string) {
	if len(out.Edges) > 0 || len(out.Changes) > 0 {
		return "", ""
	}
	var unjudged []string
	for _, row := range out.Services {
		if row.Status == rca.StatusAnomalous {
			return "", ""
		}
		unjudged = append(unjudged, row.Service+"（"+rcaStatusText(row.Status)+"）")
	}
	for _, row := range out.Resources {
		if row.Status == rca.StatusAnomalous {
			return "", ""
		}
		unjudged = append(unjudged, row.Object+"（"+rcaStatusText(row.Status)+"）")
	}
	var blind []string
	if len(unjudged) > 0 {
		blind = append(blind, "无法判断的对象："+strings.Join(unjudged, "、"))
	}
	blind = append(blind, out.Missing...)
	blind = append(blind, out.Incomplete...)
	if out.Budget != nil {
		blind = append(blind, out.Budget.Incomplete...)
	}
	// Coverage is recorded even when conclusions are disabled or the brief is trimmed.
	observation := ""
	if len(out.Normal) == 0 {
		if out.measured {
			return "", agent.ObservationPartialScan
		}
		observation = agent.ObservationNoData
	} else if out.ScopeUnverified || len(out.Incomplete) > 0 || out.Budget != nil && len(out.Budget.Incomplete) > 0 {
		observation = agent.ObservationPartialScan
	}
	if t.verdicts.Off || out.ScopeUnverified {
		return "", observation
	}
	source := fmt.Sprintf("指标，对照基线 %s 至 %s", out.Baseline.Start, out.Baseline.End)
	if len(out.Normal) == 0 {
		return noDataConclusion("service_anomalies", rcaSubject(a.Service), t.span(fault), source,
			"没有一个对象的指标可以判断", "可能是指标没有采集、基线不足，或服务没有上报调用链。", blind...), observation
	}
	found := fmt.Sprintf("%d 个对象（%s）的请求量、错误率、P99 与资源指标都没有异常起点或状态变化", len(out.Normal), strings.Join(out.Normal[:min(len(out.Normal), 12)], "、"))
	if len(out.Normal) > 12 {
		found = fmt.Sprintf("%d 个对象（%s 等）的请求量、错误率、P99 与资源指标都没有异常起点或状态变化", len(out.Normal), strings.Join(out.Normal[:12], "、"))
	}
	return noChangeConclusion("service_anomalies", rcaSubject(a.Service), t.span(fault), source, found, blind...), observation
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
			out.Incomplete = append(append([]string{}, baseIncomplete...), fmt.Sprintf("输出大小受限，已压缩或省略 %d 项明细。正常名单省略数见 normal_omitted，可缩小 service 范围补查。", omitted))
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
				// Without its start a historical anomaly can look like part of the incident.
				if m.Status != rca.StatusAnomalous {
					m.OnsetStart = nil
				}
				m.Direction = ""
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
