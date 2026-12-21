package telemetry

import (
	"cmp"
	"fmt"
	"sort"
	"strings"
	"time"

	"picus/internal/anomaly"
	"picus/internal/rca"
)

// Rate-based observations retain their smoothing lag so propagation comparisons allow for delayed detection.
func (m *Module) assembleRCAAnomalies(body *RCAAnomaliesResponse, queries []rcaMetricQuery, graph []RCAEdge, span, fault timeRange, alert, hostMissing string) {
	byID := map[string]*rcaMetricQuery{}
	series := map[string]rcaObjectSeries{}
	names, own := map[string]bool{}, map[string]bool{}
	datastores := map[string]bool{}
	edges := map[string]RCAEdge{}
	if alert != "" {
		// Keep topology intact when the metric budget drops an edge's observations.
		for _, edge := range graph {
			edges[rca.EdgeName(edge.Client, edge.Server)] = edge
			names[edge.Client], names[edge.Server] = true, true
			if edge.ConnectionType == "database" || edge.ConnectionType == "messaging_system" {
				datastores[edge.Server] = true
			}
		}
	}
	for i := range queries {
		q := &queries[i]
		step := q.step
		byID[q.id], series[q.id] = q, rcaObjectSeries{}
		if q.id == "scopes" {
			continue
		}
		if q.id == "requests" {
			body.RequestsComplete = q.queried && !q.incompleteFor(alert) && (alert != "" || len(q.trimmed) == 0)
		}
		for _, stream := range q.matrix {
			name := rcaMetricObject(stream.Metric)
			client, server := string(stream.Metric["client"]), string(stream.Metric["server"])
			// Tempo stands in a client named "user" (virtual_node="client") for requests that enter
			// the system from outside: it is no object of the system and has nothing to measure.
			if stream.Metric["virtual_node"] == "client" {
				continue
			}
			if client != "" && server != "" {
				edge := edges[name]
				edge.Client, edge.Server = client, server
				if connection := string(stream.Metric["connection_type"]); connection != "" {
					edge.ConnectionType = connection
					if connection == "database" || connection == "messaging_system" {
						datastores[server] = true
					}
				}
				edges[name] = edge
				names[client], names[server] = true, true
			} else if server != "" {
				names[name] = true
			} else if stream.Metric["service"] != "" || stream.Metric["service_name"] != "" {
				names[name] = true
				if (q.id == "requests" || q.id == "failures" || q.id == "p99") && rcaHasFault(rcaGrid(stream, span, step), fault) {
					own[name] = true
				}
			}
			if name == "" {
				continue
			}
			grid := rcaGrid(stream, span, step)
			// Only rate-based observations carry smoothing lag; raw gauges have no rate window.
			if strings.Contains(q.query, "rate(") {
				grid.RateWindow = time.Duration(q.rateWindowSeconds) * time.Second
			}
			if previous, ok := series[q.id][name]; ok && (q.id == "edge_requests" || q.id == "edge_failures") {
				for j, value := range grid.Values {
					if rcaFinite(value) {
						if !rcaFinite(previous.Values[j]) {
							previous.Values[j] = value
						} else {
							previous.Values[j] += value
						}
					}
				}
				grid = previous
			}
			series[q.id][name] = grid
		}
	}
	allEdges := make([]RCAEdge, 0, len(edges))
	for _, edge := range edges {
		allEdges = append(allEdges, edge)
	}
	sort.Slice(allEdges, func(i, j int) bool {
		return rca.EdgeName(allEdges[i].Client, allEdges[i].Server) < rca.EdgeName(allEdges[j].Client, allEdges[j].Server)
	})
	inScope := names
	if alert != "" {
		down, up := RCAClosure(alert, allEdges, false), RCAClosure(alert, allEdges, true)
		inScope = map[string]bool{}
		for name := range down {
			inScope[name] = true
		}
		for name := range up {
			inScope[name] = true
		}
	}
	if q := byID["scopes"]; q != nil && q.queried && q.err == nil {
		body.Ambiguous = rcaScopeConflicts(rcaMetricScopes(*q, inScope))
	}
	options := func(kind rca.MetricKind) rca.OnsetOptions {
		opt := anomaly.OnsetOptions(kind)
		opt.FaultStart, opt.FaultEnd = fault.start, fault.end
		return opt
	}
	metric := func(name, id, title string, kind rca.MetricKind) RCAMetric {
		q := byID[id]
		s := series[id][name]
		expr := q.queryFor(name)
		if q.err != nil {
			return rcaMissingMetric(title, kind, expr, m.upstream(prometheusSource, q.err).Error())
		}
		if kind == rca.MetricLatency {
			if q.query == "" {
				return rcaMissingMetric(title, kind, "", "数据源未提供该延迟直方图")
			}
			requestID, labels := "requests", cmp.Or(q.spanServiceLabel, "service")
			switch id {
			case "client_p99", "server_p99":
				requestID, labels = "edge_requests", "client, server"
			case "incoming_p99":
				requestID, labels = "incoming_requests", "server"
			}
			requests := byID[requestID]
			if requests.altOnly[name] {
				labels = q.alt.spanServiceLabel
				expr = q.alt.query
			}
			rateWindowSeconds := q.rateWindowSeconds
			labels = strings.Join(append([]string{labels}, q.scopeLabels...), ", ")
			query := rcaLatencyQuery(expr, requests.queryFor(name), labels, rateWindowSeconds)
			if requests.err != nil {
				return rcaMissingMetric(title, kind, query, "无法核实延迟的请求量："+m.upstream(prometheusSource, requests.err).Error())
			}
			if q.incompleteFor(name) || requests.incompleteFor(name) || requests.altOnly[name] != q.altOnly[name] {
				return rcaMissingMetric(title, kind, query, "延迟或请求量查询不完整，无法核实 P99 的采样量")
			}
			if len(s.Values) == 0 || !rcaHasFault(series[requestID][name], fault) {
				return rcaMissingMetric(title, kind, query, "故障窗内没有延迟数据或同窗请求量")
			}
			onset := rcaLatencyOnset(s, series[requestID][name], rateWindowSeconds, fault, options(kind))
			return RCAMetric{Metric: title, Kind: kind, Query: query, Onset: rcaWireOnset(onset)}
		}
		if !rcaHasFault(s, fault) {
			return rcaMissingMetric(title, kind, expr, "故障窗内没有可用的指标数据")
		}
		return RCAMetric{Metric: title, Kind: kind, Query: expr, Onset: rcaWireOnset(rca.DetectOnset(kind, s, options(kind)))}
	}
	errorMetric := func(name, totalID, failedID string) RCAMetric {
		total, failed := byID[totalID], byID[failedID]
		step := total.step
		failedExpr := failed.queryFor(name)
		if total.altOnly[name] {
			failedExpr = failed.alt.query
		}
		query := "(" + failedExpr + ") / (" + total.queryFor(name) + ")"
		denominator := series[totalID][name]
		for _, q := range []*rcaMetricQuery{total, failed} {
			if q.err != nil {
				return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, m.upstream(prometheusSource, q.err).Error())
			}
			if q.incompleteFor(name) {
				return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, "请求量或错误量查询不完整，错误率未知")
			}
		}
		if total.altOnly[name] && (!failed.alt.queried || failed.alt.err != nil || failed.alt.upstream) {
			return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, "备用 Span 方言的错误量查询不完整，错误率未知")
		}
		if !rcaHasFault(denominator, fault) {
			return rcaMissingMetric("error_rate", rca.MetricErrorRate, query, "错误率的分子或分母未能取得")
		}
		numerator, ok := series[failedID][name]
		if !ok {
			numerator = rcaGrid(nil, span, step)
		}
		// rate() is converted to the counts of one grid step before the interval estimate.
		numerator.Values = append([]float64(nil), numerator.Values...)
		denominator.Values = append([]float64(nil), denominator.Values...)
		for i := range denominator.Values {
			denominator.Values[i] *= float64(step)
			numerator.Values[i] *= float64(step)
		}
		onset := rca.DetectErrorRateOnset(numerator, denominator, options(rca.MetricErrorRate))
		row := RCAMetric{Metric: "error_rate", Kind: rca.MetricErrorRate, Query: query, Onset: rcaWireOnset(onset)}
		if rcaFinite(onset.Baseline) && (onset.Status == rca.StatusNormal || onset.Status == rca.StatusAnomalous) {
			extra := 0.0
			for i, count := range denominator.Values {
				at := denominator.At(i)
				if !rcaFinite(count) || count <= 0 || at.Before(fault.start) || !at.Before(fault.end) {
					continue
				}
				failures := numerator.Values[i]
				if !rcaFinite(failures) {
					failures = 0
				}
				// Preserve the synchronous request count; separate peaks would overstate added failures.
				extra = max(extra, (min(max(failures, 0), count)-onset.Baseline*count)/float64(step))
			}
			row.ExtraFailures = &extra
		}
		return row
	}
	hosts := map[string]bool{}
	for _, stream := range byID["hosts"].matrix {
		name, host := string(stream.Metric["service"]), string(stream.Metric["host_name"])
		if inScope[name] && host != "" && rcaHasFault(rcaGrid(stream, span, byID["hosts"].step), fault) {
			body.Hosts[name] = append(body.Hosts[name], host)
			hosts[host] = true
		}
	}
	for name := range body.Hosts {
		sort.Strings(body.Hosts[name])
	}
	if alert == "" {
		for _, id := range rcaHostResourceIDs {
			for host := range series[id] {
				hosts[host] = true
			}
		}
	}
	if len(body.Hosts) == 0 {
		body.Missing = append(body.Missing, "服务与主机的 host_name 对应数据缺失，无法把主机资源归到服务")
	}
	for _, name := range rcaNames(inScope) {
		kind := rca.KindService
		if datastores[name] {
			kind = rca.KindDatastore
		}
		requests, failures, latency := "requests", "failures", "p99"
		if kind == rca.KindDatastore || !own[name] {
			requests, failures, latency = "incoming_requests", "incoming_failures", "incoming_p99"
		}
		object := RCAObject{Name: name, Kind: kind, Hosts: append([]string(nil), body.Hosts[name]...), Metrics: []RCAMetric{
			metric(name, requests, "rps", rca.MetricTraffic), errorMetric(name, requests, failures), metric(name, latency, "p99", rca.MetricLatency)}, Changes: []rca.Change{}}
		if requests == "incoming_requests" {
			for i := range object.Metrics {
				object.Metrics[i].Source = "callers"
			}
		}
		if kind == rca.KindService && !own[name] {
			object.Missing = []string{"metrics", "traces"}
		}
		if kind == rca.KindService {
			// Only own span request samples establish history; caller observations cannot prove it.
			history := series["requests"][name]
			for i, value := range history.Values {
				if history.At(i).Before(fault.start) && rcaFinite(value) {
					object.HistoryCovered += history.Step
				}
			}
		}
		if kind == rca.KindService && own[name] {
			object.Changes = rcaInstanceChanges(name, byID["instances"], span, fault, byID["instances"].step)
		}
		body.Services = append(body.Services, object)
	}
	for _, edge := range allEdges {
		if !inScope[edge.Client] || !inScope[edge.Server] {
			continue
		}
		name := rca.EdgeName(edge.Client, edge.Server)
		edge.Metrics = []RCAMetric{metric(name, "edge_requests", "rps", rca.MetricTraffic), errorMetric(name, "edge_requests", "edge_failures"),
			metric(name, "client_p99", "client_p99", rca.MetricLatency), metric(name, "server_p99", "server_p99", rca.MetricLatency)}
		body.Edges = append(body.Edges, edge)
	}
	resource := func(name, numeratorID, denominatorID, title string) RCAMetric {
		if denominatorID == "" {
			return metric(name, numeratorID, title, rca.MetricSaturation)
		}
		a, b := byID[numeratorID], byID[denominatorID]
		if a == nil {
			return rcaMissingMetric(title, rca.MetricSaturation, "", hostMissing)
		}
		query := "(" + a.query + ") / (" + b.query + ")"
		s := rcaRatio(series[numeratorID][name], series[denominatorID][name])
		for _, q := range []*rcaMetricQuery{a, b} {
			if q.err != nil {
				return rcaMissingMetric(title, rca.MetricSaturation, query, m.upstream(prometheusSource, q.err).Error())
			}
		}
		if !rcaHasFault(s, fault) {
			return rcaMissingMetric(title, rca.MetricSaturation, query, "没有这类资源的用量或上限数据")
		}
		return RCAMetric{Metric: title, Kind: rca.MetricSaturation, Query: query, Onset: rcaWireOnset(rca.DetectOnset(rca.MetricSaturation, s, options(rca.MetricSaturation)))}
	}
	appendRCAResources(body, hosts, own, fault, resource)
	m.completeRCAChanges(body, fault)
}

