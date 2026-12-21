package rca

import (
	"slices"
	"strings"
	"time"
)

// rankServerLatencyKnown requires an actual server-side observation; insufficient P99 is not evidence of normal latency.
func rankServerLatencyKnown(callee, edge ObjectSignals) bool {
	for _, metric := range callee.Onsets {
		if metric.Source != "callers" && metric.Metric == "p99" &&
			(metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous) {
			return true
		}
	}
	for _, metric := range edge.Onsets {
		if metric.Metric == "server_p99" && (metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous) {
			return true
		}
	}
	return false
}

// rankGapEvidence locates increased client waiting outside the matched server work, which belongs between the two services.
func rankGapEvidence(object ObjectSignals, edge CallEdge) bool {
	for _, stat := range object.Slows {
		if stat.Gap && stat.Service == edge.Client && stat.Peer == edge.Server && rankSlowSupport(stat) {
			return true
		}
	}
	return false
}

// rankSharedCallee requires overlapping symptoms from distinct callers, since their common dependency is stronger evidence than separate link failures.
func rankSharedCallee(edge CallEdge, edges []CallEdge, fault Window) bool {
	symptoms := map[string][]Onset{}
	for _, call := range edges {
		if call.Server != edge.Server {
			continue
		}
		for _, metric := range call.Onsets {
			if metric.Metric == "server_p99" || (metric.Kind != MetricErrorRate && metric.Kind != MetricLatency) {
				continue
			}
			for _, onset := range rankOnsetEpisodes(metric.Onset) {
				if onset.Direction == "up" && rankOngoing(onset, fault) && rankEpisodeInFault(onset, fault) {
					symptoms[call.Client] = append(symptoms[call.Client], onset)
				}
			}
		}
	}
	for _, onset := range symptoms[edge.Client] {
		callers := map[string]bool{edge.Client: true}
		for client, onsets := range symptoms {
			if callers[client] {
				continue
			}
			for _, symptom := range onsets {
				if rankEpisodesOverlap(onset, symptom, fault) {
					callers[client] = true
					break
				}
			}
		}
		if len(callers) >= rankSharedCalleeMinCallers {
			return true
		}
	}
	return false
}

// rankObjects keeps both locations when server latency is unknown; concurrent failing callers favor the callee, while measured gaps identify the edge.
func rankObjects(in Input) map[string]ObjectSignals {
	objects := make(map[string]ObjectSignals, len(in.Objects)+len(in.Edges))
	for _, object := range in.Objects {
		if object.Kind == "" {
			object.Kind = KindService
		}
		objects[object.Name] = object
	}
	for _, object := range in.Objects {
		for _, host := range object.Hosts {
			if _, ok := objects[host]; !ok {
				objects[host] = ObjectSignals{Name: host, Kind: KindHost}
			}
		}
	}
	for _, edge := range in.Edges {
		for _, name := range []string{edge.Client, edge.Server} {
			if _, ok := objects[name]; !ok {
				objects[name] = ObjectSignals{Name: name, Kind: KindService, Missing: []string{"metrics", "traces"}}
			}
		}
	}
	// Decide from the callee's own observations before any client-side metrics are merged in.
	own := make(map[string]ObjectSignals, len(objects))
	for name, object := range objects {
		own[name] = object
	}
	for _, edge := range in.Edges {
		name := EdgeName(edge.Client, edge.Server)
		object := objects[name]
		object.Name, object.Kind = name, KindEdge
		// Make a private slice before adding graph observations to a caller-owned object.
		object.Onsets = append(slices.Clone(object.Onsets), edge.Onsets...)
		independent := rankEdgeIndependent(object, own[edge.Server], in.Fault)
		shared := rankSharedCallee(edge, in.Edges, in.Fault)
		gap := rankGapEvidence(own[edge.Server], edge) || rankGapEvidence(object, edge)
		if shared {
			independent = false
		} else if own[edge.Server].Kind == KindService && gap {
			independent = true
		}
		if independent && !rankServerLatencyKnown(own[edge.Server], object) && !gap {
			callee := objects[edge.Server]
			callee.Onsets = slices.Clone(callee.Onsets)
			for _, metric := range object.Onsets {
				if metric.Metric != "server_p99" && metric.Onset.Status == StatusAnomalous {
					metric.displayMetric, metric.Metric = name+" · "+metric.Metric, name+" 的 "+metric.Metric
					callee.Onsets = append(callee.Onsets, metric)
				}
			}
			objects[edge.Server] = callee
		}
		if independent {
			callee := own[edge.Server]
			object.Errors = slices.Clone(object.Errors)
			for _, stat := range callee.Errors {
				if stat.Service == edge.Client && stat.Peer == edge.Server {
					object.Errors = append(object.Errors, stat)
				}
			}
			object.Slows = slices.Clone(object.Slows)
			for _, stat := range callee.Slows {
				if stat.Service == edge.Client && stat.Peer == edge.Server {
					object.Slows = append(object.Slows, stat)
				}
			}
			object.Sides = slices.Clone(object.Sides)
			for _, stat := range callee.Sides {
				if stat.Service == edge.Client && stat.Peer == edge.Server {
					object.Sides = append(object.Sides, stat)
				}
			}
			objects[name] = object
			continue
		}
		callee := objects[edge.Server]
		callee.Onsets = slices.Clone(callee.Onsets)
		for _, metric := range object.Onsets {
			if metric.Onset.Status == StatusAnomalous {
				metric.displayMetric, metric.Metric = name+" · "+metric.Metric, name+" 的 "+metric.Metric
				callee.Onsets = append(callee.Onsets, metric)
			}
		}
		callee.Errors = append(slices.Clone(callee.Errors), object.Errors...)
		callee.Slows = append(slices.Clone(callee.Slows), object.Slows...)
		callee.Sides = append(slices.Clone(callee.Sides), object.Sides...)
		callee.Changes = append(slices.Clone(callee.Changes), object.Changes...)
		callee.Templates = append(slices.Clone(callee.Templates), object.Templates...)
		objects[edge.Server] = callee
		delete(objects, name)
	}
	rankAttributeLogs(objects)
	return objects
}

