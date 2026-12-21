package telemetry

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/prometheus/common/model"

	"picus/internal/rca"
)

func rcaMetricFocus(alert string, graph []RCAEdge, downstream map[string]bool) ([]string, int) {
	if alert == "" {
		return nil, 0
	}
	all, related := map[string]bool{}, maps.Clone(downstream)
	for _, edge := range graph {
		all[edge.Client], all[edge.Server] = true, true
		if edge.Server == alert {
			related[edge.Client] = true
		}
	}
	if len(all) <= rcaFocusAbove || len(related) > rcaFocusMax {
		return nil, 0
	}
	for name := range related {
		delete(all, name)
	}
	return rcaNames(related), len(all)
}

func rcaMetricObject(metric model.Metric) string {
	client, server := string(metric["client"]), string(metric["server"])
	if client != "" && server != "" {
		return rca.EdgeName(client, server)
	}
	return cmp.Or(server, string(metric["service"]), string(metric["service_name"]), string(metric["host_name"]))
}

func rcaTrimMetrics(budget *RCABudget, queries []rcaMetricQuery, alert string, downstream map[string]bool) {
	priority := func(stream *model.SampleStream) int {
		level := 2
		for _, label := range []model.LabelName{"service", "client", "server", "service_name"} {
			name := string(stream.Metric[label])
			if alert != "" && name == alert {
				return 0
			}
			if alert != "" && downstream[name] {
				level = 1
			}
		}
		return level
	}
	for i := range queries {
		q := &queries[i]
		sort.SliceStable(q.matrix, func(a, b int) bool {
			left, right := q.matrix[a], q.matrix[b]
			return left.Metric.String() < right.Metric.String()
		})
	}
	// Protect the alert and its downstream closure across the shared budget before keeping unrelated series.
	selected := make([]model.Matrix, len(queries))
	remaining := rcaMaxMetricSeries
	for level := 0; level < 3; level++ {
		for i := range queries {
			for _, stream := range queries[i].matrix {
				if priority(stream) != level {
					continue
				}
				if remaining == 0 {
					q := &queries[i]
					if q.trimmed == nil {
						q.trimmed = make(map[string]int)
					}
					q.trimmed[rcaMetricObject(stream.Metric)]++
					continue
				}
				selected[i] = append(selected[i], stream)
				remaining--
			}
		}
	}
	for i := range queries {
		q := &queries[i]
		if len(q.matrix) > len(selected[i]) {
			budget.Incomplete = append(budget.Incomplete, fmt.Sprintf("%s：序列预算不足，略去 %d 条序列", q.id, len(q.matrix)-len(selected[i])))
		}
		q.matrix = selected[i]
		budget.Series += len(q.matrix)
		for _, series := range q.matrix {
			budget.Points += min(len(series.Values), rcaMaxSeriesPoints)
			if len(series.Values) > rcaMaxSeriesPoints {
				q.upstream = true
				budget.Incomplete = append(budget.Incomplete, q.id+"：上游返回超出点数预算的序列，仅保留查询网格内的点")
			}
		}
		var partialP99 bool
		q.matrix, partialP99 = rcaMergeMetricScopes(*q)
		if partialP99 {
			budget.Incomplete = append(budget.Incomplete, q.id+"：同名服务有多个兼容作用域，P99 只取其中一条")
		}
	}
}

type rcaMetricEndpoint struct {
	name   model.LabelName
	prefix string
}

func (q rcaMetricQuery) scopeEndpoints() []rcaMetricEndpoint {
	switch q.family {
	case "span":
		return []rcaMetricEndpoint{{model.LabelName(cmp.Or(q.spanServiceLabel, "service")), ""}}
	case "application":
		return []rcaMetricEndpoint{{"service_name", ""}}
	case "service_graph":
		if strings.HasPrefix(q.id, "incoming_") {
			return []rcaMetricEndpoint{{"server", "server_"}}
		}
		return []rcaMetricEndpoint{{"client", "client_"}, {"server", "server_"}}
	}
	return nil
}