func appendRCAResources(body *RCAAnomaliesResponse, hosts, own map[string]bool, fault timeRange, resource func(string, string, string, string) RCAMetric) {
	for _, host := range rcaNames(hosts) {
		object := RCAObject{Name: host, Kind: rca.KindHost, Metrics: []RCAMetric{
			resource(host, "cpu_used", "cpu_total", "cpu_usage"), resource(host, "memory_used", "memory_total", "memory_usage"),
			resource(host, "filesystem_used", "filesystem_total", "filesystem_usage")}, Changes: []rca.Change{}}
		for _, row := range object.Metrics {
			if change := rcaSaturationChange(row, true, fault); change != nil {
				object.Changes = append(object.Changes, *change)
			}
		}
		body.Resources = append(body.Resources, object)
	}
	for i := range body.Services {
		object := &body.Services[i]
		if object.Kind == rca.KindDatastore || !own[object.Name] {
			continue
		}
		rows := []RCAMetric{resource(object.Name, "connections_used", "connections_max", "db_connections"), resource(object.Name, "process_memory", "", "process_memory")}
		body.Resources = append(body.Resources, RCAObject{Name: object.Name, Kind: object.Kind, Hosts: object.Hosts, Metrics: rows, Changes: []rca.Change{}})
		for _, row := range rows {
			if change := rcaSaturationChange(row, row.Metric == "db_connections", fault); change != nil {
				object.Changes = append(object.Changes, *change)
			}
		}
	}
}