// rankEdgeIndependent compares caller deterioration with the server's own work; unknown latency is resolved without excluding either location by rankObjects.
func rankEdgeIndependent(edge, callee ObjectSignals, fault Window) bool {
	if callee.Kind != KindService {
		return false
	}
	var servers []MetricOnset
	for _, metric := range callee.Onsets {
		if metric.Source == "callers" || (metric.Metric != "error_rate" && metric.Metric != "p99") {
			continue
		}
		servers = append(servers, metric)
	}
	for _, metric := range edge.Onsets {
		if metric.Metric == "server_p99" {
			servers = append(servers, metric)
		}
	}
	clientAbnormal := false
	for _, metric := range edge.Onsets {
		if metric.Metric == "server_p99" || metric.Onset.Status != StatusAnomalous || metric.Onset.Direction != "up" || (metric.Kind != MetricErrorRate && metric.Kind != MetricLatency) {
			continue
		}
		clientAbnormal = true
		for _, server := range servers {
			if server.Onset.Direction == "up" && rankPersistent(server.Onset, fault) && rankEpisodesOverlap(metric.Onset, server.Onset, fault) {
				return false
			}
		}
	}
	return clientAbnormal
}

func rankClosure(root string, edges []CallEdge, reverse bool) map[string]bool {
	seen := map[string]bool{}
	if root == "" {
		return seen
	}
	seen[root] = true
	queue := []string{root}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, edge := range edges {
			from, to := edge.Client, edge.Server
			if reverse {
				from, to = to, from
			}
			if from == name && !seen[to] {
				seen[to] = true
				queue = append(queue, to)
			}
		}
	}
	return seen
}

// rankSymptom compares all plausible downstream causes, so the decision is independent of name order.
// Exclusion requires a downstream terminal error and no independent evidence on the object.
func rankSymptom(item *rankItem, items []*rankItem, edges []CallEdge, fault Window) (string, bool) {
	ownOnset := rankSymptomOnset(item.object, fault)
	if item.candidate.Kind == KindHost || item.candidate.Kind == KindEdge || ownOnset == nil {
		return "", false
	}
	root := item.candidate.Object
	dependencies := rankClosure(root, edges, false)
	delete(dependencies, root)
	type downstreamSymptom struct {
		name      string
		explained bool
		terminal  bool
		start     time.Time
	}
	hasTerminal := func(stat ErrorStat) bool { return rankErrorContrast(stat) > 0 }
	var candidates []downstreamSymptom
	for _, other := range items {
		if !dependencies[other.candidate.Object] {
			continue
		}
		belowOnset := rankSymptomOnset(other.object, fault)
		if belowOnset == nil {
			continue
		}
		// Mutual reachability establishes no propagation direction inside a call cycle.
		if rankClosure(other.candidate.Object, edges, false)[root] {
			continue
		}
		if belowOnset.Start.After(ownOnset.End) {
			continue
		}
		explained, possible := true, false
		for _, own := range item.object.Onsets {
			if !rankPersistent(own.Onset, fault) || own.Onset.Direction != "up" || (own.Kind != MetricErrorRate && own.Kind != MetricLatency) {
				continue
			}
			matched := false
			for _, below := range other.object.Onsets {
				if below.Kind == own.Kind && rankPersistent(below.Onset, fault) && below.Onset.Direction == "up" && !below.Onset.Start.After(own.Onset.End) {
					matched = true
					break
				}
			}
			possible = possible || matched
			explained = explained && matched
		}
		if !possible {
			continue
		}
		candidates = append(candidates, downstreamSymptom{
			name:      other.candidate.Object,
			explained: explained,
			terminal:  slices.ContainsFunc(other.object.Errors, hasTerminal),
			start:     belowOnset.Start,
		})
	}
	if len(candidates) == 0 {
		return "", false
	}
	best := slices.MinFunc(candidates, func(a, b downstreamSymptom) int {
		if a.explained != b.explained {
			if a.explained {
				return -1
			}
			return 1
		}
		if a.terminal != b.terminal {
			if a.terminal {
				return -1
			}
			return 1
		}
		if order := a.start.Compare(b.start); order != 0 {
			return order
		}
		return strings.Compare(a.name, b.name)
	})
	if item.causal || item.alertCausal || item.traceLayer || item.independentLog || slices.ContainsFunc(item.object.Errors, hasTerminal) {
		item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Messages: message("downstream_independent", Params{"cause": best.name}),
			Text: "下游 " + best.name + " 可能解释部分症状，但本对象还有独立证据，不能仅凭依赖关系后排"})
		return "", false
	}
	if !best.explained {
		item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Messages: message("downstream_partial", Params{"cause": best.name}),
			Text: "下游 " + best.name + " 只能解释部分症状，不能仅凭依赖关系后排"})
		return "", false
	}
	certain := best.terminal && item.object.Errors != nil && !slices.Contains(item.object.Missing, "traces")
	return best.name, certain
}