func rcaMetricScope(metric model.Metric, scope *ServiceScope, prefix string) RCAScope {
	first := func(labels []string) string {
		for _, label := range labels {
			if value := metric[model.LabelName(prefix+label)]; value != "" {
				return string(value)
			}
		}
		return ""
	}
	return RCAScope{Namespace: first(scope.Namespace.Labels), Environment: first(scope.Environment.Labels)}
}

func rcaMetricScopes(q rcaMetricQuery, names map[string]bool) map[string][]RCAScope {
	scopes := map[string][]RCAScope{}
	for _, stream := range q.matrix {
		name := string(stream.Metric["service"])
		if name != "" && (names == nil || names[name]) {
			if scope := rcaMetricScope(stream.Metric, q.scope, ""); scope != (RCAScope{}) {
				scopes[name] = append(scopes[name], scope)
			}
		}
	}
	return scopes
}

type rcaScopeFilter struct {
	alert string
	want  RCAScope
	known map[string]RCAScope
}

// Observe dimension presence before dropping any scope rows.
func (f *rcaScopeFilter) observe(scopes map[string][]RCAScope) *RCAScope {
	f.known = make(map[string]RCAScope, len(scopes))
	var effective RCAScope
	for name, observed := range scopes {
		var known RCAScope
		for _, scope := range observed {
			known.Namespace = cmp.Or(known.Namespace, scope.Namespace)
			known.Environment = cmp.Or(known.Environment, scope.Environment)
			if f.alert == "" || name == f.alert {
				if scope.Namespace == f.want.Namespace {
					effective.Namespace = f.want.Namespace
				}
				if scope.Environment == f.want.Environment {
					effective.Environment = f.want.Environment
				}
			}
		}
		f.known[name] = known
	}
	if effective == (RCAScope{}) {
		return nil
	}
	return &effective
}

func (f rcaScopeFilter) matches(name string, scope RCAScope) bool {
	compatible := func(want, got, known string) bool {
		return want == "" || got == want || got == "" && known == ""
	}
	known := f.known[name]
	return compatible(f.want.Environment, scope.Environment, known.Environment) &&
		(f.alert == "" || name != f.alert || compatible(f.want.Namespace, scope.Namespace, known.Namespace))
}

func (f rcaScopeFilter) selectSeries(q rcaMetricQuery) model.Matrix {
	if f.want == (RCAScope{}) || q.scope == nil {
		return q.matrix
	}
	endpoints := q.scopeEndpoints()
	var selected model.Matrix
	for _, stream := range q.matrix {
		blocked := slices.ContainsFunc(endpoints, func(endpoint rcaMetricEndpoint) bool {
			name := string(stream.Metric[endpoint.name])
			return !f.matches(name, rcaMetricScope(stream.Metric, q.scope, endpoint.prefix))
		})
		if !blocked {
			selected = append(selected, stream)
		}
	}
	return selected
}

func rcaMergeMetricScopes(q rcaMetricQuery) (model.Matrix, bool) {
	if q.id == "scopes" || len(q.scopeLabels) == 0 || len(q.matrix) == 0 {
		return q.matrix, false
	}
	quantile := strings.HasSuffix(q.id, "p99")
	presence := q.id == "instances" || q.id == "hosts"
	partialP99 := false
	byMetric := make(map[string]*model.SampleStream, len(q.matrix))
	for _, stream := range q.matrix {
		metric := maps.Clone(stream.Metric)
		for _, label := range q.scopeLabels {
			delete(metric, model.LabelName(label))
		}
		key := metric.String()
		if previous, ok := byMetric[key]; ok {
			if quantile {
				partialP99 = true
				if rcaUsableSampleCount(stream.Values) > rcaUsableSampleCount(previous.Values) {
					previous.Values = stream.Values
				}
			} else {
				previous.Values = rcaMergeMetricSamples(previous.Values, stream.Values, presence)
			}
			continue
		}
		stripped := *stream
		stripped.Metric = metric
		byMetric[key] = &stripped
	}
	merged := make(model.Matrix, 0, len(byMetric))
	for _, key := range slices.Sorted(maps.Keys(byMetric)) {
		merged = append(merged, byMetric[key])
	}
	return merged, partialP99
}