func (m *Module) completeRCAChanges(body *RCAAnomaliesResponse, fault timeRange) {
	loc := m.loc
	if loc == nil {
		loc = time.UTC
	}
	rcaTrafficChanges(body, timeRange{start: fault.start.In(loc), end: fault.end.In(loc)})
	affected := map[string]bool{}
	for _, object := range append(append([]RCAObject(nil), body.Services...), body.Resources...) {
		for _, row := range object.Metrics {
			if row.Onset.Status == rca.StatusAnomalous {
				affected[object.Name] = true
				for _, host := range body.Hosts[object.Name] {
					affected[host] = true
				}
			}
		}
	}
	for _, edge := range body.Edges {
		for _, row := range edge.Metrics {
			if row.Onset.Status == rca.StatusAnomalous {
				affected[edge.Client], affected[edge.Server] = true, true
			}
		}
	}
	for name := range affected {
		for _, host := range body.Hosts[name] {
			affected[host] = true
		}
	}
	for service, serviceHosts := range body.Hosts {
		for _, host := range serviceHosts {
			if affected[host] {
				affected[service] = true
			}
		}
	}
	body.Affected = rcaNames(affected)
	body.Missing = append(body.Missing, "没有统一的发布、配置变更与重启记录；实例首次出现仅是取数窗内的观测")
}

