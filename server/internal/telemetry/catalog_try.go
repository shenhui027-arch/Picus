package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/common/model"
)

// 「试一下」：知识目录编辑页在保存前，用候选目录（root 下已写好界面层）对当前数据源跑一次。
// 只读：不改探测缓存、不写任何状态；每次有超时。数据源的失败放进结果的 Error，不当作请求失败，
// 这样界面能在原处说明原因（catalogedit 只认识自己的错误类型，别的错误会变成 500）。

// tryModule is the module the catalog's "试一下" of 指标口径 and 服务作用域 query through.
var tryModule atomic.Pointer[Module]

// EnableCatalogTry lets the catalog editor's "试一下" query this module's data sources.
func (m *Module) EnableCatalogTry() { tryModule.Store(m) }

const (
	catalogTryTimeout     = 10 * time.Second
	catalogTrySeriesLimit = 10
	scopeTryWindow        = "1h"
)

// tryProblem is why a try could not finish: a data source problem (code from classify) or a bad input.
type tryProblem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type dialectTryInput struct {
	Dialect    string `json:"dialect"`
	Capability string `json:"capability"` // empty: only probe the dialect
}

// dialectTryResult is the candidate dialect probed against the current source.
type dialectTryResult struct {
	Source   string            `json:"source"`
	Dialect  string            `json:"dialect"`
	Object   string            `json:"object"`
	Status   string            `json:"status"`   // the object's status under the candidate: available, absent or failed
	Detected bool              `json:"detected"` // at least one of the dialect's own series is present
	Labels   map[string]string `json:"labels"`   // role -> label resolved for this dialect; never nil
	Series   []SeriesCaps      `json:"series"`   // the dialect's own series, actual names; never nil
	Query    *dialectTryQuery  `json:"query,omitempty"`
	Error    *tryProblem       `json:"error,omitempty"`
}

type dialectTryQuery struct {
	Capability   string           `json:"capability"`
	Template     string           `json:"template"`     // the capability's query as the candidate has it
	Rendered     string           `json:"rendered"`     // roles, vars, $by and $window filled, prefixes applied; $sel and the intervals left
	Executed     string           `json:"executed"`     // what ran: $sel and the intervals filled too
	Placeholders []tryPlaceholder `json:"placeholders"` // each distinct token of the template, in order of first appearance
	Series       []tryValue       `json:"series"`       // at most catalogTrySeriesLimit, largest value first, null last; never nil
	Total        int              `json:"total"`
	Warnings     []string         `json:"warnings"` // never nil
	Error        *tryProblem      `json:"error,omitempty"`
}

type tryPlaceholder struct {
	Token string `json:"token"`
	Value string `json:"value"`
}

type tryValue struct {
	Labels map[string]string `json:"labels"`
	Value  any               `json:"value"` // nullable(float64)
}