func rcaUsableSampleCount(values []model.SamplePair) int {
	count := 0
	for _, p := range values {
		if rcaFinite(float64(p.Value)) {
			count++
		}
	}
	return count
}

func rcaMergeMetricSamples(left, right []model.SamplePair, presence bool) []model.SamplePair {
	points := make([]model.SamplePair, 0, max(len(left), len(right)))
	for len(left) > 0 && len(right) > 0 {
		a, b := left[0], right[0]
		switch {
		case a.Timestamp < b.Timestamp:
			points, left = append(points, a), left[1:]
		case b.Timestamp < a.Timestamp:
			points, right = append(points, b), right[1:]
		default:
			if math.IsNaN(float64(a.Value)) {
				a.Value = b.Value
			} else if !presence && !math.IsNaN(float64(b.Value)) {
				a.Value += b.Value
			}
			points, left, right = append(points, a), left[1:], right[1:]
		}
	}
	return append(append(points, left...), right...)
}

type rcaObjectSeries map[string]rca.Series

// rcaScrapeInterval keeps the slowest source lower median so a lone gap cannot inflate a two-difference cadence.
func rcaScrapeInterval(matrix model.Matrix) int {
	slowest := 0.0
	for _, stream := range matrix {
		seen := map[float64]bool{}
		timestamps := make([]float64, 0, len(stream.Values))
		for _, sample := range stream.Values {
			at := float64(sample.Value)
			if rcaFinite(at) && !seen[at] {
				seen[at] = true
				timestamps = append(timestamps, at)
			}
		}
		if len(timestamps) < rcaMinScrapeSamples {
			continue
		}
		sort.Float64s(timestamps)
		differences := make([]float64, len(timestamps)-1)
		for i := range differences {
			differences[i] = timestamps[i+1] - timestamps[i]
		}
		sort.Float64s(differences)
		median := differences[(len(differences)-1)/2]
		slowest = max(slowest, median)
	}
	return int(math.Ceil(slowest))
}

func rcaGrid(stream *model.SampleStream, span timeRange, step int) rca.Series {
	count := min(rcaMaxSeriesPoints, span.seconds()/step+1)
	s := rca.Series{Start: span.start, Step: time.Duration(step) * time.Second, Values: make([]float64, count)}
	for i := range s.Values {
		s.Values[i] = math.NaN()
	}
	if stream != nil {
		for _, p := range stream.Values {
			i := int(time.UnixMilli(int64(p.Timestamp)).Sub(span.start).Round(s.Step) / s.Step)
			if i >= 0 && i < len(s.Values) {
				s.Values[i] = float64(p.Value)
			}
		}
	}
	return s
}

func rcaFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func rcaHasFault(s rca.Series, fault timeRange) bool {
	for i, v := range s.Values {
		if rcaFinite(v) && !s.At(i).Before(fault.start) && s.At(i).Before(fault.end) {
			return true
		}
	}
	return false
}