// rcaTrafficChanges keeps transferred load on the capacity bottleneck, using the same rule as candidate ranking.
func rcaTrafficChanges(body *RCAAnomaliesResponse, fault timeRange) {
	byName := map[string]rca.ObjectSignals{}
	var names []string
	for _, group := range [][]RCAObject{body.Services, body.Resources} {
		for _, object := range group {
			signals, exists := byName[object.Name]
			if !exists {
				signals = rca.ObjectSignals{Name: object.Name, Kind: object.Kind, Hosts: object.Hosts, Missing: object.Missing}
				names = append(names, object.Name)
			}
			signals.Changes = append(signals.Changes, object.Changes...)
			for _, row := range object.Metrics {
				signals.Onsets = append(signals.Onsets, rca.MetricOnset{Metric: row.Metric, Kind: row.Kind, Source: row.Source,
					Onset: row.Onset.Value(), Query: row.Query, ExtraFailures: row.ExtraFailures})
			}
			byName[object.Name] = signals
		}
	}
	objects := make([]rca.ObjectSignals, 0, len(names))
	for _, name := range names {
		objects = append(objects, byName[name])
	}
	edges := make([]rca.CallEdge, 0, len(body.Edges))
	for _, row := range body.Edges {
		edge := rca.CallEdge{Client: row.Client, Server: row.Server}
		for _, metric := range row.Metrics {
			edge.Onsets = append(edge.Onsets, rca.MetricOnset{Metric: metric.Metric, Kind: metric.Kind, Source: metric.Source,
				Onset: metric.Onset.Value(), Query: metric.Query, ExtraFailures: metric.ExtraFailures})
		}
		edges = append(edges, edge)
	}
	traffic := rca.TrafficChanges(objects, edges, rca.Window{Start: fault.start, End: fault.end})
	for _, group := range [][]RCAObject{body.Services, body.Resources} {
		for i := range group {
			object := &group[i]
			object.Changes = append(object.Changes, traffic[object.Name]...)
		}
	}
}

