package rca

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// RetryTraffic requires a failing caller with known unchanged ingress, since more attempts alone do not establish retries.
func RetryTraffic(traffic Onset, caller ObjectSignals, fault Window) bool {
	if traffic.Status != StatusAnomalous || traffic.Direction != "up" || slices.Contains(caller.Missing, "metrics") {
		return false
	}
	entryKnown, failing := false, false
	for _, metric := range caller.Onsets {
		if metric.Source == "callers" {
			continue
		}
		if metric.Metric == "rps" {
			if metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous {
				entryKnown = true
			}
			if metric.Onset.Status == StatusAnomalous && metric.Onset.Direction == "up" && rankEpisodesOverlap(traffic, metric.Onset, fault) {
				return false
			}
		}
		active := rankOngoing(metric.Onset, fault)
		if active && metric.Onset.Direction == "up" && rankEpisodesOverlap(traffic, metric.Onset, fault) {
			failing = failing || metric.Metric == "error_rate"
		}
	}
	for _, stat := range caller.Errors {
		failing = failing || rankErrorSupport(stat)
	}
	return entryKnown && failing
}

func rankEpisodesOverlap(a, b Onset, fault Window) bool {
	if a.Status != StatusAnomalous || b.Status != StatusAnomalous {
		return false
	}
	end := func(onset Onset) time.Time {
		if !onset.RecoveredAt.IsZero() {
			return onset.RecoveredAt
		}
		return fault.End
	}
	aEnd, bEnd := end(a), end(b)
	return (aEnd.IsZero() || b.Start.Before(aEnd)) && (bEnd.IsZero() || a.Start.Before(bEnd))
}

// TrafficChanges keeps the traffic origin and attributes its load to the deepest observed bottlenecks, since capacity is treated where requests stall.
func TrafficChanges(objects []ObjectSignals, edges []CallEdge, fault Window) map[string][]Change {
	byName := make(map[string]ObjectSignals, len(objects))
	for _, object := range objects {
		if object.Kind == "" {
			object.Kind = KindService
		}
		byName[object.Name] = object
	}
	changes, _ := rankTrafficChanges(byName, edges, fault, fault.Start.Location())
	return changes
}