// rcaLatencyOnset requires minimum tail sampling in each rate window; it cannot correct coarse histogram interpolation.
// A histogram rate window repeats the same slow-request burst, so intermittent evidence must discount its smoothing tail.
func rcaLatencyOnset(s, requests rca.Series, rateWindowSeconds int, fault timeRange, options rca.OnsetOptions) rca.Onset {
	s.Values = append([]float64(nil), s.Values...)
	s.RateWindow = time.Duration(rateWindowSeconds) * time.Second
	lowVolume, lowFault := false, false
	for i := range s.Values {
		if i >= len(requests.Values) || !rcaFinite(requests.Values[i]) || requests.Values[i] < 0 {
			s.Values[i] = math.NaN()
			continue
		}
		if requests.Values[i]*float64(rateWindowSeconds) < rcaP99MinRequests {
			s.Values[i] = math.NaN()
			lowVolume = true
			at := s.At(i)
			lowFault = lowFault || !at.Before(fault.start) && at.Before(fault.end)
		}
	}
	options.Smoothing = time.Duration(rateWindowSeconds) * time.Second
	onset := rca.DetectOnset(rca.MetricLatency, s, options)
	if onset.Status == rca.StatusMissing || onset.Status == rca.StatusInsufficient {
		onset.Baseline, onset.Peak = math.NaN(), math.NaN()
	}
	onset.Quality.LowVolume = lowVolume
	for i := range onset.Episodes {
		onset.Episodes[i].Quality.LowVolume = lowVolume
	}
	if !rcaHasFault(s, fault) {
		onset = rca.Onset{Status: rca.StatusMissing, Why: "故障窗内没有可用的延迟数据",
			Baseline: math.NaN(), Peak: math.NaN(), Quality: onset.Quality}
		if lowFault {
			onset.Status = rca.StatusInsufficient
		}
	}
	if lowVolume && onset.Status == rca.StatusInsufficient {
		onset.Why = fmt.Sprintf("请求量不足：每个 rate 窗口至少需要 %d 次请求，低于下限的 P99 点已按缺点处理", rcaP99MinRequests)
	}
	return onset
}

// rcaLatencyQuery reproduces the sampling gate because sparse windows cannot resolve P99's one-percent tail.
func rcaLatencyQuery(latency, requests, labels string, rateWindowSeconds int) string {
	return fmt.Sprintf(`(%s) and on (%s) ((sum by (%s) (%s)) * %d >= %d)`,
		latency, labels, labels, requests, rateWindowSeconds, rcaP99MinRequests)
}

// Keep all episode verdicts across the telemetry boundary so the alert gate can inspect the complete incident history.
// Recurrence and judgeable history must survive serialization so repeated failures are not mistaken for health.
func rcaWireOnset(o rca.Onset) RCAOnset {
	number := func(v float64) *float64 {
		if !rcaFinite(v) {
			return nil
		}
		return &v
	}
	out := RCAOnset{Status: o.Status, Direction: o.Direction, Start: o.Start, End: o.End,
		DetectedAt: o.DetectedAt, RecoveredAt: o.RecoveredAt, Shape: o.Shape, Quality: o.Quality, Why: o.Why,
		Earlier: o.Earlier, Step: o.Step, RateWindow: o.RateWindow}
	for _, known := range o.Known {
		out.Known = append(out.Known, RCAWindow{Start: known.Start, End: known.End})
	}
	if o.Status != rca.StatusMissing {
		out.Baseline, out.Peak = number(o.Baseline), number(o.Peak)
	}
	if o.Status == rca.StatusAnomalous {
		out.Score = number(o.Score)
	}
	for _, episode := range o.Episodes {
		out.Episodes = append(out.Episodes, rcaWireOnset(episode))
	}
	return out
}

func rcaMissingMetric(metric string, kind rca.MetricKind, query, why string) RCAMetric {
	return RCAMetric{Metric: metric, Kind: kind, Query: query, Onset: RCAOnset{Status: rca.StatusMissing, Why: why,
		Quality: rca.Quality{MissingRatio: 1}}}
}

func rcaRatio(a, b rca.Series) rca.Series {
	out := rca.Series{Start: b.Start, Step: b.Step, RateWindow: max(a.RateWindow, b.RateWindow), Values: make([]float64, len(b.Values))}
	for i, denominator := range b.Values {
		out.Values[i] = math.NaN()
		if i < len(a.Values) && rcaFinite(a.Values[i]) && rcaFinite(denominator) && denominator > 0 {
			out.Values[i] = a.Values[i] / denominator
		}
	}
	return out
}

// RCAClosure is alert and every service reachable from it along edges (against them when reverse).
func RCAClosure(alert string, edges []RCAEdge, reverse bool) map[string]bool {
	out := map[string]bool{alert: true}
	queue := []string{alert}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, edge := range edges {
			from, to := edge.Client, edge.Server
			if reverse {
				from, to = to, from
			}
			if from == at && !out[to] {
				out[to] = true
				queue = append(queue, to)
			}
		}
	}
	return out
}

func rcaNames(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		if name != "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