func rcaSaturationChange(row RCAMetric, bounded bool, fault timeRange) *rca.Change {
	o := row.Onset
	if o.Status != rca.StatusAnomalous || o.Direction != "up" ||
		o.Shape != rca.ShapeStep && o.Shape != rca.ShapeRamp && o.Shape != rca.ShapeRecovered ||
		o.Shape == rca.ShapeRecovered && (o.RecoveredAt.IsZero() || !o.RecoveredAt.After(fault.start)) {
		return nil
	}
	if !bounded || o.Peak == nil || o.Baseline == nil || *o.Peak < rcaSaturationMinShare {
		return nil
	}
	detail := "资源用量异常上升"
	detail += fmt.Sprintf("（基线 %.3g，峰值 %.3g）", *o.Baseline, *o.Peak)
	detail += fmt.Sprintf("，峰值占上限 %.1f%%", *o.Peak*100)
	return &rca.Change{Kind: rca.ChangeSaturation, What: row.Metric, At: rca.Window{Start: o.Start, End: o.End}, Detail: detail, Query: row.Query,
		DetailMessages: []rca.Message{{Code: "change_saturation", Params: rca.Params{
			"baseline": rca.EvidenceNumber(*o.Baseline, 'g', 3), "peak": rca.EvidenceNumber(*o.Peak, 'g', 3), "percent": rca.EvidenceNumber(*o.Peak*100, 'f', 1),
		}}},
	}
}

// Rolling deployments and restarts often precede an alert; old instances disappearing in the same lookback suggest replacement rather than expansion.
func rcaInstanceChanges(name string, query *rcaMetricQuery, span, fault timeRange, step int) []rca.Change {
	changes := []rca.Change{}
	previous, fresh := []time.Time{}, []string{}
	lookback := fault.start.Add(-anomaly.OnsetOptions(rca.MetricLatency).Backtrack)
	var first, latest time.Time
	for _, stream := range query.matrix {
		if string(stream.Metric["service"]) != name {
			continue
		}
		id := string(stream.Metric["service_instance_id"])
		if id == "" {
			continue
		}
		grid := rcaGrid(stream, span, step)
		var at, last time.Time
		for i, value := range grid.Values {
			if rcaFinite(value) {
				if at.IsZero() {
					at = grid.At(i)
				}
				if grid.At(i).Before(fault.end) {
					last = grid.At(i)
				}
			}
		}
		if at.IsZero() {
			continue
		}
		if at.Before(lookback) {
			previous = append(previous, last)
		} else if at.Before(fault.end) {
			fresh = append(fresh, id)
			if first.IsZero() || at.Before(first) {
				first = at
			}
			if last.After(latest) {
				latest = last
			}
		}
	}
	sort.Strings(fresh)
	if len(previous) > 0 && len(fresh) > 0 {
		retired := 0
		for _, last := range previous {
			if !last.Before(lookback) && last.Before(latest) {
				retired++
			}
		}
		msg := rca.Message{Code: "change_expanded", Params: rca.Params{"previous": len(previous), "fresh": len(fresh)}}
		detail := fmt.Sprintf("回溯期前有 %d 个实例，回溯期及故障窗内首次观测到 %d 个新实例", len(previous), len(fresh))
		if retired > 0 {
			msg.Code = "change_replaced"
			msg.Params["retired"] = retired
			detail += fmt.Sprintf("，其中 %d 个旧实例停止上报，可能是实例更替", retired)
		} else {
			detail += "；旧实例未见同期消失，可能是扩容"
		}
		changes = append(changes, rca.Change{Kind: rca.ChangeInstances, What: strings.Join(fresh, "、"),
			At:     rca.Window{Start: first.Add(-time.Duration(step) * time.Second), End: first},
			Detail: detail, DetailMessages: []rca.Message{msg}, Query: query.queryFor(name)})
	}
	return changes
}