// rankTrafficChanges separates transmitted load from local changes; a shared upstream surge is an inducement rather than a change at every hop.
func rankTrafficChanges(objects map[string]ObjectSignals, edges []CallEdge, fault Window, loc *time.Location) (map[string][]Change, map[string]Evidence) {
	rises := map[string]MetricOnset{}
	var names []string
	for name, object := range objects {
		if object.Kind != KindService && object.Kind != KindDatastore {
			continue
		}
		for _, metric := range object.Onsets {
			if metric.Metric != "rps" || metric.Onset.Direction != "up" || !rankOngoing(metric.Onset, fault) {
				continue
			}
			previous, ok := rises[name]
			if !ok || previous.Source == "callers" && metric.Source != "callers" {
				rises[name] = metric
			}
		}
		if _, ok := rises[name]; ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	reasons := map[string]Evidence{}
	var origins []string
	for _, name := range names {
		metric := rises[name]
		var propagated, retried []string
		for _, edge := range edges {
			if edge.Server != name {
				continue
			}
			caller := objects[edge.Client]
			caller.Errors = append([]ErrorStat(nil), caller.Errors...)
			remote := objects[name]
			for _, stat := range append(append([]ErrorStat(nil), remote.Errors...), remote.Sides...) {
				if stat.Service == edge.Client && stat.Peer == name {
					caller.Errors = append(caller.Errors, stat)
				}
			}
			call := objects[EdgeName(edge.Client, name)]
			for _, stat := range append(append([]ErrorStat(nil), call.Errors...), call.Sides...) {
				if stat.Service == edge.Client && stat.Peer == name {
					caller.Errors = append(caller.Errors, stat)
				}
			}
			if callerTraffic, ok := rises[edge.Client]; ok && rankEpisodesOverlap(metric.Onset, callerTraffic.Onset, fault) &&
				!callerTraffic.Onset.Start.After(metric.Onset.End.Add(rankTrafficLeadTolerance)) {
				propagated = append(propagated, edge.Client)
			} else if RetryTraffic(metric.Onset, caller, fault) {
				retried = append(retried, edge.Client)
			}
		}
		sort.Strings(propagated)
		sort.Strings(retried)
		switch {
		case len(propagated) > 0:
			propagated = rankUnique(propagated)
			reasons[name] = Evidence{Signal: "change", Messages: message("traffic_propagated", Params{"names": propagated}),
				Text: "负载随上游 " + strings.Join(propagated, "、") + " 同期上升，不记为本对象独立的流量状态变化"}
		case len(retried) > 0:
			retried = rankUnique(retried)
			reasons[name] = Evidence{Signal: "change", Messages: message("traffic_retry", Params{"names": retried}),
				Text: "流量上升可由调用方 " + strings.Join(retried, "、") + " 的重试解释：调用方同期失败，自己的入口流量未同步上升，不记为状态变化"}
		case metric.Source == "callers":
			reasons[name] = Evidence{Signal: "change", Messages: message("traffic_callers", nil),
				Text: "流量来自调用方侧汇总，尚未观察到独立的入口流量源头"}
		default:
			origins = append(origins, name)
		}
	}
	changes := map[string][]Change{}
	for _, origin := range origins {
		metric := rises[origin]
		onset := metric.Onset
		at := onset.Start.In(loc).Format(time.RFC3339)
		params := Params{"origin": origin, "at": at, "peak": EvidenceNumber(onset.Peak, 'g', 3)}
		code := "traffic_near_zero"
		load := "从近零基线升至 " + fmt.Sprintf("%.3g 次/秒", onset.Peak)
		if onset.Baseline > 0 {
			code = "traffic_growth"
			params["factor"] = EvidenceNumber(onset.Peak/onset.Baseline, 'g', 3)
			params["baseline"] = EvidenceNumber(onset.Baseline, 'g', 3)
			load = fmt.Sprintf("上升 %.3g 倍（%.3g→%.3g 次/秒）", onset.Peak/onset.Baseline, onset.Baseline, onset.Peak)
		}
		change := Change{Kind: ChangeTraffic, What: "负载上升，源头为 " + origin, At: Window{onset.Start, onset.End},
			TrafficOrigin: origin, DetailMessages: message(code, params),
			Detail: "上游流量源头 " + origin + " 自 " + at + " " + load, Query: metric.Query}
		changes[origin] = append(changes[origin], change)
		reasons[origin] = Evidence{Signal: "change", Messages: message("traffic_origin", nil),
			Text: "本对象是流量上升的源头；若未见自身延迟、资源压力或终止失败，不将流量诱因作为待处理的瓶颈"}
		path, flow := rankTrafficPath(origin, rises, edges, fault)
		var stressed []string
		for name := range path {
			if rankTrafficStress(objects[name], onset, fault) {
				stressed = append(stressed, name)
			}
		}
		sort.Strings(stressed)
		reachable := make(map[string]map[string]bool, len(stressed))
		for _, name := range stressed {
			reachable[name] = rankClosure(name, flow, false)
		}
		var deepest []string
		for _, name := range stressed {
			leaf := true
			for _, other := range stressed {
				// A call cycle has no deepest member, so preserve its equally plausible locations.
				if other != name && reachable[name][other] && !reachable[other][name] {
					leaf = false
					break
				}
			}
			if !leaf {
				continue
			}
			deepest = append(deepest, name)
			if name != origin {
				bottleneck := change
				bottleneck.DetailMessages = append(bottleneck.DetailMessages, Message{Code: "traffic_deepest"})
				bottleneck.Detail += "；本对象是该路径上有自身延迟、资源压力或远端调用终止失败证据的最深位置"
				changes[name] = append(changes[name], bottleneck)
			}
		}
		if len(deepest) > 0 && !(len(deepest) == 1 && deepest[0] == origin) {
			reasons[origin] = Evidence{Signal: "change", Messages: message("traffic_bottleneck", Params{"names": deepest}),
				Text: "本对象是流量上升的源头，流量传至下游瓶颈 " + strings.Join(deepest, "、") + "；仅承载突增流量时列入受影响范围，优先检查瓶颈容量"}
		}
	}
	return changes, reasons
}

// rankTrafficPath follows observed concurrent load on nodes or call edges, since topology alone cannot prove that a surge reached every branch.
func rankTrafficPath(origin string, rises map[string]MetricOnset, edges []CallEdge, fault Window) (map[string]bool, []CallEdge) {
	seen := map[string]bool{origin: true}
	queue := []string{origin}
	var flow []CallEdge
	traffic := rises[origin].Onset
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, edge := range edges {
			if edge.Client != name {
				continue
			}
			var observed []Onset
			if metric, ok := rises[edge.Server]; ok {
				observed = append(observed, metric.Onset)
			}
			for _, metric := range edge.Onsets {
				if metric.Kind == MetricTraffic && metric.Onset.Direction == "up" && rankOngoing(metric.Onset, fault) {
					observed = append(observed, metric.Onset)
				}
			}
			for _, onset := range observed {
				if rankEpisodesOverlap(traffic, onset, fault) && !onset.End.Add(rankTrafficLeadTolerance).Before(traffic.Start) {
					flow = append(flow, edge)
					if !seen[edge.Server] {
						seen[edge.Server] = true
						queue = append(queue, edge.Server)
					}
					break
				}
			}
		}
	}
	return seen, flow
}

// rankTrafficStress requires local pressure or a failed remote call ending here; higher throughput alone does not identify a capacity bottleneck.
func rankTrafficStress(object ObjectSignals, traffic Onset, fault Window) bool {
	if object.Kind != KindService && object.Kind != KindDatastore {
		return false
	}
	for _, metric := range object.Onsets {
		ownLatency := metric.Kind == MetricLatency && metric.Source != "callers" && metric.Metric == "p99"
		if ownLatency && metric.Onset.Direction == "up" && rankOngoing(metric.Onset, fault) &&
			!metric.Onset.End.Before(traffic.Start) && rankEpisodesOverlap(metric.Onset, traffic, fault) {
			return true
		}
	}
	for _, change := range object.Changes {
		if change.Kind == ChangeSaturation && !change.At.Start.IsZero() && !change.At.End.Before(traffic.Start) &&
			(fault.End.IsZero() || change.At.Start.Before(fault.End)) {
			return true
		}
	}
	for _, stat := range object.Errors {
		if stat.Peer == object.Name && rankErrorSupport(stat) {
			return true
		}
	}
	for _, stat := range object.Slows {
		if !stat.Gap && stat.NormalKnown && stat.Share > 0 && stat.SlowMedian >= stat.NormalMedian*traceSlowRatio && stat.SlowMedian-stat.NormalMedian >= traceSlowMinIncrease {
			return true
		}
	}
	return false
}

// rankTrafficCarrier keeps load-only transmitters among affected objects, because throughput without local deterioration is not a bottleneck.
func rankTrafficCarrier(item *rankItem, fault Window) bool {
	if item.traceSupported {
		return false
	}
	for _, change := range item.changes {
		if change.Kind != ChangeTraffic {
			return false
		}
	}
	for _, metric := range item.object.Onsets {
		if metric.Kind != MetricTraffic && metric.Onset.Direction == "up" && rankOngoing(metric.Onset, fault) {
			return false
		}
	}
	return true
}