// tryDialect is the Try of the metric-dialects domain.
func tryDialect(root string, input json.RawMessage) (any, error) {
	out := dialectTryResult{Labels: map[string]string{}, Series: []SeriesCaps{}}
	m := tryModule.Load()
	if m == nil {
		out.Error = &tryProblem{Code: "telemetry.prometheus_not_configured", Message: "Prometheus 未配置"}
		return out, nil
	}
	var in dialectTryInput
	if err := json.Unmarshal(input, &in); err != nil {
		out.Error = &tryProblem{Code: "telemetry.try_invalid_input", Message: "输入不完整"}
		return out, nil
	}
	out.Dialect = in.Dialect
	directory, _, err := resolveDialects(root)
	if err != nil {
		out.Error = &tryProblem{Code: "telemetry.try_invalid_catalog", Message: err.Error()}
		return out, nil
	}
	owner := directory.byName[in.Dialect]
	if owner == nil {
		out.Error = &tryProblem{Code: "telemetry.try_unknown_dialect", Message: "未知口径：" + in.Dialect}
		return out, nil
	}
	out.Object = owner.Object

	ctx, cancel := context.WithTimeout(context.Background(), catalogTryTimeout)
	defer cancel()
	prom, base, err := m.promAPI()
	out.Source = base.Label
	now := m.now()
	var present map[string]bool
	if err == nil {
		present, err = m.presentMetrics(ctx, prom, directory, now)
	}
	var observed map[string]*seriesObservation
	var inventoryErrors []error
	if err == nil {
		observed, _, _, inventoryErrors = m.probeDialectSeries(ctx, base, prom, now, directory, present, false)
	}
	obj, _ := directory.deriveObjectCaps(owner.Object, observed, err != nil, inventoryErrors)
	out.Status = obj.Status
	for _, series := range obj.Series {
		if series.Schema == owner.Dialect {
			out.Series = append(out.Series, series)
			out.Detected = out.Detected || series.Present
		}
	}
	if labels := obj.LabelsBySchema[owner.Dialect]; labels != nil {
		out.Labels = labels
	} else if slices.Contains(strings.Split(obj.Schema, "+"), owner.Dialect) {
		out.Labels = obj.Labels
	}
	if err != nil {
		_, code, message, _ := m.classify(prometheusSource, err)
		out.Error = &tryProblem{Code: code, Message: message}
		return out, nil
	}
	if in.Capability == "" {
		return out, nil
	}

	query := &dialectTryQuery{
		Capability:   in.Capability,
		Placeholders: []tryPlaceholder{},
		Series:       []tryValue{},
		Warnings:     []string{},
	}
	out.Query = query
	index := slices.IndexFunc(owner.Capabilities, func(c Capability) bool { return c.ID == in.Capability })
	if index < 0 {
		query.Error = &tryProblem{Code: "telemetry.try_unknown_capability", Message: "未知能力：" + in.Capability}
		return out, nil
	}
	c := owner.Capabilities[index]
	query.Template = c.Query
	probed := make(map[string]SeriesCaps, len(obj.Series))
	for _, series := range obj.Series {
		probed[series.Name] = series
	}
	const window = "5m"
	rendered, _, err := directory.renderCapability(owner, c, out.Labels, probed, window)
	if err != nil {
		query.Error = &tryProblem{Code: "telemetry.try_render_failed", Message: err.Error()}
		return out, nil
	}
	const selector = `__name__!=""`
	query.Rendered = rendered
	query.Executed = expandIntervals(strings.ReplaceAll(rendered, "$sel", selector), 15)

	mode := panelQuery
	if c.Use == "rca" {
		mode = rcaQuery
	}
	tokens := dialectToken.FindAllString(c.Query, -1)
	var by string
	if slices.Contains(tokens, "$by") {
		groupQuery := c
		groupQuery.Query = "$by"
		// A bare list of grouping labels is not PromQL and needs no metric prefix rewrite.
		groupDirectory := *directory
		groupDirectory.prefixes = nil
		if grouping, _, err := groupDirectory.renderCapability(owner, groupQuery, out.Labels, probed, window); err == nil {
			by = grouping
		} else {
			labels, _ := groupLabels(owner, c, out.Labels)
			by = strings.Join(labels, ", ")
		}
	}
	seen := make(map[string]bool)
	for _, token := range tokens {
		if seen[token] {
			continue
		}
		seen[token] = true
		var value string
		switch token {
		case "$sel":
			value = selector
		case "$__rate_interval", "$__interval":
			value = expandIntervals(token, 15)
		default:
			value, _ = renderDialectQuery(owner, token, mode, out.Labels, by, window)
		}
		query.Placeholders = append(query.Placeholders, tryPlaceholder{Token: token, Value: value})
	}

	vector, warnings, err := m.instantVector(ctx, prom, query.Executed, m.now())
	query.Warnings = nonNil(warnings)
	if err != nil {
		_, code, message, _ := m.classify(prometheusSource, err)
		query.Error = &tryProblem{Code: code, Message: message}
		return out, nil
	}
	query.Total = len(vector)
	slices.SortStableFunc(vector, func(a, b *model.Sample) int {
		av, aOK := nullable(float64(a.Value)).(float64)
		bv, bOK := nullable(float64(b.Value)).(float64)
		if aOK != bOK {
			if aOK {
				return -1
			}
			return 1
		}
		return cmp.Compare(bv, av)
	})
	for _, sample := range vector[:min(len(vector), catalogTrySeriesLimit)] {
		query.Series = append(query.Series, tryValue{Labels: labelMap(sample.Metric), Value: nullable(float64(sample.Value))})
	}
	return out, nil
}

type scopeTryInput struct {
	Service string `json:"service"`
}

// scopeTryResult lists the scopes one service name stands for in the span metrics, under the candidate scope.
type scopeTryResult struct {
	Source     string          `json:"source"`
	Service    string          `json:"service"`
	Window     string          `json:"window"`
	Found      bool            `json:"found"`       // the service has span metrics in the window
	Scopes     []scopeTryCombo `json:"scopes"`      // distinct, sorted by namespace then environment; never nil
	Ambiguous  bool            `json:"ambiguous"`   // the same rule as rcaScopeConflicts
	LabelNames []string        `json:"label_names"` // every label name on the service's span metrics, sorted; never nil
	Error      *tryProblem     `json:"error,omitempty"`
}

type scopeTryCombo struct {
	Namespace        string `json:"namespace"`
	NamespaceLabel   string `json:"namespace_label"` // the label that gave Namespace; "" when none had a value
	Environment      string `json:"environment"`
	EnvironmentLabel string `json:"environment_label"`
}

// tryServiceScope is the Try of the service-scope domain.
func tryServiceScope(root string, input json.RawMessage) (any, error) {
	out := scopeTryResult{Window: scopeTryWindow, Scopes: []scopeTryCombo{}, LabelNames: []string{}}
	m := tryModule.Load()
	if m == nil {
		out.Error = &tryProblem{Code: "telemetry.prometheus_not_configured", Message: "Prometheus 未配置"}
		return out, nil
	}
	var in scopeTryInput
	if err := json.Unmarshal(input, &in); err != nil {
		out.Error = &tryProblem{Code: "telemetry.try_invalid_input", Message: "输入不完整"}
		return out, nil
	}
	out.Service = strings.TrimSpace(in.Service)
	if out.Service == "" {
		out.Error = &tryProblem{Code: "telemetry.try_service_required", Message: "请输入服务名"}
		return out, nil
	}
	scope, err := resolveServiceScope(root)
	if err != nil {
		out.Error = &tryProblem{Code: "telemetry.try_invalid_catalog", Message: err.Error()}
		return out, nil
	}
	scopeLabels := []string{"service"}
	for _, label := range slices.Concat(scope.Namespace.Labels, scope.Environment.Labels) {
		if !slices.Contains(scopeLabels, label) {
			scopeLabels = append(scopeLabels, label)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), catalogTryTimeout)
	defer cancel()
	prom, base, err := m.promAPI()
	out.Source = base.Label
	if err != nil {
		_, code, message, _ := m.classify(prometheusSource, err)
		out.Error = &tryProblem{Code: code, Message: message}
		return out, nil
	}
	trace := m.traceMetricProbe(ctx, prom, base)
	spanMetric := trace.span.requests
	scopeLabels[0] = trace.service
	serviceMatcher := trace.service + "=" + strconv.Quote(out.Service)
	query := fmt.Sprintf(`group by (%s) (last_over_time(%s{%s,%s}[%s]))`,
		strings.Join(scopeLabels, ", "), spanMetric, serviceMatcher, traceInboundKinds, scopeTryWindow)
	now := m.now()
	vector, _, err := m.instantVector(ctx, prom, query, now)
	if err != nil {
		_, code, message, _ := m.classify(prometheusSource, err)
		out.Error = &tryProblem{Code: code, Message: message}
		return out, nil
	}
	out.Found = len(vector) > 0

	seen := make(map[scopeTryCombo]bool)
	var observed []RCAScope
	for _, sample := range vector {
		first := func(labels []string) (value, label string) {
			for _, label := range labels {
				if value := sample.Metric[model.LabelName(label)]; value != "" {
					return string(value), label
				}
			}
			return "", ""
		}
		var combo scopeTryCombo
		combo.Namespace, combo.NamespaceLabel = first(scope.Namespace.Labels)
		combo.Environment, combo.EnvironmentLabel = first(scope.Environment.Labels)
		if seen[combo] {
			continue
		}
		seen[combo] = true
		out.Scopes = append(out.Scopes, combo)
		values := RCAScope{Namespace: combo.Namespace, Environment: combo.Environment}
		if values != (RCAScope{}) {
			observed = append(observed, values)
		}
	}
	slices.SortStableFunc(out.Scopes, func(a, b scopeTryCombo) int {
		return (RCAScope{Namespace: a.Namespace, Environment: a.Environment}).Compare(RCAScope{Namespace: b.Namespace, Environment: b.Environment})
	})
	out.Ambiguous = len(rcaScopeConflicts(map[string][]RCAScope{out.Service: observed})) > 0
	if names, _, err := prom.LabelNames(ctx, []string{spanMetric + "{" + serviceMatcher + "}"}, now.Add(-time.Hour), now); err == nil {
		slices.Sort(names)
		out.LabelNames = append(out.LabelNames, names...)
	}
	return out, nil
}
